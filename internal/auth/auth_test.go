package auth

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func mustHash(t *testing.T, pw string) string {
	t.Helper()
	h, err := HashPassword(pw)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestHashAndVerifyPassword(t *testing.T) {
	h := mustHash(t, "correct horse")
	if !strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Errorf("unexpected hash format %q", h)
	}
	if !VerifyPassword(h, "correct horse") {
		t.Error("the right password should verify")
	}
	for _, wrong := range []string{"", "correct horse ", "Correct horse", strings.Repeat("x", MaxPasswordLen+1)} {
		if VerifyPassword(h, wrong) {
			t.Errorf("%q must not verify", wrong)
		}
	}
	if h2 := mustHash(t, "correct horse"); h2 == h {
		t.Error("hashes of the same password must differ (random salt)")
	}
}

func TestHashPasswordRejectsEmptyAndHugePasswords(t *testing.T) {
	if _, err := HashPassword(""); err == nil {
		t.Error("expected an error for an empty password")
	}
	if _, err := HashPassword(strings.Repeat("x", MaxPasswordLen+1)); err == nil {
		t.Error("expected an error for an overlong password")
	}
}

func TestVerifyPasswordRejectsMalformedHashes(t *testing.T) {
	for _, bad := range []string{
		"", "plaintext", "$argon2i$v=19$m=65536,t=3,p=2$c2FsdA$a2V5",
		"$argon2id$v=18$m=65536,t=3,p=2$c2FsdA$a2V5",
		"$argon2id$v=19$m=99999999,t=3,p=2$c2FsdA$a2V5", // would allocate ~100 GB
		"$argon2id$v=19$m=65536,t=3,p=2$!!!$a2V5",
		"$argon2id$v=19$m=65536,t=3,p=2$c2FsdA",
	} {
		if VerifyPassword(bad, "x") {
			t.Errorf("%q must not verify", bad)
		}
		if ValidateHash(bad) == nil {
			t.Errorf("%q must not validate", bad)
		}
	}
}

func TestParseUsersEnv(t *testing.T) {
	h1, h2 := mustHash(t, "a"), mustHash(t, "b")
	got, err := ParseUsersEnv("alice:" + h1 + "; bob:" + h2 + "\n\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Username != "alice" || got[0].PasswordHash != h1 || got[1].Username != "bob" || got[1].PasswordHash != h2 {
		t.Errorf("got %+v", got)
	}
	if _, err := ParseUsersEnv("alice-without-hash"); err == nil {
		t.Error("expected an error for an entry without a hash")
	}
	if got, _ := ParseUsersEnv("  "); len(got) != 0 {
		t.Errorf("blank value should give no users, got %+v", got)
	}
}

