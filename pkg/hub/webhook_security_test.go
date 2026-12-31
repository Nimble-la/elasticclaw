package hub

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/elasticclaw/elasticclaw/pkg/types"
)

const testWebhookSecret = "test-webhook-secret"

func captureSecurityLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })
	return &output
}

func saveWebhookTestWorkspace(t *testing.T, name, integration, secret string) {
	t.Helper()
	trigger := &types.WorkflowTrigger{}
	switch integration {
	case "linear":
		trigger.Linear = &types.LinearWorkflowTrigger{Event: "status_changed", Team: "ELA", States: []string{"Todo"}}
	case "shortcut":
		trigger.Shortcut = &types.ShortcutWorkflowTrigger{Event: "status_changed", States: []string{"Todo"}}
	case "github-issues":
		trigger.GitHubIssues = &types.GitHubIssuesWorkflowTrigger{Event: "opened", Repositories: []string{"testorg/testrepo"}}
	case "jira":
		trigger.Jira = &types.JiraWorkflowTrigger{Event: "status_changed", Projects: []string{"ELA"}, States: []string{"Todo"}}
	}
	SaveWorkspaceForTest(t,
		&types.WorkspaceConfig{SchemaVersion: "v1", Name: name},
		[]*types.WorkflowConfig{{
			SchemaVersion: "v1",
			Name:          "wf",
			Trigger:       trigger,
			Stages:        []types.WorkflowStage{{ID: "working", Label: "Working", Entry: true}},
		}},
	)
	if err := saveWorkspaceIssueTracker(name, integration, "default", workspaceIssueTracker{Token: "tok", WebhookSecret: secret}); err != nil {
		t.Fatal(err)
	}
}

// postTestWebhook sends an empty event, signed with secret unless it is "".
func postTestWebhook(s *Server, path, integration, secret string) int {
	body := `{}`
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if secret != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(body))
		sig := hex.EncodeToString(mac.Sum(nil))
		switch integration {
		case "linear":
			r.Header.Set("Linear-Signature", sig)
		case "shortcut":
			r.Header.Set("Payload-Signature", sig)
		case "github-issues":
			r.Header.Set("X-Hub-Signature-256", "sha256="+sig)
		case "jira":
			r.Header.Set("X-ElasticClaw-Webhook-Secret", secret)
		}
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w.Code
}

func newWebhookSecurityServer(t *testing.T, strict bool) *Server {
	t.Helper()
	t.Setenv("ELASTICCLAW_HUB_CONFIG", filepath.Join(t.TempDir(), "hub.yaml"))
	s, _ := NewTestServerWithConfig(t, &types.HubConfig{
		Security: types.SecurityConfig{RequireWebhookSecrets: strict},
		Integrations: &types.IntegrationsConfig{
			Shortcut: []*types.ShortcutIntegrationConfig{{Workspace: "default", Token: "tok"}},
		},
	}, "", "", "")
	return s
}

func TestWebhookSecretPolicy(t *testing.T) {
	for _, integration := range []string{"linear", "shortcut", "github-issues", "jira"} {
		for _, strict := range []bool{false, true} {
			name := integration + "/default"
			unsigned := http.StatusOK
			if strict {
				name, unsigned = integration+"/strict", http.StatusUnauthorized
			}
			t.Run(name, func(t *testing.T) {
				s := newWebhookSecurityServer(t, strict)
				saveWebhookTestWorkspace(t, "open", integration, "")
				saveWebhookTestWorkspace(t, "secured", integration, testWebhookSecret)
				output := captureSecurityLog(t)

				open := "/api/workspaces/open/webhooks/" + integration
				for range 2 {
					if got := postTestWebhook(s, open, integration, ""); got != unsigned {
						t.Fatalf("no secret configured: got %d, want %d", got, unsigned)
					}
				}
				warning := "[security] WARNING " + integration + ` webhook for workspace "open"`
				if got := strings.Count(output.String(), warning); got != 1 {
					t.Fatalf("got %d warnings, want 1:\n%s", got, output)
				}

				secured := "/api/workspaces/secured/webhooks/" + integration
				for secret, want := range map[string]int{
					"":                http.StatusUnauthorized,
					"wrong":           http.StatusUnauthorized,
					testWebhookSecret: http.StatusOK,
				} {
					if got := postTestWebhook(s, secured, integration, secret); got != want {
						t.Fatalf("secured workspace, signed with %q: got %d, want %d", secret, got, want)
					}
				}
				if strings.Contains(output.String(), testWebhookSecret) {
					t.Fatalf("log leaked a secret:\n%s", output)
				}
			})
		}
	}
}

