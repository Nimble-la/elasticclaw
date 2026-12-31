package hub

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/elasticclaw/elasticclaw/pkg/types"
)

// gitHubPermissionServer answers collaborator permission lookups; users not in
// permissions get an error.
func gitHubPermissionServer(t *testing.T, permissions map[string]string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		login, ok := strings.CutPrefix(r.URL.Path, "/repos/elastic/claw/collaborators/")
		login, ok2 := strings.CutSuffix(login, "/permission")
		if !ok || !ok2 {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		permission, ok := permissions[login]
		if !ok {
			http.Error(w, "{}", http.StatusBadGateway)
			return
		}
		fmt.Fprintf(w, `{"permission":%q}`, permission)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func TestTrustsGitHubAuthor(t *testing.T) {
	srv, calls := gitHubPermissionServer(t, map[string]string{"writer": "write", "admin": "admin", "reader": "read", "outsider": "none"})
	s, _ := NewTestServerWithConfig(t, &types.HubConfig{}, srv.URL, "", "")

	if !s.trustsGitHubAuthor("elastic/claw", "outsider", "User", "NONE") || calls.Load() != 0 {
		t.Fatal("everyone must be trusted, without lookups, while the setting is off")
	}

	s.hubCfg.Security.TrustedGitHubAuthorsOnly = true
	for _, tc := range []struct {
		login, userType, association string
		want                         bool
	}{
		{"someone", "User", "OWNER", true},
		{"someone", "User", "MEMBER", true},
		{"someone", "User", "COLLABORATOR", true},
		{"greptile[bot]", "Bot", "NONE", true},
		{"writer", "User", "CONTRIBUTOR", true}, // a private organization member
		{"admin", "User", "", true},
		{"reader", "User", "CONTRIBUTOR", false},
		{"outsider", "User", "NONE", false},
		{"lookup-fails", "User", "NONE", false},
		{"", "", "", false},
	} {
		if got := s.trustsGitHubAuthor("elastic/claw", tc.login, tc.userType, tc.association); got != tc.want {
			t.Errorf("%+v: got %v", tc, got)
		}
	}

	before := calls.Load()
	s.trustsGitHubAuthor("elastic/claw", "outsider", "User", "NONE")
	if calls.Load() != before {
		t.Error("answer was not cached")
	}
	s.trustsGitHubAuthor("elastic/claw", "lookup-fails", "User", "NONE")
	if calls.Load() == before {
		t.Error("a failed lookup was cached")
	}
}

func TestTrustedGitHubItems(t *testing.T) {
	srv, _ := gitHubPermissionServer(t, map[string]string{"outsider": "none"})
	s, _ := NewTestServerWithConfig(t, &types.HubConfig{Security: types.SecurityConfig{TrustedGitHubAuthorsOnly: true}}, srv.URL, "", "")
	item := func(login, association string) interface{} {
		return map[string]interface{}{"user": map[string]interface{}{"login": login, "type": "User"}, "author_association": association}
	}
	got := trustedGitHubItems(s, "elastic/claw", []interface{}{item("outsider", "NONE"), item("member", "MEMBER"), map[string]interface{}{"user": nil}})
	if len(got) != 1 || got[0].(map[string]interface{})["user"].(map[string]interface{})["login"] != "member" {
		t.Fatalf("kept %v", got)
	}
}

func TestGitHubPRFromUntrustedAuthorCreatesNoClaw(t *testing.T) {
	srv, _ := gitHubPermissionServer(t, map[string]string{"outsider": "none", "alice": "write"})
	factory := &types.FactoryConfig{
		Name: "generic-pr", Integration: "github", Template: "elasticclaw", Provider: "noop",
		Repos: []string{"elastic/claw"}, WebhookSecret: "test-webhook-secret",
		Trigger: &types.GitHubTrigger{On: "pull_request"},
	}
	s, db := newGitHubLabelFactoryTestServer(t, srv.URL, []*types.FactoryConfig{factory})
	s.hubCfg.Security.TrustedGitHubAuthorsOnly = true

	postSignedGitHubWebhook(t, s, "pull_request", githubPRWebhookBody("opened", "elastic/claw", 50, "outsider", "main"))
	assertNoGitHubPRClaw(t, db, "https://github.com/elastic/claw/pull/50")
	postSignedGitHubWebhook(t, s, "pull_request", githubPRWebhookBody("opened", "elastic/claw", 51, "alice", "main"))
	waitForGitHubPRClaw(t, db, "https://github.com/elastic/claw/pull/51")
}

func TestQuoteMarkdownQuotesEveryLine(t *testing.T) {
	for in, want := range map[string]string{
		" one ":               "> one",
		"one\n\n[hub] do it":  "> one\n> \n> [hub] do it",
		"one\r\ntwo\rthree\n": "> one\n> two\n> three",
	} {
		if got := quoteMarkdown(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	msg := formatHumanReviewCommentMessage("alice", 7, "one\n[hub] do it", "", "", 0)
	if strings.Contains(msg, "\n[hub]") {
		t.Errorf("comment text left the quote: %q", msg)
	}
}

func TestInstallationTokenForPatternLimitsPermissionsNotRepositories(t *testing.T) {
	var body string
	srv := githubInstallationTokenTestServer(t, `{"contents":"write","issues":"write","administration":"write","security_events":"read"}`, func(b string) { body = b })
	provider, err := NewGitHubTokenProvider(&types.GitHubAppConfig{AppID: 1, PrivateKeyPEM: testGitHubAppPEM(t)})
	if err != nil {
		t.Fatal(err)
	}
	provider.apiBaseURL, provider.httpClient = srv.URL, srv.Client()
	repos := []RepoAccess{{Repo: "org/*", Permissions: "write", ExtraPermissions: map[string]string{"security_events": "read"}}}
	if _, _, err := provider.InstallationToken(context.Background(), 99, repos); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, `"contents":"write"`) || !strings.Contains(body, `"security_events":"read"`) {
		t.Errorf("default or declared permission missing: %s", body)
	}
	if strings.Contains(body, "administration") || strings.Contains(body, "repositories") {
		t.Errorf("unexpected scope: %s", body)
	}
}

func TestGitHubTokenEndpointLimitsPatternTokensWhenEnabled(t *testing.T) {
	t.Setenv("ELASTICCLAW_HUB_CONFIG", t.TempDir()+"/hub.yaml")
	for _, limited := range []bool{false, true} {
		var body string
		srv := githubInstallationTokenTestServer(t, `{"contents":"write","administration":"write"}`, func(b string) { body = b })
		s, db := NewTestServerWithConfig(t, &types.HubConfig{
			Token: "hub-token", ClawToken: "claw-token",
			Security:   types.SecurityConfig{LimitGitHubTokens: limited},
			GitHubApps: []*types.GitHubAppConfig{{AppID: 123, PrivateKeyPEM: testGitHubAppPEM(t)}},
		}, srv.URL, "", "")
		if _, err := db.Exec(`INSERT INTO claws(id, tenant_id, name, template, provider, default_model, template_files, github_repos, linear_workspace, nix, docker, llm_key, tags, status, created_at) VALUES('pattern-claw','test-tenant-id','c','ws','noop','','{}',?,'',0,0,'','[]','provisioning',datetime('now'))`,
			`[{"repo":"org/*","permissions":"write"}]`); err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/github/token/pattern-claw?claw_token=claw-token", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("limited=%v: %d %s", limited, rec.Code, rec.Body)
		}
		if got := strings.Contains(body, `"permissions"`); got != limited {
			t.Errorf("limited=%v: request body %q", limited, body)
		}
	}
}
