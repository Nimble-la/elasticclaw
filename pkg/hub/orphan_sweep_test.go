package hub

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/elasticclaw/elasticclaw/pkg/types"
)

func TestSweepOrphans(t *testing.T) {
	s, db := NewTestServerWithConfig(t, &types.HubConfig{Liveness: &types.LivenessConfig{DeleteOrphanSandboxes: true}}, "", "", "")
	for id, status := range map[string]string{"live": "connected", "failed": "error"} {
		if _, err := db.Exec(`INSERT INTO claws(id, tenant_id, name, template, provider, provider_id, default_model, template_files, github_repos, linear_workspace, nix, docker, llm_key, tags, status, created_at) VALUES(?,'test-tenant-id',?,'','docker',?,'','{}','[]','',0,0,'','[]',?,datetime('now'))`,
			id, id, "ec-"+id, status); err != nil {
			t.Fatal(err)
		}
	}
	docker := []string{"ec-live", "ec-failed", "ec-orphan", ""}
	var listErr error
	var deleted []string
	sweep := &orphanSweep{
		list: func(_ context.Context, provider string) ([]*types.Instance, error) {
			if provider != "docker" {
				return nil, nil
			}
			var out []*types.Instance
			for _, id := range docker {
				out = append(out, &types.Instance{ID: id, Name: id})
			}
			return out, listErr
		},
		terminate: func(provider, id string) error {
			deleted = append(deleted, provider+"/"+id)
			return errors.New("try again")
		},
	}
	start := time.Now()
	expect := func(when string, want ...string) {
		t.Helper()
		if !slices.Equal(deleted, want) {
			t.Fatalf("%s: deleted %v, want %v", when, deleted, want)
		}
		deleted = nil
	}

	s.sweepOrphans(sweep, start)
	expect("first seen")
	listErr = errors.New("provider is down")
	s.sweepOrphans(sweep, start.Add(30*time.Minute))
	expect("provider down")
	listErr = nil
	s.sweepOrphans(sweep, start.Add(orphanGrace-time.Second))
	expect("within the grace period")
	s.sweepOrphans(sweep, start.Add(orphanGrace))
	expect("after the grace period", "docker/ec-orphan")
	s.sweepOrphans(sweep, start.Add(orphanGrace+time.Minute))
	expect("retry after a failed delete", "docker/ec-orphan")

	s.hubCfg.Liveness.DeleteOrphanSandboxes = false
	s.sweepOrphans(sweep, start.Add(2*orphanGrace))
	expect("setting off")
	if !sweep.reported["docker:ec-orphan"] {
		t.Fatal("orphan was not reported")
	}

	// A sandbox that disappears and comes back starts a new grace period.
	s.hubCfg.Liveness.DeleteOrphanSandboxes = true
	docker = nil
	s.sweepOrphans(sweep, start.Add(3*orphanGrace))
	docker = []string{"ec-orphan"}
	s.sweepOrphans(sweep, start.Add(4*orphanGrace))
	expect("seen again")
}

func TestSweepOrphansKeepsSandboxesWhenTheDatabaseFails(t *testing.T) {
	s, db := NewTestServerWithConfig(t, &types.HubConfig{Liveness: &types.LivenessConfig{DeleteOrphanSandboxes: true}}, "", "", "")
	sweep := &orphanSweep{
		list: func(context.Context, string) ([]*types.Instance, error) {
			return []*types.Instance{{ID: "ec-1"}}, nil
		},
		terminate: func(_, id string) error { t.Errorf("deleted %s", id); return nil },
		firstSeen: map[string]time.Time{"docker:ec-1": time.Now().Add(-2 * orphanGrace), "daytona:ec-1": time.Now().Add(-2 * orphanGrace)},
	}
	_ = db.Close()
	s.sweepOrphans(sweep, time.Now())
}

func TestSandboxLabelsDifferPerHub(t *testing.T) {
	a := (&Server{identity: &HubIdentity{PublicKey: "a"}}).sandboxLabels()
	b := (&Server{identity: &HubIdentity{PublicKey: "b"}}).sandboxLabels()
	if a[hubLabel] == "" || a[hubLabel] == b[hubLabel] {
		t.Fatalf("labels %v and %v", a, b)
	}
	s := &Server{hubCfg: &types.HubConfig{Providers: map[string]types.ProviderConfig{"docker": {}}}}
	if _, err := s.ownSandboxes(context.Background(), "docker"); err == nil {
		t.Fatal("listed sandboxes without a label to select them")
	}
}
