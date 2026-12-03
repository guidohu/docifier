// Package app owns docifier's live runtime state. Server-wide, that is the
// Ollama and OCR clients and their models (set by flags). Per user, it is
// where their scans arrive and where their archive is (a folder on the
// server or in their ownCloud), the background watcher on the upload folder
// and the archive indexer. Users change their folders in the UI and the
// change applies at once, without a restart.
package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"docifier/internal/index"
	"docifier/internal/ocr"
	"docifier/internal/ollama"
	"docifier/internal/secret"
	"docifier/internal/smb"
	"docifier/internal/storage"
	"docifier/internal/store"
	"docifier/internal/watcher"
)

// Models are the server-wide AI settings, the same for every user.
type Models struct {
	OllamaHost  string
	OCRHost     string
	VisionModel string
	EmbedModel  string
}

// Options are the server-wide settings, fixed for the life of the process.
type Options struct {
	Models Models

	// MaxPages and RenderDPI are static tuning knobs (CLI flags).
	MaxPages  int
	RenderDPI float64

	// LocalRoot, if set, confines users' server-side folders to it, so a
	// user can't point docifier at (and read) arbitrary server paths. With
	// the placeholder {user} in it (/data/{user}) every user gets a root of
	// their own and cannot see or use another's; without it all users share
	// the one root and can see each other's folders. Empty means unrestricted.
	LocalRoot string

	// Box encrypts stored ownCloud credentials.
	Box *secret.Box

	// SMB, if set, lets users add upload folders that scanners reach over
	// SMB (each with its own login, served by the Samba sidecar). Nil means
	// SMB folders are not offered.
	SMB *smb.Service

	// DataDir is the folder holding docifier's database and the key for
	// stored credentials. It can never be chosen as (or inside) a user's
	// folder on the server, and neither can a folder containing it: either
	// would let a user read every other user's data and the key.
	DataDir string
}

type App struct {
	DB *store.DB

	opts      Options
	client    *ollama.Client
	ocrClient *ocr.Client

	mu    sync.Mutex
	users map[string]*UserState

	// onNewFile is set once by main.go (to pipeline.Process) and invoked by
	// the watchers for each stable new PDF. A func field, not a direct
	// pipeline dependency, so this package doesn't need to import pipeline.
	onNewFile func(ctx context.Context, user, rel string)
}

func New(db *store.DB, opts Options) (*App, error) {
	if opts.Box == nil {
		return nil, errors.New("app needs a secret box to store credentials")
	}
	if opts.LocalRoot != "" && !strings.Contains(opts.LocalRoot, UserPlaceholder) {
		root, err := filepath.Abs(opts.LocalRoot)
		if err != nil {
			return nil, err
		}
		opts.LocalRoot = resolveExisting(root)
	}
	if opts.DataDir != "" {
		dir, err := filepath.Abs(opts.DataDir)
		if err != nil {
			return nil, err
		}
		opts.DataDir = resolveExisting(dir)
	}
	return &App{
		DB:        db,
		opts:      opts,
		client:    ollama.New(opts.Models.OllamaHost),
		ocrClient: ocr.New(opts.Models.OCRHost),
		users:     map[string]*UserState{},
	}, nil
}

// SetHandler registers the callback invoked for every new, stable PDF.
// Must be called before Start.
func (a *App) SetHandler(f func(ctx context.Context, user, rel string)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onNewFile = f
}

// Reprocess re-runs document processing for a file in a user's upload
// folder — the same entry point the watcher uses for a brand new file — so
// a failed document can be retried without restarting the app or touching
// the file. No-op if no handler has been registered yet.
func (a *App) Reprocess(ctx context.Context, user, rel string) {
	a.mu.Lock()
	handler := a.onNewFile
	a.mu.Unlock()
	if handler != nil {
		handler(ctx, user, rel)
	}
}

func (a *App) Models() Models         { return a.opts.Models }
func (a *App) Client() *ollama.Client { return a.client }
func (a *App) OCRClient() *ocr.Client { return a.ocrClient }
func (a *App) MaxPages() int          { return a.opts.MaxPages }
func (a *App) RenderDPI() float64     { return a.opts.RenderDPI }
func (a *App) SMB() *smb.Service      { return a.opts.SMB }

// UserPlaceholder in Options.LocalRoot stands for the username.
const UserPlaceholder = "{user}"

// LocalRootFor returns the folder user's server-side folders must be inside,
// or "" if they may use any. A per-user root is created when it does not
// exist yet, so the folder picker has somewhere to start.
func (a *App) LocalRootFor(user string) (string, error) {
	if a.opts.LocalRoot == "" {
		return "", nil
	}
	if !strings.Contains(a.opts.LocalRoot, UserPlaceholder) {
		return a.opts.LocalRoot, nil
	}
	root, err := filepath.Abs(strings.ReplaceAll(a.opts.LocalRoot, UserPlaceholder, user))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", root, err)
	}
	return resolveExisting(root), nil
}

// Start begins watching and indexing for each of the given users that has
// finished setting up.
func (a *App) Start(users []string) {
	for _, name := range users {
		a.User(name).start()
	}
}

// User returns the runtime state of a user, creating it from their saved
// settings on first use.
func (a *App) User(name string) *UserState {
	a.mu.Lock()
	defer a.mu.Unlock()
	if u, ok := a.users[name]; ok {
		return u
	}
	u := &UserState{app: a, name: name, Tracker: &index.Tracker{}}
	u.Tracker.Completed = u.forgetPause
	if s, err := a.DB.GetUserSettings(name); err != nil {
		log.Printf("load settings of %s: %v", name, err)
	} else {
		u.settings = s
		u.openFolders()
	}
	a.users[name] = u
	return u
}

