package hub

import (
	"encoding/json"
	"math"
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
// Catalogued models must get no entry: it would override the plugin's API and
// limits.
func TestBuildOpenClawProviderConfigRegistersOnlyUncataloguedOpencodeGoModels(t *testing.T) {
	const catalog = `{"modelCatalog":{"providers":{"opencode-go":{"models":[{"id":"deepseek-v4-pro"}]}}}}`
	for _, tc := range []struct {
		name, model, manifest string
		registered            bool
	}{
		{"uncatalogued", "deepseek-v4.1-flash", catalog, true},
		{"catalogued", "deepseek-v4-pro", catalog, false},
		{"unreadable catalog", "deepseek-v4-pro", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testOpencodeGoRegistration(t, tc.model, tc.manifest, tc.registered)
		})
	}
}

func testOpencodeGoRegistration(t *testing.T, model, manifest string, registered bool) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not in PATH")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not in PATH")
	}
	home := t.TempDir()
	configDir := filepath.Join(home, ".openclaw")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "openclaw.json")
	if err := os.WriteFile(configPath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Same layout as a sandbox: the command is a symlink into the package.
	pkg, bin := filepath.Join(home, "node_modules", "openclaw"), filepath.Join(home, "bin")
	plugin := filepath.Join(pkg, "dist", "extensions", "opencode-go")
	for _, dir := range []string{plugin, bin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(pkg, "openclaw.mjs"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(pkg, "openclaw.mjs"), filepath.Join(bin, "openclaw")); err != nil {
		t.Fatal(err)
	}
	if manifest != "" {
		if err := os.WriteFile(filepath.Join(plugin, "openclaw.plugin.json"), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	keys := []*types.LLMKeyConfig{{Name: "oc", Provider: opencodeGoProvider, Default: true}}
	cmd := exec.Command("bash", "-c", buildOpenClawProviderConfig(keys, ""))
	cmd.Env = append(os.Environ(), "HOME="+home, "PATH="+bin+":"+os.Getenv("PATH"), "OPENCLAW_DEFAULT_MODEL=opencode-go/"+model, "OPENCODE_API_KEY=oc-test")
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
	if !registered {
		if ok {
			t.Fatalf("catalogued model was overridden: %s", data)
		}
		return
	}
	if patched.Models.Mode != "merge" || !ok {
		t.Fatalf("models = %s", data)
	}
	if p.BaseURL != opencodeGoBaseURL || p.API != "openai-completions" || p.APIKey != "${OPENCODE_API_KEY}" {
		t.Fatalf("opencode-go provider = %#v", p)
	}
	if len(p.Models) != 1 || p.Models[0].ID != model {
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

// OpenCode Go reports every request as $0 because the subscription covers it, so
// the hub must price it, without mixing up models that share a prefix.
func TestTaskRunUsagePricesOpencodeGoModels(t *testing.T) {
	for model, want := range map[string]float64{
		defaultOpencodeGoModel:                 0.0192,
		"opencode-go/deepseek-v4.1-flash-fast": 0.0384,
		"opencode-go/deepseek-v4-pro":          0.0847,
		"opencode-go/gpt-5.6-luna":             0.034,
		"opencode-go/glm-5.3":                  0.266,
		"opencode-go/glm-5.3-flash":            0.0295,
	} {
		t.Run(model, func(t *testing.T) {
			s, db, claw := newUsageTestServer(t)
			defer db.Close()
			snap := usageSnapshot("a", 100_000, 5_000, 1, model)
			snap.EstimatedCostUSD = ptr(0.0)
			snap.CacheReadTokens, snap.CacheWriteTokens = ptr(400_000), ptr(0)
			recordUsage(t, s, claw, snap)

			var cost float64
			var source string
			var approximate bool
			if err := db.QueryRow(`SELECT committed_cost_usd,cost_source,cost_approximate FROM task_run_usage WHERE session_key='a'`).Scan(&cost, &source, &approximate); err != nil {
				t.Fatal(err)
			}
			if math.Abs(cost-want) > 1e-9 || source != "hub_pricing" || approximate {
				t.Fatalf("cost=%v source=%q approximate=%v, want %v hub_pricing exact", cost, source, approximate, want)
			}
		})
	}
}
