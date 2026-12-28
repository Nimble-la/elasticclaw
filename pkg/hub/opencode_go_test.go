package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/elasticclaw/elasticclaw/pkg/hub/aichat/llm"
	"github.com/elasticclaw/elasticclaw/pkg/types"
)

func TestOpencodeGoProviderConfig(t *testing.T) {
	cfg := openAICompatibleConfig(opencodeGoProvider)
	if cfg.BaseURL != opencodeGoBaseURL || !cfg.SessionHeader {
		t.Fatalf("config = %#v", cfg)
	}
	if openAICompatibleConfig("openai").SessionHeader {
		t.Fatal("openai must not send the OpenCode session header")
	}
	if !isOpenAICompatibleConfigProvider(opencodeGoProvider) || !isFailureSummaryProvider(opencodeGoProvider) {
		t.Fatal("opencode-go must be usable for AI config and failure summaries")
	}
	key := &types.LLMKeyConfig{Name: "oc", Provider: opencodeGoProvider, APIKey: "k"}
	if got := aiConfigModelForKey(key, "anthropic/claude-sonnet-5-5"); got != defaultOpencodeGoModel {
		t.Fatalf("ai config model = %q", got)
	}
	if got := modelForFailureSummary(key, ""); got != defaultOpencodeGoModel {
		t.Fatalf("failure summary model = %q", got)
	}
}

