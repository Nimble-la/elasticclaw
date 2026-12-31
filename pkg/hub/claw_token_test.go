package hub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/elasticclaw/elasticclaw/pkg/types"
	"nhooyr.io/websocket"
	"nhooyr.io/websocket/wsjson"
)

func clawTokenTestServer(t *testing.T, mode string) *Server {
	t.Helper()
	s, db := NewTestServerWithConfig(t, &types.HubConfig{
		Token: "hub-token", ClawToken: "shared-token",
		Security: types.SecurityConfig{ClawTokenMode: mode},
	}, "", "", "")
	for _, id := range []string{"claw-aaaa-1", "claw-bbbb-2"} {
		if _, err := db.Exec(`INSERT INTO claws(id,tenant_id,name,status,created_at) VALUES(?,?,?,'starting',datetime('now'))`, id, "test-tenant-id", id); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestClawTokenModes(t *testing.T) {
	for _, tc := range []struct {
		mode                     string
		issuesOwn, acceptsShared bool
	}{
		{"", false, true},
		{types.ClawTokenModeShared, false, true},
		{types.ClawTokenModePerClaw, true, true},
		{types.ClawTokenModeRequired, true, false},
	} {
		t.Run("mode="+tc.mode, func(t *testing.T) {
			s := clawTokenTestServer(t, tc.mode)
			if own := s.clawTokenFor("claw-aaaa-1") != "shared-token"; own != tc.issuesOwn {
				t.Errorf("issues own token = %v, want %v", own, tc.issuesOwn)
			}
			if got := s.validClawToken("shared-token", "claw-aaaa-1"); got != tc.acceptsShared {
				t.Errorf("accepts shared token = %v, want %v", got, tc.acceptsShared)
			}
			// Own tokens work in every mode, so a mode rollback is safe.
			own := s.signClawToken("claw-aaaa-1")
			if !s.validClawToken(own, "claw-aaaa-1") {
				t.Error("own token rejected for its claw")
			}
			if s.validClawToken(own, "claw-bbbb-2") {
				t.Error("own token accepted for another claw")
			}
		})
	}
}

func TestResolveClawTokenRejectsForgedTokens(t *testing.T) {
	s := clawTokenTestServer(t, types.ClawTokenModePerClaw)
	own := s.signClawToken("claw-aaaa-1")
	mac := own[strings.LastIndex(own, "."):]
	for name, token := range map[string]string{
		"empty":            "",
		"prefix only":      clawTokenPrefix,
		"no signature":     clawTokenPrefix + "claw-aaaa-1",
		"empty signature":  clawTokenPrefix + "claw-aaaa-1.",
		"swapped claw":     clawTokenPrefix + "claw-bbbb-2" + mac,
		"unknown claw":     s.signClawToken("claw-missing"),
		"trailing garbage": own + "x",
		"model auth token": s.modelAuthTokenForClaw("claw-aaaa-1"),
	} {
		if id, err := s.resolveClawToken(token); err == nil {
			t.Errorf("%s: resolved to %+v", name, id)
		}
	}
	s.clawTokenKey = nil
	if _, err := s.resolveClawToken(own); err == nil {
		t.Error("token accepted without a signing key")
	}
	if got := s.clawTokenFor("claw-aaaa-1"); got != "" {
		t.Errorf("token issued without a signing key: %q", got)
	}
}

func TestClawTokenKeySurvivesRestart(t *testing.T) {
	s := clawTokenTestServer(t, types.ClawTokenModePerClaw)
	before := s.signClawToken("claw-aaaa-1")
	s.clawTokenKey = nil
	s.hubCfg.Token, s.hubCfg.ClawToken = "rotated", "rotated-claw"
	if err := s.loadClawTokenKey(); err != nil {
		t.Fatal(err)
	}
	if after := s.signClawToken("claw-aaaa-1"); after != before {
		t.Error("token changed after reload")
	}
}

func TestProvisioningReplacesSharedClawToken(t *testing.T) {
	s := clawTokenTestServer(t, types.ClawTokenModePerClaw)
	env := map[string]string{"ELASTICCLAW_CLAW_TOKEN": "shared-token", "KEEP": "1"}
	got := s.withClawToken(env, "claw-aaaa-1")
	if got["ELASTICCLAW_CLAW_TOKEN"] != s.signClawToken("claw-aaaa-1") || got["KEEP"] != "1" {
		t.Errorf("env = %v", got)
	}
	if env["ELASTICCLAW_CLAW_TOKEN"] != "shared-token" {
		t.Error("input env was modified")
	}
}

func TestClawWSBindsTokenToClaw(t *testing.T) {
	for _, tc := range []struct {
		name, mode, claimed string
		token               func(*Server) string
		wantID              string
	}{
		{"own token", types.ClawTokenModeRequired, "claw-aaaa-1", func(s *Server) string { return s.signClawToken("claw-aaaa-1") }, "claw-aaaa-1"},
		{"own token without claimed ID", types.ClawTokenModeRequired, "", func(s *Server) string { return s.signClawToken("claw-aaaa-1") }, "claw-aaaa-1"},
		{"another claw's ID", types.ClawTokenModePerClaw, "claw-bbbb-2", func(s *Server) string { return s.signClawToken("claw-aaaa-1") }, ""},
		{"shared token while rolling out", types.ClawTokenModePerClaw, "claw-aaaa-1", func(*Server) string { return "shared-token" }, "claw-aaaa-1"},
		{"shared token when required", types.ClawTokenModeRequired, "claw-aaaa-1", func(*Server) string { return "shared-token" }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := clawTokenTestServer(t, tc.mode)
			ts := httptest.NewServer(s.Handler())
			defer ts.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/claw/ws", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.CloseNow()
			ready := false
			if err := wsjson.Write(ctx, conn, types.WSMessage{Type: "register", Payload: types.RegisterPayload{
				ClawID: tc.claimed, Name: "c", Token: tc.token(s), GatewayReady: &ready,
			}}); err != nil {
				t.Fatal(err)
			}
			var ack struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			}
			err = wsjson.Read(ctx, conn, &ack)
			if tc.wantID == "" {
				if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
					t.Fatalf("ack = %+v, err = %v, want policy violation", ack, err)
				}
				return
			}
			if err != nil || ack.Type != "registered" || ack.Payload["claw_id"] != tc.wantID {
				t.Fatalf("ack = %+v, err = %v", ack, err)
			}
		})
	}
}