// UserState is one user's runtime: settings, the two folders opened from
// them, the watcher and the archive indexer.
type UserState struct {
	app     *App
	name    string
	Tracker *index.Tracker

	mu          sync.RWMutex
	settings    store.UserSettings
	upload      storage.FS
	archive     storage.FS
	openErr     error
	watchCancel context.CancelFunc

	// claimed holds files docifier itself put into the upload folder and is
	// already processing (documents added in the browser), with when: the
	// watcher leaves each alone when it comes across it.
	claimMu sync.Mutex
	claimed map[string]time.Time
}

// claimTTL is how long a claim holds: the watcher comes across a file
// within a minute or so; one it never sees (deleted at once) must not keep
// a later file of the same name from being processed.
const claimTTL = 10 * time.Minute

// Claim tells the watcher that rel, a file about to appear in the upload
// folder, is processed already and must not be processed again when the
// watcher comes across it.
func (u *UserState) Claim(rel string) {
	u.claimMu.Lock()
	defer u.claimMu.Unlock()
	if u.claimed == nil {
		u.claimed = map[string]time.Time{}
	}
	now := time.Now()
	for p, at := range u.claimed {
		if now.Sub(at) > claimTTL {
			delete(u.claimed, p)
		}
	}
	u.claimed[rel] = now
}

// Unclaim drops a claim for a file that didn't appear after all.
func (u *UserState) Unclaim(rel string) {
	u.claimMu.Lock()
	defer u.claimMu.Unlock()
	delete(u.claimed, rel)
}

// takeClaim reports whether rel was claimed (recently), and drops the claim:
// the watcher comes across a file once while it stays in the folder.
func (u *UserState) takeClaim(rel string) bool {
	u.claimMu.Lock()
	defer u.claimMu.Unlock()
	at, ok := u.claimed[rel]
	delete(u.claimed, rel)
	return ok && time.Since(at) <= claimTTL
}

func (u *UserState) Name() string { return u.name }

// Settings returns the user's saved settings.
func (u *UserState) Settings() store.UserSettings {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.settings
}

// Upload returns the upload folder, or nil if it isn't set up or can't be
// opened right now (see Problem).
func (u *UserState) Upload() storage.FS {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.upload
}

// Archive returns the archive folder, or nil if it isn't set up or can't be
// opened right now (see Problem).
func (u *UserState) Archive() storage.FS {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.archive
}

// Problem describes why a configured folder could not be opened, or "".
func (u *UserState) Problem() string {
	u.mu.RLock()
	defer u.mu.RUnlock()
	if u.openErr == nil {
		return ""
	}
	return u.openErr.Error()
}

// Configured reports whether both folders are set up and usable.
func (u *UserState) Configured() bool {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.settings.Configured() && u.upload != nil && u.archive != nil
}

// conn returns the ownCloud connection from settings, decrypting the password.
func (a *App) conn(s store.UserSettings) (storage.Conn, error) {
	pass, err := a.opts.Box.Open(s.OwnCloudPasswordEnc)
	if err != nil {
		return storage.Conn{}, fmt.Errorf("ownCloud password: %w", err)
	}
	return storage.Conn{URL: s.OwnCloudURL, Username: s.OwnCloudUser, Password: pass}, nil
}

// maxFolders is how many upload folders, and how many archive folders, one
// user can have.
const maxFolders = 10

// SetupWarning says what is missing before anything is processed, or "" when
// both kinds of folder are set up. (It goes by the saved settings, not by
// whether the folders can be reached right now; see Problem for that.)
func SetupWarning(s store.UserSettings) string {
	switch {
	case len(s.Uploads) == 0 && len(s.Archives) == 0:
		return "No archive and no inbox folder are set up yet, so nothing will be processed. Add an archive and an inbox folder."
	case len(s.Uploads) == 0:
		return "No inbox folder is set up yet, so nothing will be processed. Add an inbox folder. (Your archives are indexed already.)"
	case len(s.Archives) == 0:
		return "No archive is set up yet, so nothing will be processed. Add an archive."
	}
	return ""
}

// folderNames returns the name each folder is shown under (see
// storage.MountNames). Folders saved by the version with one folder of each
// kind have none yet; the names are then made up from their paths.
func folderNames(list []store.Folder) []string {
	nf := make([]storage.NamedFolder, len(list))
	for i, f := range list {
		nf[i] = storage.NamedFolder{Name: f.Name, Path: f.Path}
	}
	names, err := storage.MountNames(nf)
	if err != nil {
		// A name that was valid when saved can't have become invalid; if the
		// database was edited by hand, fall back to names made up from paths.
		for i := range nf {
			nf[i].Name = ""
		}
		names, _ = storage.MountNames(nf)
	}
	return names
}

// folderRefs describes a list of folders for storage.NewRemap: their names
// and what they really are, worked out from the settings alone (no folder
// needs to be reachable).
func folderRefs(list []store.Folder, conn storage.Conn) []storage.MountRef {
	names := folderNames(list)
	refs := make([]storage.MountRef, len(list))
	for i, f := range list {
		refs[i] = storage.MountRef{Name: names[i], Identity: folderIdentity(f, conn)}
	}
	return refs
}