// OpenCode Go rejects chat requests without x-opencode-session, so every
// hub-side client must send it for this provider and only for it.
func TestOpenAICompatibleClientsSendOpencodeSessionHeader(t *testing.T) {
	for _, tc := range []struct {
		name       string
		sessionHdr bool
	}{{"opencode-go", true}, {"openai", false}} {
		t.Run(tc.name, func(t *testing.T) {
			var sessions []string
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
					t.Errorf("Authorization = %q", got)
				}
				sessions = append(sessions, r.Header.Get(opencodeSessionHeader))
				var body struct {
					Stream bool `json:"stream"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body.Stream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n"))
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": "ok"}}}})
			}))
			defer api.Close()

			provider := openAICompatibleProvider{Name: tc.name, BaseURL: api.URL, SessionHeader: tc.sessionHdr}
			msgs := []aiChatMessage{{Role: "user", Content: "hi"}}
			if _, err := callOpenAICompatible(t.Context(), provider, "test-key", "m", "sys", msgs); err != nil {
				t.Fatalf("callOpenAICompatible: %v", err)
			}
			if _, err := callOpenAI(provider, "test-key", "sys", msgs, "m"); err != nil {
				t.Fatalf("callOpenAI: %v", err)
			}
			if err := streamOpenAI(t.Context(), provider, "test-key", "sys", msgs, func(string) {}, "m"); err != nil {
				t.Fatalf("streamOpenAI: %v", err)
			}
			if len(sessions) != 3 {
				t.Fatalf("requests = %d, want 3", len(sessions))
			}
			for i, got := range sessions {
				if tc.sessionHdr && !strings.HasPrefix(got, "elasticclaw-") {
					t.Fatalf("request %d: %s = %q, want elasticclaw-<uuid>", i, opencodeSessionHeader, got)
				}
				if !tc.sessionHdr && got != "" {
					t.Fatalf("request %d: unexpected %s = %q", i, opencodeSessionHeader, got)
				}
			}
		})
	}
}

func TestFetchOpencodeGoModelOptionsKeepsChatModels(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer oc-test" {
			t.Errorf("Authorization = %q", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{
			{"id": "deepseek-v4.1-flash", "name": "DeepSeek V4.1 Flash", "type": "chat"},
			{"id": "kimi-k3", "name": "Kimi K3", "type": "chat"},
			{"id": "jev-1.14", "name": "Jev 1.14", "type": "decision"},
			{"id": "qwen3-embedding-8b", "name": "Qwen3 Embedding 8B", "type": "embedding"},
			{"id": "glm-5.3", "type": "chat"},
		}})
	}))
	defer api.Close()

	s, _ := NewTestServerWithConfig(t, &types.HubConfig{}, "", "", "")
	s.opencodeGoBaseURL = api.URL

	options, err := s.fetchOpencodeGoModelOptions(t.Context(), "oc-test")
	if err != nil {
		t.Fatalf("fetch options: %v", err)
	}
	want := []LLMModelOption{
		{ID: "opencode-go/deepseek-v4.1-flash", Name: "DeepSeek V4.1 Flash"},
		{ID: "opencode-go/kimi-k3", Name: "Kimi K3"},
		{ID: "opencode-go/glm-5.3", Name: "glm-5.3"},
	}
	if !reflect.DeepEqual(options, want) {
		t.Fatalf("options = %#v, want %#v", options, want)
	}
}

// The opencode-go plugin catalog lags OpenCode Go, so bootstrap registers the
// pinned model as a custom provider entry; without it OpenClaw answers
// "Unknown model" for ids such as deepseek-v4.1-flash.
func TestBuildOpenClawProviderConfigRegistersOpencodeGoModel(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not in PATH")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not in PATH")
	}
	keys := []*types.LLMKeyConfig{{Name: "oc", Provider: opencodeGoProvider, Default: true}}
	home := t.TempDir()
	configDir := filepath.Join(home, ".openclaw")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "openclaw.json")
	if err := os.WriteFile(configPath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", "-c", buildOpenClawProviderConfig(keys, ""))
	cmd.Env = append(os.Environ(), "HOME="+home, "OPENCLAW_DEFAULT_MODEL="+defaultOpencodeGoModel, "OPENCODE_API_KEY=oc-test")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("run config snippet: %v\n%s", err, out)
	}

	var patched struct {
		Models struct {
			Mode      string `json:"mode"`
			Providers map[string]struct {
				BaseURL string `json:"baseUrl"`
				API     string `json:"api"`
				APIKey  string `json:"apiKey"`
				Models  []struct {
					ID string `json:"id"`
				} `json:"models"`
			} `json:"providers"`
		} `json:"models"`
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &patched); err != nil {
		t.Fatalf("parse patched config: %v\n%s", err, data)
	}
	p, ok := patched.Models.Providers[opencodeGoProvider]
	if patched.Models.Mode != "merge" || !ok {
		t.Fatalf("models = %s", data)
	}
	if p.BaseURL != opencodeGoBaseURL || p.API != "openai-completions" || p.APIKey != "${OPENCODE_API_KEY}" {
		t.Fatalf("opencode-go provider = %#v", p)
	}
	if len(p.Models) != 1 || p.Models[0].ID != "deepseek-v4.1-flash" {
		t.Fatalf("opencode-go models = %#v", p.Models)
	}
}

func TestAIChatSendsOpencodeSessionHeader(t *testing.T) {
	for provider, want := range map[string]bool{"opencode-go": true, "openai": false} {
		var session string
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			session = r.Header.Get(opencodeSessionHeader)
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
		}))
		defer api.Close()

		s := &Server{hubCfg: &types.HubConfig{LLMKeys: types.LLMKeysList{{Name: "k", Provider: provider, APIKey: "test-key"}}}}
		p, err := s.aiChatProvider("")
		if err != nil {
			t.Fatal(err)
		}
		client := p.(*llm.OpenAI)
		client.Endpoint = api.URL
		if _, err := client.Stream(t.Context(), llm.Request{Messages: []llm.Message{{Role: "user", Content: "hi"}}}, func(string) error { return nil }); err != nil {
			t.Fatalf("%s: %v", provider, err)
		}
		if got := strings.HasPrefix(session, "elasticclaw-"); got != want {
			t.Fatalf("%s: %s = %q", provider, opencodeSessionHeader, session)
		}
	}
}
