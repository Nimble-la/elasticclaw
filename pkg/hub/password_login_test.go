package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/elasticclaw/elasticclaw/pkg/types"
	"nhooyr.io/websocket"
)

func passwordLoginServer(t *testing.T, password string) *Server {
	t.Helper()
	s, err := NewServer("", filepath.Join(t.TempDir(), "hub.db"), t.TempDir(), &types.HubConfig{
		Token: "hub-token", ClawToken: "claw-token", UIPassword: password,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.db.Close() })
	if _, err := s.db.Exec(`INSERT INTO tenants(id,name,token,claw_token,created_at) VALUES('tenant','test','hub-token','claw-token',?)`, time.Now()); err != nil {
		t.Fatal(err)
	}
	return s
}

func postLogin(s *Server, password string, edit func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "http://localhost:8080/api/auth/login", strings.NewReader(`{"password":"`+password+`"}`))
	r.RemoteAddr = "127.0.0.1:5000"
	if edit != nil {
		edit(r)
	}
	w := httptest.NewRecorder()
	s.handleWebLogin(w, r)
	return w
}

func loginSession(t *testing.T, s *Server, password string) string {
	t.Helper()
	w := postLogin(s, password, nil)
	var body struct{ HubToken string }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusOK || body.HubToken == "" {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	return body.HubToken
}

func TestPasswordLoginReturnsSessionNotHubToken(t *testing.T) {
	s := passwordLoginServer(t, "correct-horse")
	session := loginSession(t, s, "correct-horse")
	if strings.Contains(session, "hub-token") {
		t.Fatal("login returned the hub token")
	}

	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	call := func(h http.HandlerFunc, target, bearer string) int {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		h(w, r)
		return w.Code
	}
	handlers := map[string]http.HandlerFunc{
		"api": s.withAuth(ok), "web": s.withWebAuth(ok), "admin": s.withWebAdminAuth(ok), "config": s.withConfigMutationAuth(ok),
	}
	for name, h := range handlers {
		for token, want := range map[string]int{
			session: 200, "hub-token": 200, session + "x": 401, "pw1.": 401, "pw1.9999999999.": 401, "wrong": 401, "": 401,
		} {
			if got := call(h, "/", token); got != want {
				t.Errorf("%s with %q: %d, want %d", name, token, got, want)
			}
		}
	}
	if got := call(handlers["config"], "/?token="+session, ""); got != 401 {
		t.Errorf("config change with a session in the URL: %d", got)
	}
	// Past authentication, an unknown claw is not found.
	if got := call(s.handleTerminal, "/api/terminal/none?token="+session, ""); got != 404 {
		t.Errorf("terminal: %d, want 404", got)
	}
	if got := call(s.handleTerminal, "/api/terminal/none?token="+session+"x", ""); got != 401 {
		t.Errorf("terminal with a bad session: %d, want 401", got)
	}

	s.hubCfg.Auth = &types.AuthConfig{DisablePasswordAuth: true}
	if got := call(handlers["web"], "/", session); got != 401 {
		t.Errorf("session after password login was disabled: %d", got)
	}
	s.hubCfg.Auth = nil
	s.hubCfg.UIPassword = "changed"
	if got := call(handlers["web"], "/", session); got != 401 {
		t.Errorf("session after the password changed: %d", got)
	}
}

func TestPasswordSessionExpires(t *testing.T) {
	now := time.Now()
	token := signPasswordSession("secret", "pw", now.Add(time.Minute))
	if !validPasswordSession("secret", "pw", token, now) {
		t.Fatal("fresh session refused")
	}
	if validPasswordSession("secret", "pw", token, now.Add(2*time.Minute)) {
		t.Fatal("expired session accepted")
	}
	if validPasswordSession("other", "pw", token, now) || validPasswordSession("", "pw", token, now) {
		t.Fatal("session accepted with another secret")
	}
	github, err := signGitHubSession("secret", "octocat", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if validPasswordSession("secret", "pw", github, now) {
		t.Fatal("GitHub session accepted as a password session")
	}
	if _, ok := verifyGitHubSession("secret", token); ok {
		t.Fatal("password session accepted as a GitHub session")
	}
}

func TestDefaultPasswordOnlyWorksLocally(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*http.Request)
		want int
	}{
		"local": {nil, 200},
		"ipv6":  {func(r *http.Request) { r.RemoteAddr, r.Host = "[::1]:5000", "[::1]:8080" }, 200},
		"local dev UI": {func(r *http.Request) {
			r.Header.Set("Origin", "http://localhost:3000")
			r.Header.Set("X-Forwarded-For", "::1")
		}, 200},
		"remote":             {func(r *http.Request) { r.RemoteAddr = "203.0.113.5:5000" }, 403},
		"behind a proxy":     {func(r *http.Request) { r.Header.Set("X-Forwarded-For", "203.0.113.5") }, 403},
		"spoofed first hop":  {func(r *http.Request) { r.Header.Set("X-Forwarded-For", "127.0.0.1, 203.0.113.5") }, 403},
		"public host":        {func(r *http.Request) { r.Host = "hub.example.com" }, 403},
		"public proxy host":  {func(r *http.Request) { r.Header.Set("X-Forwarded-Host", "hub.example.com") }, 403},
		"another site":       {func(r *http.Request) { r.Header.Set("Origin", "https://example.com") }, 403},
		"sandboxed web page": {func(r *http.Request) { r.Header.Set("Origin", "null") }, 403},
	} {
		if got := postLogin(passwordLoginServer(t, ""), "admin", tc.edit).Code; got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
	remote := func(r *http.Request) { r.RemoteAddr = "203.0.113.5:5000" }
	if got := postLogin(passwordLoginServer(t, "admin"), "admin", remote).Code; got != 403 {
		t.Errorf("configured password admin from elsewhere: %d", got)
	}
	if got := postLogin(passwordLoginServer(t, "correct-horse"), "correct-horse", remote).Code; got != 200 {
		t.Errorf("own password from elsewhere: %d", got)
	}
}

func TestPasswordLoginLimitsFailuresPerClient(t *testing.T) {
	s := passwordLoginServer(t, "correct-horse")
	from := func(hops string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("X-Forwarded-For", hops) }
	}
	for i := range maxFailedLogins {
		// The first hop comes from the client and must not reset the count.
		if got := postLogin(s, "wrong", from(string(rune('a'+i))+", 203.0.113.5")).Code; got != 401 {
			t.Fatalf("attempt %d: %d", i, got)
		}
	}
	w := postLogin(s, "correct-horse", from("203.0.113.5"))
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("after %d failures: %d", maxFailedLogins, w.Code)
	}
	if got := postLogin(s, "correct-horse", from("203.0.113.6")).Code; got != 200 {
		t.Fatalf("another client: %d", got)
	}
	s.failedLogins.started = time.Now().Add(-failedLoginInterval)
	if got := postLogin(s, "correct-horse", from("203.0.113.5")).Code; got != 200 {
		t.Fatalf("after the interval: %d", got)
	}
}