// folderIdentity is what a folder is, independent of its name.
func folderIdentity(f store.Folder, conn storage.Conn) string {
	if f.Kind == storage.KindSMB {
		return "smb:" + f.Path
	}
	if f.Kind == storage.KindOwnCloud {
		if d, err := storage.NewDAV(conn, f.Path); err == nil {
			return d.Identity()
		}
		return "dav:" + conn.Username + "@" + conn.URL + "/" + f.Path
	}
	abs, err := filepath.Abs(f.Path)
	if err != nil {
		abs = f.Path
	}
	return "local:" + resolveExisting(abs)
}

// sameFolders reports whether two lists are the same folders under the same
// names (the order does not matter).
func sameFolders(a, b []storage.MountRef) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[storage.MountRef]int{}
	for _, m := range a {
		seen[m]++
	}
	for _, m := range b {
		if seen[m] == 0 {
			return false
		}
		seen[m]--
	}
	return true
}

// tree makes one tree of a user's folders: the folder itself when there is
// one, otherwise a union showing each under its name. count is how many
// folders are configured, whether or not they could all be opened: a user
// with two archives gets prefixed paths even while one drive is away, so
// paths mean the same thing throughout.
func tree(names []string, opened map[int]storage.FS, count int) (storage.FS, error) {
	if len(opened) == 0 {
		return nil, nil
	}
	if count == 1 {
		return opened[0], nil
	}
	mounts := make([]storage.Mount, 0, len(opened))
	for i := 0; i < count; i++ {
		if f, ok := opened[i]; ok {
			mounts = append(mounts, storage.Mount{Name: names[i], FS: f})
		}
	}
	return storage.NewUnion(mounts)
}

// openFolders (re)builds the upload and archive trees from the saved
// settings. A folder that can't be opened is left out and the reason kept,
// rather than failing the whole app: a drive may just not be mounted yet.
func (u *UserState) openFolders() {
	u.upload, u.archive, u.openErr = nil, nil, nil
	s := u.settings
	if len(s.Uploads) == 0 && len(s.Archives) == 0 {
		return
	}
	conn, err := u.app.conn(s)
	if err != nil {
		u.openErr = err
		return
	}

	var errs []string
	open := func(role string, list []store.Folder) storage.FS {
		names := folderNames(list)
		opened := map[int]storage.FS{}
		for i, f := range list {
			fs, err := u.app.openFolder(u.name, f.Kind, f.Path, conn)
			if err != nil {
				errs = append(errs, fmt.Sprintf("%s %q: %v", roleName(role), names[i], err))
				continue
			}
			opened[i] = fs
		}
		t, err := tree(names, opened, len(list))
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", rolePlural(role), err))
		}
		return t
	}
	u.upload = open("upload", s.Uploads)
	u.archive = open("archive", s.Archives)
	if len(errs) > 0 {
		u.openErr = errors.New(strings.Join(errs, "; "))
	}
}

// openFolder opens one configured folder, enforcing LocalRoot.
func (a *App) openFolder(user, kind, folder string, conn storage.Conn) (storage.FS, error) {
	if kind == storage.KindSMB {
		return a.openSMB(user, folder)
	}
	if kind == storage.KindLocal {
		abs, err := a.checkLocal(user, folder)
		if err != nil {
			return nil, err
		}
		return storage.NewLocal(abs)
	}
	return storage.Open(kind, folder, conn)
}

// checkLocal makes a configured server path absolute and, when a LocalRoot
// is set, makes sure it lies inside it (symlinks resolved).
func (a *App) checkLocal(user, folder string) (string, error) {
	folder = strings.TrimSpace(folder)
	if folder == "" {
		return "", errors.New("choose a folder")
	}
	abs, err := filepath.Abs(folder)
	if err != nil {
		return "", err
	}
	// The SMB shares and inboxes hold every user's scans, and the data folder
	// the database and its key; none of it may be chosen as a folder on the
	// server, whatever the local root — nor a folder that contains it.
	real := resolveExisting(abs)
	if a.opts.SMB != nil && overlaps(a.opts.SMB.Root(), real) {
		return "", errors.New("this folder is, contains or is inside docifier's SMB shares and can't be chosen")
	}
	if a.opts.DataDir != "" && overlaps(a.opts.DataDir, real) {
		return "", errors.New("this folder is, contains or is inside docifier's database folder and can't be chosen")
	}
	root, err := a.LocalRootFor(user)
	if err != nil {
		return "", err
	}
	if root == "" {
		return abs, nil
	}
	if !within(root, resolveExisting(abs)) {
		return "", fmt.Errorf("folders must be inside %s", root)
	}
	return abs, nil
}

// inside reports whether the tree identified by a is the tree b or lies
// inside it (identities are "kind:location" strings, see storage.FS).
func inside(a, b string) bool {
	b = strings.TrimSuffix(b, "/")
	return a == b || strings.HasPrefix(a, b+"/")
}

// overlaps reports whether one of the paths is the other or inside it.
func overlaps(a, b string) bool { return within(a, b) || within(b, a) }

// within reports whether path is root or inside it.
func within(root, path string) bool {
	if path == root {
		return true
	}
	return strings.HasPrefix(path, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator))
}

// resolveExisting resolves symlinks in the part of path that exists and
// keeps the rest as is, so a folder that is about to be created is judged by
// where it would really end up.
func resolveExisting(path string) string {
	existing, rest := path, ""
	for {
		if real, err := filepath.EvalSymlinks(existing); err == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return path
		}
		rest = filepath.Join(filepath.Base(existing), rest)
		existing = parent
	}
}

