package hub

import (
	"fmt"
	"log"
	"strings"

	"github.com/elasticclaw/elasticclaw/pkg/types"
)

const hubWebhookRoute = "hub-level route"

// canonicalWorkspaceName resolves a workspace name taken from a webhook URL to
// the stored name, using the same matching as filterWorkflowWorkspacesByName.
func canonicalWorkspaceName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	names, _ := listExternalWorkspaceNames()
	match := ""
	for _, candidate := range names {
		if candidate == name {
			return name, true
		}
		if match == "" && strings.EqualFold(candidate, name) {
			match = candidate
		}
	}
	if match != "" {
		return match, true
	}
	return name, false
}

// webhookSource names the webhook route for logs. Unknown workspaces share one
// label because the name comes from an unauthenticated URL.
func webhookSource(workspaceName string) string {
	if workspaceName == "" {
		return hubWebhookRoute
	}
	name, ok := canonicalWorkspaceName(workspaceName)
	if !ok {
		return "unknown workspace"
	}
	return fmt.Sprintf("workspace %q", name)
}

// allowUnsignedWebhook decides what happens to a webhook when no secret is
// configured for its source: accepted by default, rejected when
// security.require_webhook_secrets is on. Must be called without s.mu held.
func (s *Server) allowUnsignedWebhook(integration, source string) bool {
	s.mu.RLock()
	strict := s.hubCfg != nil && s.hubCfg.Security.RequireWebhookSecrets
	s.mu.RUnlock()
	if strict {
		s.warnSecurityOnce("%s webhook for %s rejected: no webhook secret is configured and security.require_webhook_secrets is on; configure a webhook secret", integration, source)
		return false
	}
	s.warnSecurityOnce("%s webhook for %s accepted without signature validation: no webhook secret is configured; configure one, then set security.require_webhook_secrets: true in hub.yaml", integration, source)
	return true
}

// allowOpenGitHubOAuth reports whether any GitHub user may sign in when no
// allowlist is configured. Must be called without s.mu held.
func (s *Server) allowOpenGitHubOAuth() bool {
	s.mu.RLock()
	strict := s.hubCfg != nil && s.hubCfg.Security.RequireOAuthAllowlist
	s.mu.RUnlock()
	if strict {
		s.warnSecurityOnce("GitHub OAuth sign-in rejected: no allowlist is configured and security.require_oauth_allowlist is on; set allowed_users, allowed_orgs or allowed_teams under auth.github_oauth")
		return false
	}
	s.warnSecurityOnce("GitHub OAuth admits any GitHub user: no allowlist is configured; set allowed_users, allowed_orgs or allowed_teams under auth.github_oauth, then set security.require_oauth_allowlist: true in hub.yaml")
	return true
}

// warnSecurityOnce logs each distinct warning once per process.
func (s *Server) warnSecurityOnce(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if _, seen := s.securityWarnings.LoadOrStore(msg, struct{}{}); !seen {
		log.Printf("[security] WARNING %s", msg)
	}
}

// hubWebhookSecretConfigured mirrors the secrets the hub-level routes check.
func (s *Server) hubWebhookSecretConfigured(cfg *types.HubConfig, integration string, workspaces []*types.WorkspaceConfig) bool {
	if integration == "jira" {
		return len(s.globalJiraWebhookSecrets()) > 0
	}
	for _, factory := range cfg.Factories {
		if factory != nil && factory.Integration == integration && factoryWebhookSecretConfigured(cfg, factory) {
			return true
		}
	}
	if integration != "linear" {
		return false
	}
	if cfg.Integrations != nil {
		for _, li := range cfg.Integrations.Linear {
			if li.WebhookSecret != "" {
				return true
			}
		}
	}
	for _, workspace := range workspaces {
		for _, ref := range workspace.WebhookSecrets {
			if cfg.Secrets[ref] != "" {
				return true
			}
		}
	}
	return false
}

func factoryWebhookSecretConfigured(cfg *types.HubConfig, factory *types.FactoryConfig) bool {
	return factory.WebhookSecret != "" || cfg.Secrets[factory.WebhookSecretRef] != ""
}

// checkUnsignedWebhooks reports the webhook routes in use that have no secret,
// which are the ones security.require_webhook_secrets affects.
func (s *Server) checkUnsignedWebhooks(cfg *types.HubConfig) []DoctorCheck {
	var checks []DoctorCheck
	add := func(integration, source, target string) {
		effect := "Unsigned webhooks are accepted. Configure a webhook secret, then set security.require_webhook_secrets: true in hub.yaml."
		if cfg.Security.RequireWebhookSecrets {
			effect = "Its webhooks are rejected because security.require_webhook_secrets is on. Configure a webhook secret."
		}
		checks = append(checks, DoctorCheck{
			Category:    "integrations",
			Severity:    "warning",
			Title:       fmt.Sprintf("Unsigned %s webhooks: %s", integration, source),
			Description: fmt.Sprintf("No %s webhook secret is configured for the %s. %s", integration, source, effect),
			OK:          false,
			FixAction: &FixAction{
				Type:   "navigate",
				Target: target,
				Label:  "Add Secret",
			},
		})
	}

	names, _ := listExternalWorkspaceNames()
	for _, integration := range []string{"linear", "shortcut", "github-issues", "jira"} {
		workspaces, _ := loadExternalWorkflowsByIntegration(integration)
		used := make(map[string]bool)
		for _, workspace := range workspaces {
			used[workspace.Name] = true
		}
		for _, name := range names {
			if (used[name] || workspaceHasIssueTracker(name, integration)) && len(workspaceIssueTrackerWebhookSecrets(name, integration)) == 0 {
				add(integration, fmt.Sprintf("workspace %q", name), "/settings/issue-trackers")
			}
		}
		// The hub-level github-issues route always requires a secret.
		if len(workspaces) > 0 && integration != "github-issues" && !s.hubWebhookSecretConfigured(cfg, integration, workspaces) {
			add(integration, hubWebhookRoute, "/settings/issue-trackers")
		}
	}

	for _, factory := range cfg.Factories {
		if factory != nil && factory.Integration == "external" && isFactoryEnabled(factory) && !factoryWebhookSecretConfigured(cfg, factory) {
			add("external", fmt.Sprintf("factory %q", factory.Name), "/settings/secrets")
		}
	}
	return checks
}

func workspaceHasIssueTracker(workspace, trackerType string) bool {
	views, _ := workspaceIssueTrackerViews(workspace)
	for _, view := range views {
		if view.Type == trackerType {
			return true
		}
	}
	return false
}