func TestNewUsersValidatesAndLaterListsOverride(t *testing.T) {
	h1, h2 := mustHash(t, "file"), mustHash(t, "env")
	u, err := NewUsers(
		[]User{{"alice", h1}, {"bob", h1}},
		[]User{{"alice", h2}, {"carol", h2}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(u.Names(), ","); got != "alice,bob,carol" {
		t.Errorf("names = %s", got)
	}
	if !u.Authenticate("alice", "env") || u.Authenticate("alice", "file") {
		t.Error("the later list should override the earlier one")
	}
	if !u.Authenticate("bob", "file") || u.Authenticate("bob", "env") {
		t.Error("bob keeps his own password")
	}
	if u.Authenticate("nobody", "file") || u.Authenticate("alice", "") {
		t.Error("unknown users and empty passwords must fail")
	}

	for name, list := range map[string][]User{
		"no hash":         {{"alice", ""}},
		"plain password":  {{"alice", "secret"}},
		"bad username":    {{"al ice", h1}},
		"empty username":  {{"", h1}},
		"colon":           {{"a:b", h1}},
		"leading dash":    {{"-alice", h1}},
		"path-like":       {{"../alice", h1}},
		"too long a name": {{strings.Repeat("a", 65), h1}},
	} {
		if _, err := NewUsers(list); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if _, err := NewUsers(); err == nil {
		t.Error("expected an error with no users")
	}
}

// What Docker Compose makes of an undoubled hash in .env: $argon2id, $v, $m
// and $salt are read as (unset) variables and vanish.
func TestAMangledHashGetsAHintAboutDollarSigns(t *testing.T) {
	_, err := NewUsers([]User{{"alice", "=19=65536,t=3,p=2"}})
	if err == nil || !strings.Contains(err.Error(), "$$") || !strings.Contains(err.Error(), "alice") {
		t.Errorf("got %v, want a hint about writing $$ in Docker Compose / .env files", err)
	}
	// A hash that starts right but is broken gets the generic advice only.
	_, err = NewUsers([]User{{"alice", "$argon2i$bad"}})
	if err == nil || strings.Contains(err.Error(), "$$") {
		t.Errorf("got %v, want no Compose hint", err)
	}
}

func TestSessionsExpire(t *testing.T) {
	s := NewSessions()
	now := time.Now()
	s.now = func() time.Time { return now }

	tok, err := s.Create("alice")
	if err != nil {
		t.Fatal(err)
	}
	if u, ok := s.User(tok); !ok || u != "alice" {
		t.Fatalf("got (%q, %v)", u, ok)
	}
	if _, ok := s.User("not-a-token"); ok {
		t.Error("unknown token must not resolve")
	}
	if _, ok := s.User(""); ok {
		t.Error("empty token must not resolve")
	}

	now = now.Add(SessionTTL + time.Second)
	if _, ok := s.User(tok); ok {
		t.Error("expired session must not resolve")
	}
}

func TestSessionsDelete(t *testing.T) {
	s := NewSessions()
	t1, _ := s.Create("alice")
	t2, _ := s.Create("alice")
	t3, _ := s.Create("bob")
	s.Delete(t1)
	if _, ok := s.User(t1); ok {
		t.Error("deleted session must not resolve")
	}
	s.DeleteUser("alice")
	if _, ok := s.User(t2); ok {
		t.Error("DeleteUser should end all of alice's sessions")
	}
	if _, ok := s.User(t3); !ok {
		t.Error("bob must stay logged in")
	}
}

// --- HTTP ---

func testServer(t *testing.T, opts Options) (*Auth, http.Handler) {
	t.Helper()
	users, err := NewUsers([]User{{"alice", mustHash(t, "s3cret")}})
	if err != nil {
		t.Fatal(err)
	}
	a := New(users, opts)
	mux := http.NewServeMux()
	a.Register(mux)
	mux.HandleFunc("GET /api/data", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("data for " + UserFrom(r.Context())))
	})
	mux.HandleFunc("GET /thumbnail/1", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("png")) })
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("spa")) })
	return a, a.Middleware(mux)
}

func post(h http.Handler, path string, body any, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", path, bytes.NewReader(b))
	req.RemoteAddr = "192.0.2.1:1234"
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func login(t *testing.T, h http.Handler) *http.Cookie {
	t.Helper()
	rec := post(h, "/api/login", map[string]string{"username": "alice", "password": "s3cret"})
	if rec.Code != 200 {
		t.Fatalf("login status = %d: %s", rec.Code, rec.Body.String())
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == CookieName {
			return c
		}
	}
	t.Fatal("no session cookie set")
	return nil
}

func TestMiddlewareProtectsTheAPIButNotTheUI(t *testing.T) {
	_, h := testServer(t, Options{})
	for _, path := range []string{"/api/data", "/api/me", "/thumbnail/1", "/api/pending"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without a session: status %d, want 401", path, rec.Code)
		}
	}
	for _, path := range []string{"/", "/login", "/assets/app.js"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 {
			t.Errorf("%s should be public, status %d", path, rec.Code)
		}
	}
}