func (u *UserState) start() {
	if p := u.Problem(); p != "" {
		log.Printf("user %s: %s", u.name, p)
	}
	// Scans are only processed once there are folders of both kinds; an
	// archive is indexed as soon as there is one.
	u.reconcileWatcher()
	u.autoIndex()
}

// autoIndex indexes what is missing from the archive, as the app does on
// its own (at start and when the archive changes) — unless the user stopped
// indexing, in which case it only lists the archive, so they can see what
// is not indexed and start it again, or paused it, in which case the run is
// started again paused, waiting for them to resume it.
func (u *UserState) autoIndex() {
	st, err := u.app.DB.IndexStopped(u.name)
	if err != nil {
		log.Printf("user %s: read index state: %v", u.name, err)
	}
	switch {
	case st.Stopped:
		u.ScanArchive()
	case st.Paused:
		mode := index.Missing
		if st.Full {
			mode = index.Full
		}
		u.startIndexPaused(mode)
	default:
		u.startIndex(index.Missing)
	}
}

// SyncArchive starts a background index of what is missing from the user's
// archive unless a run is already going or no archive is set up. It is the
// user starting it (the review UI's "index missing" button), so a stop they
// made earlier no longer holds.
func (u *UserState) SyncArchive() bool {
	return u.IndexArchive(index.Missing)
}

// IndexArchive starts a background run in the given mode, unless one is
// already running or no archive is set up. It is the user starting it, so a
// stop they made earlier no longer holds.
func (u *UserState) IndexArchive(mode index.Mode) bool {
	if err := u.app.DB.ClearIndexStopped(u.name); err != nil {
		log.Printf("user %s: clear index state: %v", u.name, err)
	}
	return u.startIndex(mode)
}

// StopIndexing ends the running indexing and remembers that the user
// stopped it, so it is not started again on its own — not even after a
// restart — until they start it themselves.
func (u *UserState) StopIndexing() error {
	stopped, mode := u.Tracker.Stop()
	if !stopped {
		return nil
	}
	if err := u.app.DB.SetIndexStopped(u.name, mode == index.Full); err != nil {
		return fmt.Errorf("remember stopped indexing: %w", err)
	}
	return nil
}

// PauseIndexing holds the running indexing and remembers that the user
// paused it, so that after a restart it is started again paused.
func (u *UserState) PauseIndexing() error {
	if !u.Tracker.Pause() {
		return nil
	}
	if err := u.app.DB.SetIndexPaused(u.name, u.Tracker.Snapshot().Mode == index.Full); err != nil {
		return fmt.Errorf("remember paused indexing: %w", err)
	}
	return nil
}

// ResumeIndexing lets a paused indexing carry on and forgets the pause.
func (u *UserState) ResumeIndexing() error {
	if !u.Tracker.Resume() {
		return nil
	}
	if err := u.app.DB.ClearIndexStopped(u.name); err != nil {
		return fmt.Errorf("forget paused indexing: %w", err)
	}
	return nil
}

// forgetPause drops a remembered pause once a run went through to the end
// (a pause asked for while its last document was read never took hold).
func (u *UserState) forgetPause() {
	st, err := u.app.DB.IndexStopped(u.name)
	if err != nil {
		log.Printf("user %s: read index state: %v", u.name, err)
		return
	}
	if st.Paused {
		if err := u.app.DB.ClearIndexStopped(u.name); err != nil {
			log.Printf("user %s: clear index state: %v", u.name, err)
		}
	}
}

func (u *UserState) startIndex(mode index.Mode) bool {
	return u.startRun(mode, false)
}

func (u *UserState) startIndexPaused(mode index.Mode) bool {
	return u.startRun(mode, true)
}

func (u *UserState) startRun(mode index.Mode, paused bool) bool {
	archive := u.Archive()
	if archive == nil {
		return false
	}
	m := u.app.opts.Models
	start := u.Tracker.StartMode
	if paused {
		start = u.Tracker.StartModePaused
	}
	return start(mode, u.app.DB, u.name, u.app.client, u.app.ocrClient, m.EmbedModel, u.app.opts.MaxPages, u.app.opts.RenderDPI, archive)
}

// PurgeIndex forgets everything indexed from the user's archive and starts
// indexing it again from scratch (when an archive is set up). A running
// indexing, even a paused one, is stopped first. Until the new run has read
// the archive again, suggestions have nothing to compare new documents with.
func (u *UserState) PurgeIndex() error {
	u.Tracker.Stop()
	if err := u.app.DB.ClearCatalog(u.name); err != nil {
		return fmt.Errorf("purge index: %w", err)
	}
	u.SyncArchive()
	return nil
}

// ScanArchive lists the user's archive in the background to update how many
// of its documents are indexed, without indexing anything.
func (u *UserState) ScanArchive() bool {
	archive := u.Archive()
	if archive == nil {
		return false
	}
	return u.Tracker.Scan(archive)
}

// watching reports whether the upload watcher is running.
func (u *UserState) watching() bool {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.watchCancel != nil
}

