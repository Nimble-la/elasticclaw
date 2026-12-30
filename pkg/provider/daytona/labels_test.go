package daytona

import (
	"context"
	"testing"
)

func TestHasLabels(t *testing.T) {
	want := map[string]string{"elasticclaw.hub": "abc"}
	if !hasLabels(map[string]string{"elasticclaw.hub": "abc", "other": "x"}, want) {
		t.Error("matching sandbox refused")
	}
	for _, have := range []map[string]string{nil, {}, {"elasticclaw.hub": "other"}} {
		if hasLabels(have, want) {
			t.Errorf("%v accepted", have)
		}
	}
	if _, err := (&Provider{}).ListLabeled(context.Background(), nil); err == nil {
		t.Error("listed sandboxes without labels")
	}
}
