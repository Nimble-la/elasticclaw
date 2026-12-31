package types

import (
	"testing"

	"gopkg.in/yaml.v3"
)

func TestSecurityConfigYAMLKeys(t *testing.T) {
	var cfg HubConfig
	if err := yaml.Unmarshal([]byte("url: http://hub\n"), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Security != (SecurityConfig{}) {
		t.Fatalf("security flags must default to off: %+v", cfg.Security)
	}
	data := "security:\n  require_webhook_secrets: true\n  require_oauth_allowlist: true\n"
	if err := yaml.Unmarshal([]byte(data), &cfg); err != nil {
		t.Fatal(err)
	}
	if !cfg.Security.RequireWebhookSecrets || !cfg.Security.RequireOAuthAllowlist {
		t.Fatalf("flags not parsed: %+v", cfg.Security)
	}
}