// reconcileWatcher (re)starts the watcher on the current upload folder.
func (u *UserState) reconcileWatcher() {
	u.mu.Lock()
	if u.watchCancel != nil {
		u.watchCancel()
		u.watchCancel = nil
	}
	upload := u.upload
	configured := u.settings.Configured() && u.upload != nil && u.archive != nil
	u.mu.Unlock()

	a := u.app
	a.mu.Lock()
	handler := a.onNewFile
	a.mu.Unlock()
	if !configured || handler == nil {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	u.mu.Lock()
	u.watchCancel = cancel
	u.mu.Unlock()

	go func() {
		log.Printf("watching %s's upload folder (%s) for new PDFs", u.name, upload.Kind())
		if err := watcher.Run(ctx, upload, func(rel string) {
			// Added in the browser: already being processed.
			if u.takeClaim(rel) {
				return
			}
			// A file that already has a suggestion, or that was rejected,
			// stays in the upload folder. The watcher's scan after a restart
			// or a change of folders must not run the models on it again (or
			// bring a rejected file back); only a manual Reprocess, which
			// calls the handler directly, does.
			if status, err := a.DB.PendingStatus(u.name, rel); err == nil && (status == "rejected" || status == "pending") {
				return
			}
			handler(context.Background(), u.name, rel)
		}); err != nil {
			log.Printf("watcher for %s stopped: %v", u.name, err)
		}
	}()
}

// FolderInput is one folder as a user submits it. For a folder in ownCloud,
// Path is relative to the ownCloud URL. Name is what the folder is called when
// there are several; leave it empty to use the last part of the path.
type FolderInput struct {
	Kind string
	Path string
	Name string
}

// SettingsInput is what a user submits to change their folders: any number
// of upload folders and of archive folders. An empty OwnCloudPassword keeps
// the stored one.
type SettingsInput struct {
	Uploads  []FolderInput
	Archives []FolderInput

	OwnCloudURL      string
	OwnCloudUser     string
	OwnCloudPassword string
}

// validKind reports whether a folder of kind k may be used in role: SMB
// folders are only for uploads, and only when the server offers them.
func (a *App) validKind(role, k string) bool {
	switch k {
	case storage.KindLocal, storage.KindOwnCloud:
		return true
	case storage.KindSMB:
		return role == "upload" && a.opts.SMB != nil
	}
	return false
}

// resolveConn builds the ownCloud connection for a submitted form. A blank
// password keeps the stored one only while URL and username are unchanged,
// so the stored password can never be sent to a server the user just typed
// in without them entering it again.
func (a *App) resolveConn(stored store.UserSettings, url, user, password string) (storage.Conn, error) {
	conn := storage.Conn{URL: strings.TrimSpace(url), Username: strings.TrimSpace(user), Password: password}
	if password != "" {
		return conn, nil
	}
	if conn.URL == stored.OwnCloudURL && conn.Username == stored.OwnCloudUser && stored.OwnCloudPasswordEnc != "" {
		old, err := a.opts.Box.Open(stored.OwnCloudPasswordEnc)
		if err != nil {
			return conn, err
		}
		conn.Password = old
	}
	return conn, nil
}

// checkFolderList validates one list of submitted folders and returns them
// as stored folders with their final names.
func (a *App) checkFolderList(role string, in []FolderInput) ([]store.Folder, error) {
	// A row with no path is "no folder yet", not a folder: it is skipped, so a
	// form with blank rows (or none) just means nothing is set up for that
	// kind, and nothing is processed until both kinds have a folder. The top
	// of an ownCloud account is written "/". An SMB row is the exception: its
	// path is its account, which a new one only gets when it is saved.
	var rows []FolderInput
	for _, f := range in {
		f.Kind, f.Path, f.Name = strings.TrimSpace(f.Kind), strings.TrimSpace(f.Path), strings.TrimSpace(f.Name)
		if f.Path != "" || f.Kind == storage.KindSMB {
			rows = append(rows, f)
		}
	}
	if len(rows) == 0 {
		return nil, nil
	}
	if len(rows) > maxFolders {
		return nil, fmt.Errorf("at most %d %s", maxFolders, rolePlural(role))
	}
	named := make([]storage.NamedFolder, len(rows))
	out := make([]store.Folder, len(rows))
	for i, f := range rows {
		if !a.validKind(role, f.Kind) {
			if f.Kind == storage.KindSMB && role == "upload" {
				return nil, fmt.Errorf("%s %d: SMB shares are not enabled on this server", roleName(role), i+1)
			}
			return nil, fmt.Errorf("%s %d: choose whether it is on the server or in ownCloud", roleName(role), i+1)
		}
		named[i] = storage.NamedFolder{Name: f.Name, Path: f.Path}
		if f.Kind == storage.KindSMB {
			// Named "Scanner" unless given a name (the account isn't a name
			// anyone would choose).
			named[i].Path = "Scanner"
			if f.Path != "" && !smb.ValidAccount(f.Path) {
				return nil, fmt.Errorf("%s %d: unknown SMB folder %q", roleName(role), i+1, f.Path)
			}
		}
		out[i] = store.Folder{Kind: f.Kind, Path: f.Path}
	}
	names, err := storage.MountNames(named)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", rolePlural(role), err)
	}
	for i := range out {
		out[i].Name = names[i]
	}
	return out, nil
}

// UpdateSettings validates, saves and applies a user's folder settings: every
// folder must be reachable (upload folders are created if missing, archives
// must exist) and none may overlap in a way that would make scans look
// already filed. What was stored under the old folders (the search index, the
// queue, undo history, past corrections) is re-mapped to the new ones, so
// adding or removing a folder does not mean re-reading the others; the
// watcher restarts if the upload folders changed, and the archive is indexed
// again for anything new.
func (a *App) UpdateSettings(ctx context.Context, user string, in SettingsInput) (store.UserSettings, error) {
	next, _, err := a.UpdateSettingsWithLogins(ctx, user, in)
	return next, err
}

// SMBLogin is the login of an SMB folder that was just created: the
// password is only known now, and is shown to the user once.
type SMBLogin struct {
	Folder   string // the folder's name
	Account  string // SMB username and share name
	Password string
}

