package auth

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"time"
)

// CookieName is the session cookie.
const CookieName = "docifier_session"

type ctxKey struct{}

// UserFrom returns the logged-in user of a request that passed Middleware.
func UserFrom(ctx context.Context) string {
	u, _ := ctx.Value(ctxKey{}).(string)
	return u
}

// WithUser returns ctx carrying user as the logged-in user.
func WithUser(ctx context.Context, user string) context.Context {
	return context.WithValue(ctx, ctxKey{}, user)
}

// Options tune Auth.
type Options struct {
	// DisablePasswordHelper turns off the public /api/password-hash
	// endpoint behind the /password page.
	DisablePasswordHelper bool
}

// Auth authenticates requests: login/logout endpoints, the session cookie,
// and the middleware that rejects unauthenticated API access. With no users
// configured (users == nil) it is in setup mode: nobody can log in, but the
// /password helper works so the first hash can be created.
type Auth struct {
	users    *Users
	Sessions *Sessions
	opts     Options

	// fixed, when set, treats every request as made by that user. Only for
	// tests and tools that exercise the API without logging in.
	fixed string

	failures *limiter // failed logins per client address and per username
	helper   *limiter // password-helper calls per client address
}

// New returns an Auth for users; nil users means setup mode.
func New(users *Users, opts Options) *Auth {
	return &Auth{
		users:    users,
		Sessions: NewSessions(),
		opts:     opts,
		failures: newLimiter(8, 10*time.Minute),
		helper:   newLimiter(20, time.Minute),
	}
}

// Fixed returns an Auth that treats every request as made by user, without
// any login. For tests.
func Fixed(user string) *Auth {
	a := New(&Users{hash: map[string]string{user: dummyHash}, order: []string{user}}, Options{})
	a.fixed = user
	return a
}

// Register adds the auth endpoints to mux.
func (a *Auth) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/login", a.handleLogin)
	mux.HandleFunc("POST /api/logout", a.handleLogout)
	mux.HandleFunc("GET /api/me", a.handleMe)
	mux.HandleFunc("GET /api/auth-status", a.handleStatus)
	if !a.opts.DisablePasswordHelper {
		mux.HandleFunc("POST /api/password-hash", a.handlePasswordHash)
	}
}

// publicAPI are the /api/ paths reachable without a session.
var publicAPI = map[string]bool{
	"/api/login":         true,
	"/api/logout":        true,
	"/api/auth-status":   true,
	"/api/password-hash": true,
}

func needsAuth(path string) bool {
	if strings.HasPrefix(path, "/thumbnail/") {
		return true
	}
	return strings.HasPrefix(path, "/api/") && !publicAPI[path]
}

// Middleware rejects API requests without a valid session with 401 and
// otherwise passes the user on in the request context. The static UI files
// are public (they hold no data); everything that does is under /api/ or
// /thumbnail/.
func (a *Auth) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !needsAuth(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		user, ok := a.userOf(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not logged in"})
			return
		}
		next.ServeHTTP(w, r.WithContext(WithUser(r.Context(), user)))
	})
}

// userOf resolves the request's session to a user that is still configured
// (an account removed from the config loses access at once).
func (a *Auth) userOf(r *http.Request) (string, bool) {
	if a.fixed != "" {
		return a.fixed, true
	}
	if a.users == nil {
		return "", false
	}
	c, err := r.Cookie(CookieName)
	if err != nil {
		return "", false
	}
	user, ok := a.Sessions.User(c.Value)
	if !ok || !a.users.Has(user) {
		return "", false
	}
	return user, true
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (a *Auth) handleLogin(w http.ResponseWriter, r *http.Request) {
	var c credentials
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&c); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	if a.users == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no users are configured yet"})
		return
	}

	// Every attempt is counted before the password is checked (and given
	// back if it was right), so parallel requests can't run more guesses than
	// the budget allows. Usernames longer than any valid one share a key, so
	// junk names can't make the limiter hold arbitrarily long keys.
	ipKey, userKey := "ip:"+clientIP(r), "user:"+truncateKey(c.Username, 65)
	if !a.failures.Take(ipKey) {
		tooManyLogins(w)
		return
	}
	if !a.failures.Take(userKey) {
		a.failures.Undo(ipKey)
		tooManyLogins(w)
		return
	}

	release, ok := acquireHashSlot(r.Context())
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "the server is busy, try again"})
		return
	}
	authenticated := a.users.Authenticate(c.Username, c.Password)
	release()
	if !authenticated {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid username or password"})
		return
	}
	a.failures.Undo(ipKey)
	a.failures.Reset(userKey)

	token, err := a.Sessions.Create(c.Username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not start a session"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(SessionTTL / time.Second),
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]string{"username": c.Username})
}

func (a *Auth) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(CookieName); err == nil {
		a.Sessions.Delete(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode})
	w.WriteHeader(http.StatusNoContent)
}

// handleStatus tells the login page whether the server still needs its
// users configured and whether the password helper is available.
func (a *Auth) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{
		"setup":          a.users == nil && a.fixed == "",
		"passwordHelper": !a.opts.DisablePasswordHelper,
	})
}

func (a *Auth) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"username": UserFrom(r.Context())})
}

// handlePasswordHash backs the /password page: it hashes a password so it
// can be pasted into the configuration. It is public because it is needed
// before any user exists, so it is rate limited, takes small bodies, never
// logs or stores the password and is marked uncacheable. (The password does
// travel to the server: use it over HTTPS or on localhost, or hash with
// `docifier hash-password` instead.)
func (a *Auth) handlePasswordHash(w http.ResponseWriter, r *http.Request) {
	if !a.helper.Take("helper:" + clientIP(r)) {
		w.Header().Set("Retry-After", "60")
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many requests, try again in a minute"})
		return
	}

	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	release, ok := acquireHashSlot(r.Context())
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "the server is busy, try again"})
		return
	}
	hash, err := HashPassword(body.Password)
	release()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"hash": hash})
}

func tooManyLogins(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "600")
	writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many failed logins, try again later"})
}

// truncateKey caps a client-chosen string used as a limiter key.
func truncateKey(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// hashSlots bounds how many argon2id computations run at once. Each one
// allocates 64 MiB, so without a bound a burst of logins (or password-helper
// calls) from many addresses could exhaust the server's memory.
var hashSlots = make(chan struct{}, 4)

// acquireHashSlot waits for a free slot, or gives up when the request ends.
func acquireHashSlot(ctx context.Context) (release func(), ok bool) {
	select {
	case hashSlots <- struct{}{}:
		return func() { <-hashSlots }, true
	case <-ctx.Done():
		return nil, false
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// isHTTPS reports whether the browser reached us over TLS, directly or via
// a reverse proxy that says so, so the cookie can be marked Secure.
func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}
