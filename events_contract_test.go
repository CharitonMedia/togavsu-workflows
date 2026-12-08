package workflows

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/api"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// TestSubscriptionsAreDeliverable checks every subscribed event against the core
// contract's delivery rule (x-togavsu-event-scopes): a core event reaches the module
// only when the manifest holds each read scope listed for it, and a core action with
// no scope entry is never delivered. A module event (intake.*) needs events:read only.
func TestSubscriptionsAreDeliverable(t *testing.T) {
	m, err := modulekit.ParseManifest([]byte(manifest(t)))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Core   []string            `json:"x-togavsu-core-events"`
		Scopes map[string][]string `json:"x-togavsu-event-scopes"`
	}
	if err := json.Unmarshal(api.OpenAPI, &doc); err != nil {
		t.Fatal(err)
	}
	core := map[string]bool{}
	for _, e := range doc.Core {
		core[e] = true
	}
	held := map[string]bool{}
	for _, p := range m.Permissions {
		held[p.Scope] = true
	}
	if !held["events:read"] {
		t.Fatal("events:read is missing")
	}
	for _, ev := range m.Events {
		scopes, known := doc.Scopes[ev]
		reserved := core[ev] || strings.HasPrefix(ev, "core.") || strings.HasPrefix(ev, "calendar.")
		switch {
		case known && len(scopes) == 0, !known && reserved:
			t.Errorf("%s is a core action the contract never delivers to a module", ev)
		}
		for _, s := range scopes {
			if !held[s] {
				t.Errorf("%s needs %s in the manifest to be delivered", ev, s)
			}
		}
	}
	for _, ev := range triggerEvents {
		found := false
		for _, sub := range m.Events {
			found = found || sub == ev.Action
		}
		if !found {
			t.Errorf("trigger event %s is not subscribed", ev.Action)
		}
	}
}