// UpdateSettingsWithLogins is UpdateSettings, and also returns the logins of
// the SMB folders the save created.
func (a *App) UpdateSettingsWithLogins(ctx context.Context, user string, in SettingsInput) (_ store.UserSettings, _ []SMBLogin, err error) {
	u := a.User(user)
	cur := u.Settings()

	uploads, err := a.checkFolderList("upload", in.Uploads)
	if err != nil {
		return cur, nil, err
	}
	archives, err := a.checkFolderList("archive", in.Archives)
	if err != nil {
		return cur, nil, err
	}

	// SMB folders: one already saved must be this user's; a new one (no
	// account yet) gets its account once everything else has been checked,
	// so a form that fails leaves no login behind. Removing one is refused
	// while scans from it are still waiting for review.
	newSMB, err := a.checkSMBFolders(user, uploads)
	if err != nil {
		return cur, nil, err
	}
	removedSMB := removedSMBAccounts(cur.Uploads, uploads)
	if err := a.checkSMBRemovable(user, cur.Uploads, removedSMB); err != nil {
		return cur, nil, err
	}

	usesOwnCloud := false
	for _, f := range append(append([]store.Folder(nil), uploads...), archives...) {
		if f.Kind == storage.KindOwnCloud {
			usesOwnCloud = true
		}
	}
	// The ownCloud connection can be saved before any folder is chosen: it is
	// kept whenever it is filled in, and checked right away.
	wantsConn := usesOwnCloud || strings.TrimSpace(in.OwnCloudURL) != "" || strings.TrimSpace(in.OwnCloudUser) != "" || in.OwnCloudPassword != ""
	var conn storage.Conn
	if wantsConn {
		conn, err = a.resolveConn(cur, in.OwnCloudURL, in.OwnCloudUser, in.OwnCloudPassword)
		if err != nil {
			return cur, nil, err
		}
		if conn.URL == "" || conn.Username == "" || conn.Password == "" {
			return cur, nil, errors.New("enter the ownCloud URL, username and app password")
		}
		if !usesOwnCloud {
			root, err := storage.NewDAV(conn, "")
			if err != nil {
				return cur, nil, err
			}
			if err := root.Ping(ctx); err != nil {
				return cur, nil, fmt.Errorf("ownCloud: %w", err)
			}
		}
	}

	prepare := func(role string, list []store.Folder, prep func(context.Context, string, string, string, storage.Conn) (storage.FS, error)) (map[int]storage.FS, error) {
		opened := map[int]storage.FS{}
		for i, f := range list {
			if f.Kind == storage.KindSMB && f.Path == "" {
				continue // a new SMB folder: opened once its account exists
			}
			fs, err := prep(ctx, user, f.Kind, f.Path, conn)
			if err != nil {
				return nil, fmt.Errorf("%s %q: %w", roleName(role), f.Name, err)
			}
			opened[i] = fs
		}
		return opened, nil
	}
	upFS, err := prepare("upload", uploads, a.prepareUpload)
	if err != nil {
		return cur, nil, err
	}
	arFS, err := prepare("archive", archives, a.prepareArchive)
	if err != nil {
		return cur, nil, err
	}
	if err := checkOverlaps(uploads, upFS, archives, arFS); err != nil {
		return cur, nil, err
	}

	// Everything checks out: create the logins of new SMB folders. Should
	// anything still fail before the settings are saved, they are removed
	// again.
	logins, created, err := a.createSMBFolders(user, uploads, newSMB, upFS)
	defer func() {
		if err != nil {
			for _, account := range created {
				if rerr := a.opts.SMB.Remove(account); rerr != nil {
					log.Printf("remove SMB account %s after a failed save: %v", account, rerr)
				}
			}
		}
	}()
	if err != nil {
		return cur, nil, err
	}

	upTree, err := tree(names(uploads), upFS, len(uploads))
	if err != nil {
		return cur, nil, err
	}
	arTree, err := tree(names(archives), arFS, len(archives))
	if err != nil {
		return cur, nil, err
	}

	next := store.UserSettings{Uploads: uploads, Archives: archives}
	if wantsConn {
		enc, err := a.opts.Box.Seal(conn.Password)
		if err != nil {
			return cur, nil, err
		}
		next.OwnCloudURL, next.OwnCloudUser, next.OwnCloudPasswordEnc = conn.URL, conn.Username, enc
	}

	// What the folders were, for re-mapping what is stored under them.
	oldConn, _ := a.conn(cur)
	oldUp, oldAr := folderRefs(cur.Uploads, oldConn), folderRefs(cur.Archives, oldConn)
	newUp, newAr := folderRefs(next.Uploads, conn), folderRefs(next.Archives, conn)
	uploadsChanged, archivesChanged := !sameFolders(oldUp, newUp), !sameFolders(oldAr, newAr)

	// Save the new paths in the database first, so a failure leaves the old
	// settings and the old paths consistent with each other.
	if err := a.DB.SaveUserSettings(user, next); err != nil {
		return cur, nil, fmt.Errorf("save settings: %w", err)
	}
	// Each side is re-mapped only if there was something before to map from
	// (a user who has only just chosen their first folders has nothing stored).
	keep := func(p string) (string, bool) { return p, true }
	upRemap, arRemap := store.Remap(keep), store.Remap(keep)
	if len(oldUp) > 0 {
		upRemap = storage.NewRemap(oldUp, newUp)
	}
	if len(oldAr) > 0 {
		arRemap = storage.NewRemap(oldAr, newAr)
		if archivesChanged {
			if err := a.DB.RemapCatalog(user, arRemap); err != nil {
				log.Printf("remap catalog of %s: %v", user, err)
			}
			if err := a.DB.RemapCorrections(user, arRemap); err != nil {
				log.Printf("remap corrections of %s: %v", user, err)
			}
		}
	}
	if (uploadsChanged && len(oldUp) > 0) || (archivesChanged && len(oldAr) > 0) {
		if err := a.DB.RemapPending(user, upRemap, arRemap); err != nil {
			log.Printf("remap queue of %s: %v", user, err)
		}
	}

	u.mu.Lock()
	u.settings = next
	u.upload, u.archive, u.openErr = upTree, arTree, nil
	u.mu.Unlock()

	credsChanged := oldConn != conn
	// Watch exactly when both kinds of folder are there (reconcileWatcher
	// stops watching otherwise): restart if the upload folders or their login
	// changed, or if watching should now be on (or off) and is not.
	if uploadsChanged || (credsChanged && containsKind(next.Uploads, storage.KindOwnCloud)) || next.Configured() != u.watching() {
		u.reconcileWatcher()
	}
	if archivesChanged || (credsChanged && containsKind(next.Archives, storage.KindOwnCloud)) {
		// A run (even a paused one) still works on the old archive.
		u.Tracker.Stop()
		u.autoIndex()
	}
	// Removed SMB folders: the queue items from them are gone with the
	// re-mapping above; now their logins, shares and inboxes go too.
	for _, account := range removedSMB {
		if rerr := a.opts.SMB.Remove(account); rerr != nil {
			log.Printf("remove SMB account %s of %s: %v", account, user, rerr)
		}
	}
	return next, logins, nil
}