func TestHubLevelWebhookSecretPolicy(t *testing.T) {
	for _, integration := range []string{"linear", "shortcut", "jira"} {
		for _, strict := range []bool{false, true} {
			s := newWebhookSecurityServer(t, strict)
			path := "/api/integrations/" + integration + "/webhook"
			want := http.StatusOK
			if strict {
				want = http.StatusUnauthorized
			}
			if got := postTestWebhook(s, path, integration, ""); got != want {
				t.Errorf("%s strict=%v, no secret: got %d, want %d", integration, strict, got, want)
			}

			s.mu.Lock()
			s.hubCfg.Factories = []*types.FactoryConfig{{Name: "f", Integration: integration, WebhookSecret: testWebhookSecret}}
			s.mu.Unlock()
			if got := postTestWebhook(s, path, integration, "wrong"); got != http.StatusUnauthorized {
				t.Errorf("%s strict=%v, wrong secret: got %d", integration, strict, got)
			}
			if got := postTestWebhook(s, path, integration, testWebhookSecret); got != http.StatusOK {
				t.Errorf("%s strict=%v, valid secret: got %d", integration, strict, got)
			}
		}
	}
}

func TestExternalWebhookSecretPolicy(t *testing.T) {
	for _, strict := range []bool{false, true} {
		s := &Server{hubCfg: &types.HubConfig{Security: types.SecurityConfig{RequireWebhookSecrets: strict}}}
		output := captureSecurityLog(t)
		factory := &types.FactoryConfig{Name: "release"}
		if got := s.validateExternalSignatureForFactory(factory, []byte("{}"), ""); got == strict {
			t.Errorf("strict=%v: unsigned accepted=%v", strict, got)
		}
		if !strings.Contains(output.String(), `[security] WARNING external webhook for factory "release"`) {
			t.Errorf("strict=%v: missing warning: %s", strict, output)
		}
		factory.WebhookSecret = testWebhookSecret
		for _, sig := range []string{"", "sha256=bad"} {
			if s.validateExternalSignatureForFactory(factory, []byte("{}"), sig) {
				t.Errorf("strict=%v: accepted signature %q", strict, sig)
			}
		}
		mac := hmac.New(sha256.New, []byte(testWebhookSecret))
		mac.Write([]byte("{}"))
		if !s.validateExternalSignatureForFactory(factory, []byte("{}"), "sha256="+hex.EncodeToString(mac.Sum(nil))) {
			t.Errorf("strict=%v: rejected valid signature", strict)
		}
	}
}

func TestWebhookWarningsDoNotGrowWithUnknownWorkspaces(t *testing.T) {
	s := newWebhookSecurityServer(t, false)
	output := captureSecurityLog(t)
	for _, name := range []string{"ghost-a", "ghost-b", "ghost-c"} {
		postTestWebhook(s, "/api/workspaces/"+name+"/webhooks/linear", "linear", "")
	}
	if got := strings.Count(output.String(), "[security] WARNING"); got != 1 {
		t.Fatalf("got %d warnings, want 1:\n%s", got, output)
	}
}

