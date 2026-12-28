package cmd

import (
	"testing"

	"github.com/elasticclaw/elasticclaw/pkg/install"
)

func TestBuildDownloadURLUsesReleaseRepo(t *testing.T) {
	orig := install.ReleaseRepo
	t.Cleanup(func() { install.ReleaseRepo = orig })

	got, err := buildDownloadURL("2026.12.21")
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://github.com/elasticclaw/elasticclaw/releases/download/2026.12.21/"; got[:len(want)] != want {
		t.Fatalf("default repo: got %q, want prefix %q", got, want)
	}

	install.ReleaseRepo = "example-org/elasticclaw"
	if releaseOwner() != "example-org" || releaseName() != "elasticclaw" {
		t.Fatalf("owner/name = %q/%q", releaseOwner(), releaseName())
	}
	got, err = buildDownloadURL("2026.12.21-fork")
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://github.com/example-org/elasticclaw/releases/download/2026.12.21-fork/"; got[:len(want)] != want {
		t.Fatalf("override repo: got %q, want prefix %q", got, want)
	}
}

// Fork tags carry a hyphenated suffix (2026.12.21-fork, hotfix
// 2026.12.21-fork.1). Upgrades must stay on the fork's track and pick the
// highest hotfix, the same way upstream's stable tags do.
func TestReleaseTrackForSuffixedTags(t *testing.T) {
	cases := []struct {
		version, track string
	}{
		{"2026.12.21", "2026.12.21"},
		{"2026.12.21.1", "2026.12.21"},
		{"2026.12.21-fork", "2026.12.21-fork"},
		{"2026.12.21-fork.2", "2026.12.21-fork"},
		{"2026.12.21-fork-rc.1", "2026.12.21-fork-rc"},
	}
	for _, c := range cases {
		if got := extractTrack(c.version); got != c.track {
			t.Errorf("extractTrack(%q) = %q, want %q", c.version, got, c.track)
		}
	}

	track := extractTrack("2026.12.21-fork")
	for tag, want := range map[string]bool{
		"2026.12.21-fork":      true,
		"2026.12.21-fork.3":    true,
		"2026.12.21":           false,
		"2026.12.21.1":         false,
		"2026.12.21-fork-rc.1": false,
		"2026.12.21-forkish.1": false,
	} {
		if got := releaseMatchesTrack(tag, track); got != want {
			t.Errorf("releaseMatchesTrack(%q, %q) = %v, want %v", tag, track, got, want)
		}
	}
	if got := trackSuffix("2026.12.21-fork.3", track); got != 3 {
		t.Errorf("trackSuffix = %d, want 3", got)
	}
}