func TestClawWebSocketRefusesOtherSites(t *testing.T) {
	s := passwordLoginServer(t, "pw")
	ts := httptest.NewServer(http.HandlerFunc(s.handleClawWS))
	defer ts.Close()
	conn, _, err := websocket.Dial(t.Context(), ts.URL, nil)
	if err != nil {
		t.Fatalf("bridge without an Origin: %v", err)
	}
	_ = conn.CloseNow()
	_, resp, err := websocket.Dial(t.Context(), ts.URL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://example.com"}}})
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("another site: err=%v resp=%v", err, resp)
	}
}

func TestCheckHubURLWarnsOnPublicHTTP(t *testing.T) {
	for hubURL, want := range map[string]int{
		"": 0, "https://hub.example.com": 0, "http://localhost:8080": 0, "http://10.0.0.5:8080": 0,
		"http://host.docker.internal:8080": 0, "http://hub:8080": 0,
		"http://hub.example.com": 1, "HTTP://203.0.113.5:8080": 1,
	} {
		if got := checkHubURL(&types.HubConfig{URL: hubURL}); len(got) != want {
			t.Errorf("%q: %+v", hubURL, got)
		}
	}
	if got := checkHubURL(&types.HubConfig{URL: "http://localhost", PublicURL: "http://hub.example.com"}); len(got) != 1 {
		t.Errorf("public_url not checked: %+v", got)
	}
}
