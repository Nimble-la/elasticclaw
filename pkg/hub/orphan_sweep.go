package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/elasticclaw/elasticclaw/pkg/types"
)

const (
	hubLabel = "elasticclaw.hub"

	orphanSweepInterval = 15 * time.Minute
	// orphanGrace leaves time for a new sandbox to be recorded on its claw.
	orphanGrace      = time.Hour
	orphanSweepLimit = 10
)

// sandboxLabels marks a sandbox as created by this hub. Hubs can share a
// provider account, so a hub must never act on a sandbox without its own label.
func (s *Server) sandboxLabels() map[string]string {
	if s.identity == nil || s.identity.PublicKey == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(s.identity.PublicKey))
	return map[string]string{hubLabel: hex.EncodeToString(sum[:8])}
}

// ownSandboxes lists this hub's sandboxes. Only Daytona and Docker have labels.
func (s *Server) ownSandboxes(ctx context.Context, provider string) ([]*types.Instance, error) {
	s.mu.RLock()
	cfg, ok := s.hubCfg.Providers[provider]
	s.mu.RUnlock()
	if !ok {
		return nil, nil
	}
	labels := s.sandboxLabels()
	if len(labels) == 0 {
		return nil, errors.New("hub has no identity") // without a label, every sandbox would match
	}
	switch provider {
	case "daytona":
		p, err := newDaytonaProvider(cfg)
		if err != nil {
			return nil, err
		}
		return p.ListLabeled(ctx, labels)
	case "docker":
		p, err := newDockerProvider(cfg)
		if err != nil {
			return nil, err
		}
		return p.ListLabeled(ctx, labels)
	}
	return nil, fmt.Errorf("provider %q has no sandbox labels", provider)
}

// orphanSweep finds sandboxes this hub created that no claw refers to, such as
// one whose creation was interrupted before it was recorded.
type orphanSweep struct {
	list      func(ctx context.Context, provider string) ([]*types.Instance, error)
	terminate func(provider, id string) error
	firstSeen map[string]time.Time
	reported  map[string]bool
}

func (s *Server) runOrphanSweep() {
	sweep := &orphanSweep{list: s.ownSandboxes, terminate: s.terminateVMErr}
	ticker := time.NewTicker(orphanSweepInterval)
	defer ticker.Stop()
	for range ticker.C {
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[orphans] panic: %v", r)
				}
			}()
			s.sweepOrphans(sweep, time.Now())
		}()
	}
}

func (s *Server) sweepOrphans(sweep *orphanSweep, at time.Time) {
	s.mu.RLock()
	liveness := livenessConfig(s.hubCfg)
	remove := liveness != nil && liveness.DeleteOrphanSandboxes
	s.mu.RUnlock()

	seen, reported := map[string]time.Time{}, map[string]bool{}
	removed := 0
	for _, provider := range []string{"daytona", "docker"} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		sandboxes, err := sweep.list(ctx, provider)
		cancel()
		if err != nil {
			log.Printf("[orphans] list %s sandboxes: %v", provider, err)
			// Keep what is known about this provider for the next sweep.
			for key, first := range sweep.firstSeen {
				if strings.HasPrefix(key, provider+":") {
					seen[key], reported[key] = first, sweep.reported[key]
				}
			}
			continue
		}
		for _, sandbox := range sandboxes {
			if sandbox.ID == "" {
				continue
			}
			var claws int
			if err := s.db.QueryRow(`SELECT COUNT(*) FROM claws WHERE provider_id=?`, sandbox.ID).Scan(&claws); err != nil {
				log.Printf("[orphans] look up sandbox %s: %v", sandbox.ID, err)
				continue
			}
			if claws > 0 {
				continue // still in use, or the reaper is already removing it
			}
			key := provider + ":" + sandbox.ID
			first, known := sweep.firstSeen[key]
			if !known {
				first = at
			}
			seen[key], reported[key] = first, sweep.reported[key]
			if at.Sub(first) < orphanGrace {
				continue
			}
			if !remove {
				if !reported[key] {
					log.Printf("[orphans] %s sandbox %s (%s) belongs to no claw. Remove it, or set liveness.delete_orphan_sandboxes", provider, sandbox.ID, sandbox.Name)
					reported[key] = true
				}
				continue
			}
			if removed >= orphanSweepLimit {
				continue
			}
			removed++
			log.Printf("[orphans] deleting %s sandbox %s (%s): it belongs to no claw", provider, sandbox.ID, sandbox.Name)
			if err := sweep.terminate(provider, sandbox.ID); err != nil {
				log.Printf("[orphans] delete %s sandbox %s: %v", provider, sandbox.ID, err)
			}
		}
	}
	sweep.firstSeen, sweep.reported = seen, reported
}