func TestWebhookWorkspaceNameVariantsKeepSecret(t *testing.T) {
	for _, integration := range []string{"linear", "shortcut", "github-issues", "jira"} {
		s := newWebhookSecurityServer(t, false)
		saveWebhookTestWorkspace(t, "secured", integration, testWebhookSecret)
		for _, name := range []string{"SECURED", "secured%20", "%20Secured"} {
			path := "/api/workspaces/" + name + "/webhooks/" + integration
			if got := postTestWebhook(s, path, integration, ""); got != http.StatusUnauthorized {
				t.Errorf("%s %s: unsigned got %d, want 401", integration, name, got)
			}
			if got := postTestWebhook(s, path, integration, testWebhookSecret); got != http.StatusOK {
				t.Errorf("%s %s: signed got %d, want 200", integration, name, got)
			}
		}
	}
}

func TestDoctorReportsUnsignedWebhooks(t *testing.T) {
	for _, strict := range []bool{false, true} {
		s := newWebhookSecurityServer(t, strict)
		saveWebhookTestWorkspace(t, "open", "linear", "")
		saveWebhookTestWorkspace(t, "secured", "shortcut", testWebhookSecret)
		saveWebhookTestWorkspace(t, "jira-secured", "jira", testWebhookSecret)
		s.hubCfg.Factories = []*types.FactoryConfig{{Name: "release", Integration: "external"}}

		got := map[string]string{}
		for _, check := range s.checkUnsignedWebhooks(s.hubCfg) {
			if check.OK || check.Severity != "warning" {
				t.Errorf("unexpected check: %+v", check)
			}
			got[check.Title] = check.Description
		}
		want := []string{
			`Unsigned linear webhooks: workspace "open"`,
			"Unsigned linear webhooks: hub-level route",
			"Unsigned shortcut webhooks: hub-level route",
			`Unsigned external webhooks: factory "release"`,
		}
		if len(got) != len(want) {
			t.Errorf("strict=%v: got %v, want %v", strict, got, want)
		}
		for _, title := range want {
			if desc := got[title]; desc == "" || strings.Contains(desc, "rejected") != strict {
				t.Errorf("strict=%v: %q description = %q", strict, title, desc)
			}
		}
	}
}

func TestGitHubOAuthAllowlistPolicy(t *testing.T) {
	for _, strict := range []bool{false, true} {
		s := &Server{hubCfg: &types.HubConfig{Security: types.SecurityConfig{RequireOAuthAllowlist: strict}}}
		output := captureSecurityLog(t)
		for range 2 {
			allowed, err := s.githubCheckAllowlist(context.Background(), &types.GitHubOAuthConfig{}, "", "anyone")
			if err != nil || allowed == strict {
				t.Errorf("strict=%v: allowed=%v err=%v", strict, allowed, err)
			}
		}
		if got := strings.Count(output.String(), "[security] WARNING GitHub OAuth"); got != 1 {
			t.Errorf("strict=%v: got %d warnings, want 1: %s", strict, got, output)
		}

		cfg := &types.GitHubOAuthConfig{AllowedUsers: []string{"member"}}
		for login, want := range map[string]bool{"member": true, "stranger": false} {
			if allowed, err := s.githubCheckAllowlist(context.Background(), cfg, "", login); err != nil || allowed != want {
				t.Errorf("strict=%v %s: allowed=%v err=%v", strict, login, allowed, err)
			}
		}
	}
}

func TestDoctorReportsOpenGitHubOAuth(t *testing.T) {
	for _, strict := range []bool{false, true} {
		cfg := &types.HubConfig{
			Auth:     &types.AuthConfig{GitHubOAuth: &types.GitHubOAuthConfig{ClientID: "id", ClientSecret: "test"}},
			Security: types.SecurityConfig{RequireOAuthAllowlist: strict},
		}
		checks := (&Server{hubCfg: cfg}).checkAuth(cfg)
		if len(checks) != 1 || checks[0].OK || strings.Contains(checks[0].Description, "rejected") != strict {
			t.Errorf("strict=%v: %+v", strict, checks)
		}
	}
}