func TestLoginGrantsAccessAndLogoutRevokesIt(t *testing.T) {
	_, h := testServer(t, Options{})
	cookie := login(t, h)

	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" {
		t.Errorf("cookie should be HttpOnly, SameSite=Lax, Path=/: %+v", cookie)
	}
	if cookie.Secure {
		t.Error("cookie must not be Secure over plain HTTP")
	}

	req := httptest.NewRequest("GET", "/api/data", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Body.String() != "data for alice" {
		t.Errorf("status %d body %q", rec.Code, rec.Body.String())
	}

	if rec := post(h, "/api/logout", nil, cookie); rec.Code != 204 {
		t.Fatalf("logout status = %d", rec.Code)
	}
	req = httptest.NewRequest("GET", "/api/data", nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("after logout: status %d, want 401", rec.Code)
	}
}

func TestLoginRejectsWrongCredentialsWithoutSayingWhich(t *testing.T) {
	_, h := testServer(t, Options{})
	a := post(h, "/api/login", map[string]string{"username": "alice", "password": "wrong"})
	b := post(h, "/api/login", map[string]string{"username": "nobody", "password": "s3cret"})
	if a.Code != 401 || b.Code != 401 {
		t.Fatalf("statuses %d, %d, want 401", a.Code, b.Code)
	}
	if a.Body.String() != b.Body.String() {
		t.Errorf("responses must not reveal whether the user exists: %q vs %q", a.Body.String(), b.Body.String())
	}
	if len(a.Result().Cookies()) != 0 {
		t.Error("no cookie on a failed login")
	}
}

func TestLoginCookieIsSecureBehindATLSProxy(t *testing.T) {
	_, h := testServer(t, Options{})
	b, _ := json.Marshal(map[string]string{"username": "alice", "password": "s3cret"})
	req := httptest.NewRequest("POST", "/api/login", bytes.NewReader(b))
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if c := rec.Result().Cookies(); len(c) != 1 || !c[0].Secure {
		t.Errorf("expected a Secure cookie, got %+v", c)
	}
}

func TestLoginIsRateLimitedAfterRepeatedFailures(t *testing.T) {
	_, h := testServer(t, Options{})
	for i := 0; i < 8; i++ {
		if rec := post(h, "/api/login", map[string]string{"username": "alice", "password": "wrong"}); rec.Code != 401 {
			t.Fatalf("attempt %d: status %d", i, rec.Code)
		}
	}
	// Even the right password is refused while blocked.
	rec := post(h, "/api/login", map[string]string{"username": "alice", "password": "s3cret"})
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Errorf("status %d, want 429 with Retry-After", rec.Code)
	}
}

func TestSessionOfARemovedUserStopsWorking(t *testing.T) {
	a, h := testServer(t, Options{})
	cookie := login(t, h)
	a.users = &Users{hash: map[string]string{"bob": dummyHash}, order: []string{"bob"}}

	req := httptest.NewRequest("GET", "/api/data", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status %d, want 401 once the account is gone from the config", rec.Code)
	}
}

func TestPasswordHashEndpoint(t *testing.T) {
	_, h := testServer(t, Options{})
	rec := post(h, "/api/password-hash", map[string]string{"password": "my password"})
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("the response must not be cacheable")
	}
	var out struct{ Hash string }
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(out.Hash, "my password") {
		t.Errorf("returned hash %q does not verify", out.Hash)
	}

	if rec := post(h, "/api/password-hash", map[string]string{"password": ""}); rec.Code != 400 {
		t.Errorf("empty password: status %d, want 400", rec.Code)
	}
	if rec := post(h, "/api/password-hash", map[string]string{"password": strings.Repeat("x", 300)}); rec.Code != 400 {
		t.Errorf("overlong password: status %d, want 400", rec.Code)
	}
}

