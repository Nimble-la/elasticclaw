package hub

import (
	"context"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

// OpenCode Go (https://opencode.ai) is an OpenAI-compatible subscription
// gateway. OpenClaw ships an "opencode-go" provider plugin for agents; the hub
// talks to the same endpoint for AI chat and failure summaries.
const (
	opencodeGoProvider     = "opencode-go"
	opencodeGoBaseURL      = "https://opencode.ai/zen/go/v1"
	defaultOpencodeGoModel = "opencode-go/deepseek-v4.1-flash"

	// opencodeSessionHeader is required on OpenCode Go chat requests; without
	// it the gateway answers 4xx "MissingSessionID".
	opencodeSessionHeader = "x-opencode-session"
)

// setOpenAICompatibleHeaders sets the JSON, auth and provider-specific headers
// of a chat request to an OpenAI-compatible provider.
func setOpenAICompatibleHeaders(req *http.Request, provider openAICompatibleProvider, apiKey string) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	if provider.SessionHeader {
		// Hub calls are one-shot (a chat turn or a summary), so each gets its own session.
		req.Header.Set(opencodeSessionHeader, newOpencodeSessionID())
	}
}

func newOpencodeSessionID() string { return "elasticclaw-" + uuid.NewString() }

// fetchOpencodeGoModelOptions lists the chat models of the OpenCode Go catalog
// from GET /models, in the order the gateway returns them.
func (s *Server) fetchOpencodeGoModelOptions(ctx context.Context, apiKey string) ([]LLMModelOption, error) {
	baseURL := strings.TrimRight(s.opencodeGoBaseURL, "/")
	if baseURL == "" {
		baseURL = opencodeGoBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)

	var body struct {
		Data []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"data"`
	}
	if err := getProviderJSON(req, opencodeGoProvider, &body); err != nil {
		return nil, err
	}

	options := make([]LLMModelOption, 0, len(body.Data))
	for _, model := range body.Data {
		id := strings.TrimSpace(model.ID)
		if id == "" || (model.Type != "" && model.Type != "chat") {
			continue
		}
		name := strings.TrimSpace(model.Name)
		if name == "" {
			name = id
		}
		options = append(options, LLMModelOption{ID: opencodeGoProvider + "/" + id, Name: name})
	}
	return dedupeModelOptions(options), nil
}
