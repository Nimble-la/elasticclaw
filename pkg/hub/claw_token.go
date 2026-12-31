package hub

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/elasticclaw/elasticclaw/pkg/types"
)

const (
	clawTokenPrefix     = "ect1."
	clawTokenKeySetting = "claw_token_key"
)

var errInvalidClawToken = errors.New("invalid claw token")

// clawTokenIdentity is who a claw token speaks for. clawID is empty for the
// shared token, which cannot tell claws apart.
type clawTokenIdentity struct {
	tenantID string
	clawID   string
}

func (id clawTokenIdentity) allows(clawID string) bool {
	return id.clawID == "" || id.clawID == clawID
}

// loadClawTokenKey loads the key that signs per-claw tokens, creating it on
// first start. It lives in the hub database so that rotating the hub or claw
// token in hub.yaml does not lock out running claws.
func (s *Server) loadClawTokenKey() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS hub_settings (key TEXT PRIMARY KEY, value BLOB NOT NULL)`); err != nil {
		return err
	}
	fresh := make([]byte, 32)
	if _, err := rand.Read(fresh); err != nil {
		return err
	}
	if _, err := s.db.Exec(`INSERT INTO hub_settings(key,value) VALUES(?,?) ON CONFLICT(key) DO NOTHING`, clawTokenKeySetting, fresh); err != nil {
		return err
	}
	var key []byte
	if err := s.db.QueryRow(`SELECT value FROM hub_settings WHERE key=?`, clawTokenKeySetting).Scan(&key); err != nil {
		return err
	}
	if len(key) < 32 {
		return fmt.Errorf("stored claw token key is too short: %d bytes", len(key))
	}
	s.clawTokenKey = key
	return nil
}

func (s *Server) clawTokenMode() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.hubCfg.Security.ClawTokenMode
}

func (s *Server) signClawToken(clawID string) string {
	mac := hmac.New(sha256.New, s.clawTokenKey)
	_, _ = mac.Write([]byte("elasticclaw:claw-token:v1:" + clawID))
	return clawTokenPrefix + clawID + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// clawTokenFor returns the token to hand to clawID: its own token when
// per-claw tokens are on, the shared one otherwise. It takes s.mu, so do not
// call it with the lock held.
func (s *Server) clawTokenFor(clawID string) string {
	s.mu.RLock()
	mode, shared := s.hubCfg.Security.ClawTokenMode, s.hubCfg.ClawToken
	s.mu.RUnlock()
	if mode != types.ClawTokenModePerClaw && mode != types.ClawTokenModeRequired {
		return shared
	}
	if len(s.clawTokenKey) == 0 || clawID == "" {
		// Never fall back to the shared token here: it would reach every claw.
		log.Printf("[claw-token] cannot issue a token for claw %q", clawID)
		return ""
	}
	return s.signClawToken(clawID)
}

// withClawToken returns env with the claw's own token. Creators build env
// before the claw ID exists, so the token is settled at provisioning.
func (s *Server) withClawToken(env map[string]string, clawID string) map[string]string {
	if _, ok := env["ELASTICCLAW_CLAW_TOKEN"]; !ok {
		return env
	}
	return mergeDockerContainerEnv(env, map[string]string{"ELASTICCLAW_CLAW_TOKEN": s.clawTokenFor(clawID)})
}

// resolveClawToken authenticates a claw token. Per-claw tokens are accepted in
// every mode, so changing the mode back does not lock out running claws.
func (s *Server) resolveClawToken(token string) (clawTokenIdentity, error) {
	if strings.HasPrefix(token, clawTokenPrefix) {
		return s.resolvePerClawToken(token)
	}
	if s.clawTokenMode() == types.ClawTokenModeRequired {
		return clawTokenIdentity{}, errInvalidClawToken
	}
	tenantID, err := s.tenantByClawToken(token)
	if err != nil {
		return clawTokenIdentity{}, err
	}
	return clawTokenIdentity{tenantID: tenantID}, nil
}

func (s *Server) resolvePerClawToken(token string) (clawTokenIdentity, error) {
	end := strings.LastIndex(token, ".")
	if len(s.clawTokenKey) == 0 || end <= len(clawTokenPrefix) {
		return clawTokenIdentity{}, errInvalidClawToken
	}
	clawID := token[len(clawTokenPrefix):end]
	if !hmac.Equal([]byte(token), []byte(s.signClawToken(clawID))) {
		return clawTokenIdentity{}, errInvalidClawToken
	}
	var tenantID string
	err := s.db.QueryRow(`SELECT tenant_id FROM claws WHERE id = ?`, clawID).Scan(&tenantID)
	if errors.Is(err, sql.ErrNoRows) {
		return clawTokenIdentity{}, errInvalidClawToken
	}
	if err != nil {
		return clawTokenIdentity{}, err
	}
	return clawTokenIdentity{tenantID: tenantID, clawID: clawID}, nil
}

// validClawToken reports whether token authenticates a request for clawID: the
// claw's own token, the configured shared token, or the claw token of the
// tenant that owns clawID. The shared forms are refused in required mode, and
// an empty token never matches.
func (s *Server) validClawToken(token, clawID string) bool {
	if token == "" {
		return false
	}
	s.mu.RLock()
	want, mode := s.hubCfg.ClawToken, s.hubCfg.Security.ClawTokenMode
	s.mu.RUnlock()
	if mode != types.ClawTokenModeRequired && want != "" && subtle.ConstantTimeCompare([]byte(token), []byte(want)) == 1 {
		return true
	}
	id, err := s.resolveClawToken(token)
	if err != nil {
		return false
	}
	if id.clawID != "" {
		return id.clawID == clawID
	}
	var owned int
	err = s.db.QueryRow(`SELECT 1 FROM claws WHERE id = ? AND tenant_id = ?`, clawID, id.tenantID).Scan(&owned)
	return err == nil
}

// warnSharedClawToken logs a claw still connecting with the shared token, so an
// operator can tell when required mode is safe.
func (s *Server) warnSharedClawToken(id clawTokenIdentity, clawID string) {
	if id.clawID == "" && s.clawTokenMode() == types.ClawTokenModePerClaw {
		log.Printf("[claw-token] WARNING claw %s connected with the shared claw token; it would be rejected with security.claw_token_mode: required", shortID(clawID))
	}
}