// roleName is what one folder of a list is called in messages, as in the
// UI: the upload folders are "inbox folders", and each archive folder is an
// "archive" of its own. rolePlural is the same for several.
func roleName(role string) string {
	if role == "upload" {
		return "inbox folder"
	}
	return role
}

func rolePlural(role string) string {
	if role == "upload" {
		return "inbox folders"
	}
	return role + "s"
}

func names(list []store.Folder) []string {
	out := make([]string, len(list))
	for i, f := range list {
		out[i] = f.Name
	}
	return out
}

func containsKind(list []store.Folder, kind string) bool {
	for _, f := range list {
		if f.Kind == kind {
			return true
		}
	}
	return false
}

// checkOverlaps refuses sets of folders that would confuse the app:
//   - the same folder twice;
//   - an upload folder that is, or is inside, an archive folder (new scans
//     would be indexed as already filed);
//   - archive folders inside one another (their files would be indexed twice).
func checkOverlaps(uploads []store.Folder, upFS map[int]storage.FS, archives []store.Folder, arFS map[int]storage.FS) error {
	// A new SMB folder isn't open yet (it has no account), and can't be the
	// same as anything else.
	opened := func(m map[int]storage.FS, i int) bool { return m[i] != nil }
	for i := range uploads {
		for j := i + 1; j < len(uploads); j++ {
			if !opened(upFS, i) || !opened(upFS, j) {
				continue
			}
			if upFS[i].Identity() == upFS[j].Identity() {
				return fmt.Errorf("the inbox folders %q and %q are the same folder", uploads[i].Name, uploads[j].Name)
			}
		}
	}
	for i := range archives {
		for j := i + 1; j < len(archives); j++ {
			a, b := arFS[i].Identity(), arFS[j].Identity()
			if inside(a, b) || inside(b, a) {
				return fmt.Errorf("the archives %q and %q must not contain each other: their files would be indexed twice", archives[i].Name, archives[j].Name)
			}
		}
	}
	for i := range uploads {
		if !opened(upFS, i) {
			continue
		}
		for j := range archives {
			if inside(upFS[i].Identity(), arFS[j].Identity()) {
				return fmt.Errorf("the inbox folder %q must not be the archive %q or inside it: new documents would be indexed as already filed", uploads[i].Name, archives[j].Name)
			}
		}
	}
	return nil
}

// prepareUpload opens an upload folder, creating it if it doesn't exist.
func (a *App) prepareUpload(ctx context.Context, user, kind, folder string, conn storage.Conn) (storage.FS, error) {
	if kind == storage.KindSMB {
		return a.openSMB(user, folder)
	}
	if kind == storage.KindLocal {
		abs, err := a.checkLocal(user, folder)
		if err != nil {
			return nil, err
		}
		if err := mkdirAll(abs); err != nil {
			return nil, err
		}
		return storage.NewLocal(abs)
	}
	root, err := storage.NewDAV(conn, "")
	if err != nil {
		return nil, err
	}
	if err := root.Ping(ctx); err != nil {
		return nil, err
	}
	if folder != "" {
		if err := root.MkdirAll(ctx, folder); err != nil {
			return nil, err
		}
	}
	return storage.NewDAV(conn, folder)
}

// prepareArchive opens an archive folder, which must already exist.
func (a *App) prepareArchive(ctx context.Context, user, kind, folder string, conn storage.Conn) (storage.FS, error) {
	if kind == storage.KindLocal {
		abs, err := a.checkLocal(user, folder)
		if err != nil {
			return nil, err
		}
		f, err := storage.NewLocal(abs)
		if err != nil {
			return nil, fmt.Errorf("%s does not exist or is not a folder", abs)
		}
		return f, nil
	}
	f, err := storage.NewDAV(conn, folder)
	if err != nil {
		return nil, err
	}
	if err := f.Ping(ctx); err != nil {
		if errors.Is(err, storage.ErrNotExist) {
			return nil, fmt.Errorf("%q does not exist in ownCloud", folder)
		}
		return nil, err
	}
	return f, nil
}

