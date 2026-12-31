package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"strings"
	"sync"
	"time"
)

const gitHubTrustTTL = 10 * time.Minute

// gitHubTrustCache remembers which users can write to which repositories.
type gitHubTrustCache struct {
	mu      sync.Mutex
	entries map[string]gitHubTrustEntry
}

type gitHubTrustEntry struct {
	trusted bool
	expires time.Time
}

// trustsGitHubAuthor reports whether text or a pull request from a GitHub user
// may reach an agent. Everyone is trusted unless
// security.trusted_github_authors_only is on. Then it takes an owner, member or
// collaborator, or someone who can write to the repository: GitHub does not
// report private organization members as such. Apps are trusted, as a
// repository admin has to install them.
func (s *Server) trustsGitHubAuthor(repo, login, userType, association string) bool {
	s.mu.RLock()
	restricted := s.hubCfg != nil && s.hubCfg.Security.TrustedGitHubAuthorsOnly
	s.mu.RUnlock()
	if !restricted || strings.EqualFold(userType, "Bot") {
		return true
	}
	switch strings.ToUpper(association) {
	case "OWNER", "MEMBER", "COLLABORATOR":
		return true
	}
	return login != "" && s.canWriteGitHubRepo(repo, login)
}

func (s *Server) canWriteGitHubRepo(repo, login string) bool {
	key := strings.ToLower(repo + "\n" + login)
	s.gitHubTrust.mu.Lock()
	entry, ok := s.gitHubTrust.entries[key]
	s.gitHubTrust.mu.Unlock()
	if ok && time.Now().Before(entry.expires) {
		return entry.trusted
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	data, err := githubAPIWithBaseContext(ctx, s.ghBaseURL(),
		fmt.Sprintf("repos/%s/collaborators/%s/permission", repo, url.PathEscape(login)), s.tokenForRepo(repo))
	if err != nil {
		// Not cached, so the next event asks again.
		log.Printf("[github-trust] cannot check %s on %s, ignoring them for now: %v", login, repo, err)
		return false
	}
	permission, _ := data["permission"].(string)
	trusted := permission == "admin" || permission == "write"
	if !trusted {
		log.Printf("[github-trust] ignoring %s: no write access to %s", login, repo)
	}

	now := time.Now()
	s.gitHubTrust.mu.Lock()
	defer s.gitHubTrust.mu.Unlock()
	if s.gitHubTrust.entries == nil {
		s.gitHubTrust.entries = map[string]gitHubTrustEntry{}
	}
	for k, e := range s.gitHubTrust.entries {
		if now.After(e.expires) {
			delete(s.gitHubTrust.entries, k)
		}
	}
	s.gitHubTrust.entries[key] = gitHubTrustEntry{trusted: trusted, expires: now.Add(gitHubTrustTTL)}
	return trusted
}

// trustedGitHubItems keeps the comments or reviews, as the GitHub API lists
// them, whose authors are trusted.
func trustedGitHubItems[T any](s *Server, repo string, items []T) []T {
	kept := make([]T, 0, len(items))
	for _, item := range items {
		var author struct {
			User struct {
				Login string `json:"login"`
				Type  string `json:"type"`
			} `json:"user"`
			Association string `json:"author_association"`
		}
		if data, err := json.Marshal(item); err == nil {
			_ = json.Unmarshal(data, &author)
		}
		if s.trustsGitHubAuthor(repo, author.User.Login, author.User.Type, author.Association) {
			kept = append(kept, item)
		}
	}
	return kept
}

// quoteMarkdown quotes every line of someone else's text, so that none of it
// reads as part of the hub's own message.
func quoteMarkdown(text string) string {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(strings.TrimSpace(text))
	return "> " + strings.ReplaceAll(text, "\n", "\n> ")
}