func TestClawEndpointsRejectAnotherClawsToken(t *testing.T) {
	s := clawTokenTestServer(t, types.ClawTokenModeRequired)
	if err := s.insertCheckpoint("cp-a", "test-tenant-id", "claw-aaaa-1", "manual", "test", "", ""); err != nil {
		t.Fatal(err)
	}
	owner, other := s.signClawToken("claw-aaaa-1"), s.signClawToken("claw-bbbb-2")
	for _, ep := range []struct{ method, path string }{
		{http.MethodPost, "/api/checkpoints/cp-a/plan"},
		{http.MethodGet, "/api/github/token/claw-aaaa-1"},
		{http.MethodPost, "/api/claws/claw-aaaa-1/branches"},
		{http.MethodPost, "/api/claws/claw-aaaa-1/prs"},
		{http.MethodGet, "/api/volumes/leases/lease-a/archive"},
	} {
		status := func(token string) int {
			req := httptest.NewRequest(ep.method, ep.path, strings.NewReader("{}"))
			req.Header.Set("X-Claw-Token", token)
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("X-Claw-ID", "claw-aaaa-1")
			req.Header.Set("X-Volume-Token", "lease-token")
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, req)
			return w.Code
		}
		denied := func(code int) bool { return code == http.StatusUnauthorized || code == http.StatusForbidden }
		if got := status(owner); denied(got) {
			t.Errorf("%s: owner got %d", ep.path, got)
		}
		for name, token := range map[string]string{"other claw": other, "shared": "shared-token"} {
			if got := status(token); !denied(got) {
				t.Errorf("%s: %s token got %d", ep.path, name, got)
			}
		}
	}
}