// BrowseResult is one level of the folder picker.
type BrowseResult struct {
	Path    string
	Parent  string
	Entries []BrowseEntry
}

type BrowseEntry struct {
	Name string
	Path string
}

// BrowseInput selects what to list: a folder on the server, or a folder in
// ownCloud reached with the given (possibly not yet saved) connection.
type BrowseInput struct {
	Kind             string
	Path             string
	OwnCloudURL      string
	OwnCloudUser     string
	OwnCloudPassword string
}

// Browse lists the subfolders of a folder for the folder picker. Folders on
// the server are listed with absolute paths (and confined to LocalRoot, if
// set); ownCloud folders with paths relative to the ownCloud URL.
func (a *App) Browse(ctx context.Context, user string, in BrowseInput) (BrowseResult, error) {
	switch in.Kind {
	case storage.KindLocal:
		return a.browseLocal(ctx, user, in.Path)
	case storage.KindOwnCloud:
		conn, err := a.resolveConn(a.User(user).Settings(), in.OwnCloudURL, in.OwnCloudUser, in.OwnCloudPassword)
		if err != nil {
			return BrowseResult{}, err
		}
		if conn.URL == "" || conn.Username == "" || conn.Password == "" {
			return BrowseResult{}, errors.New("enter the ownCloud URL, username and app password first")
		}
		return browseTree(ctx, func() (storage.FS, error) { return storage.NewDAV(conn, "") }, strings.Trim(in.Path, "/"), "")
	}
	return BrowseResult{}, errors.New("unknown storage kind")
}

// MakeFolder creates a folder called name inside the folder in.Path, on the
// server or in ownCloud like Browse (and with the same confinement), and
// returns its path as Browse lists it. It refuses a name that is already
// taken, so a typo doesn't silently pick an existing folder.
func (a *App) MakeFolder(ctx context.Context, user string, in BrowseInput, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") || storage.IsHidden(name) {
		return "", errors.New("enter a folder name without slashes that doesn't start with a dot")
	}
	parent, err := a.Browse(ctx, user, in)
	if err != nil {
		return "", err
	}
	for _, e := range parent.Entries {
		if strings.EqualFold(e.Name, name) {
			return "", fmt.Errorf("a folder called %q already exists here", e.Name)
		}
	}
	switch in.Kind {
	case storage.KindLocal:
		abs, err := a.checkLocal(user, filepath.Join(parent.Path, name))
		if err != nil {
			return "", err
		}
		if err := os.Mkdir(abs, 0o755); err != nil {
			if errors.Is(err, os.ErrExist) {
				return "", fmt.Errorf("%q already exists here", name)
			}
			return "", err
		}
		return abs, nil
	case storage.KindOwnCloud:
		conn, err := a.resolveConn(a.User(user).Settings(), in.OwnCloudURL, in.OwnCloudUser, in.OwnCloudPassword)
		if err != nil {
			return "", err
		}
		root, err := storage.NewDAV(conn, "")
		if err != nil {
			return "", err
		}
		rel := storage.Join(parent.Path, name)
		if err := root.MkdirAll(ctx, rel); err != nil {
			return "", err
		}
		return rel, nil
	}
	return "", errors.New("unknown storage kind")
}

func (a *App) browseLocal(ctx context.Context, user, reqPath string) (BrowseResult, error) {
	confined, err := a.LocalRootFor(user)
	if err != nil {
		return BrowseResult{}, err
	}
	root := confined
	if root == "" {
		root = string(filepath.Separator)
	}
	if strings.TrimSpace(reqPath) == "" {
		reqPath = root
	}
	abs, err := filepath.Abs(reqPath)
	if err != nil {
		return BrowseResult{}, err
	}
	abs = resolveExisting(abs)
	if confined != "" && !within(root, abs) {
		return BrowseResult{}, fmt.Errorf("folders must be inside %s", root)
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return BrowseResult{}, err
	}
	if rel == "." {
		rel = ""
	}
	return browseTree(ctx, func() (storage.FS, error) { return storage.NewLocal(root) }, filepath.ToSlash(rel), root)
}

// browseTree lists the folders in dir of a tree. For a tree on the server,
// base is its absolute root and result paths are absolute; otherwise paths
// stay relative.
func browseTree(ctx context.Context, open func() (storage.FS, error), dir, base string) (BrowseResult, error) {
	f, err := open()
	if err != nil {
		return BrowseResult{}, err
	}
	dir, err = storage.Clean(dir)
	if err != nil {
		return BrowseResult{}, err
	}
	entries, err := f.List(ctx, dir)
	if err != nil {
		return BrowseResult{}, fmt.Errorf("not a folder: %w", err)
	}

	display := func(rel string) string {
		if base == "" {
			return rel
		}
		return filepath.Join(base, filepath.FromSlash(rel))
	}

	res := BrowseResult{Path: display(dir), Entries: []BrowseEntry{}}
	if dir != "" {
		parent := ""
		if i := strings.LastIndex(dir, "/"); i >= 0 {
			parent = dir[:i]
		}
		res.Parent = display(parent)
	}
	for _, e := range entries {
		if !e.IsDir || storage.IsHidden(e.Name) {
			continue
		}
		res.Entries = append(res.Entries, BrowseEntry{Name: e.Name, Path: display(storage.Join(dir, e.Name))})
	}
	sortEntries(res.Entries)
	return res, nil
}