func TestPasswordHashEndpointIsRateLimited(t *testing.T) {
	_, h := testServer(t, Options{})
	var last int
	for i := 0; i < 25; i++ {
		last = post(h, "/api/password-hash", map[string]string{"password": "x"}).Code
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("status %d, want 429 after the budget is used up", last)
	}
}

func TestPasswordHashEndpointCanBeDisabled(t *testing.T) {
	_, h := testServer(t, Options{DisablePasswordHelper: true})
	if rec := post(h, "/api/password-hash", map[string]string{"password": "x"}); rec.Code == 200 {
		t.Errorf("the helper should be off, got status %d", rec.Code)
	}
}

func TestFixedAuthTreatsEveryRequestAsThatUser(t *testing.T) {
	a := Fixed("alice")
	h := a.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(UserFrom(r.Context())))
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/anything", nil))
	if rec.Body.String() != "alice" {
		t.Errorf("got %q", rec.Body.String())
	}
}

func TestSetupModeWithNoUsers(t *testing.T) {
	a := New(nil, Options{})
	mux := http.NewServeMux()
	a.Register(mux)
	h := a.Middleware(mux)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/auth-status", nil))
	var st map[string]bool
	json.Unmarshal(rec.Body.Bytes(), &st)
	if rec.Code != 200 || !st["setup"] || !st["passwordHelper"] {
		t.Errorf("status = %d %v", rec.Code, st)
	}

	if rec := post(h, "/api/login", map[string]string{"username": "alice", "password": "x"}); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("login in setup mode: status %d, want 503", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/me", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("/api/me in setup mode: status %d, want 401", rec.Code)
	}
	// The whole point of setup mode:
	if rec := post(h, "/api/password-hash", map[string]string{"password": "first"}); rec.Code != 200 {
		t.Errorf("the password helper must work in setup mode, status %d", rec.Code)
	}
}

func TestAuthStatusWhenConfigured(t *testing.T) {
	_, h := testServer(t, Options{DisablePasswordHelper: true})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/auth-status", nil))
	var st map[string]bool
	json.Unmarshal(rec.Body.Bytes(), &st)
	if rec.Code != 200 || st["setup"] || st["passwordHelper"] {
		t.Errorf("status = %d %v", rec.Code, st)
	}
}

func TestConcurrentLoginsCannotExceedTheBudget(t *testing.T) {
	_, h := testServer(t, Options{})
	const tries = 40
	codes := make(chan int, tries)
	var wg sync.WaitGroup
	for i := 0; i < tries; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- post(h, "/api/login", map[string]string{"username": "alice", "password": "wrong"}).Code
		}()
	}
	wg.Wait()
	close(codes)
	checked := 0
	for c := range codes {
		if c == http.StatusUnauthorized {
			checked++
		}
	}
	// Only as many passwords are tried as the budget allows; the rest are
	// refused without checking.
	if checked != 8 {
		t.Errorf("%d passwords were checked, want 8", checked)
	}
}

func TestASuccessfulLoginDoesNotUseUpTheAddressBudget(t *testing.T) {
	_, h := testServer(t, Options{})
	for i := 0; i < 12; i++ {
		login(t, h)
	}
}

func TestLimiterTakeAndUndo(t *testing.T) {
	l := newLimiter(2, time.Minute)
	if !l.Take("k") || !l.Take("k") {
		t.Fatal("first two takes refused")
	}
	if l.Take("k") {
		t.Fatal("third take allowed")
	}
	l.Undo("k")
	if !l.Take("k") {
		t.Fatal("take after undo refused")
	}
}

func TestLimiterSweepsExpiredKeys(t *testing.T) {
	now := time.Now()
	l := newLimiter(1, time.Minute)
	l.now = func() time.Time { return now }
	for i := 0; i < maxLimiterKeys; i++ {
		l.Take("k" + strconv.Itoa(i))
	}
	now = now.Add(2 * time.Minute)
	l.Take("fresh")
	if len(l.events) != 1 {
		t.Errorf("%d keys kept, want 1", len(l.events))
	}
}
