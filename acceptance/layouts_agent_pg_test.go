package acceptance

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	workflows "github.com/CharitonMedia/togavsu-workflows"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// agentLayouts is an agent with a bearer token that got who's context token from the
// core and calls this module's layout endpoints with it.
type agentLayouts struct {
	t   *testing.T
	who string
	cl  *coretest.Client
	tok string
}

func (k *kit) agentLayouts(who string) agentLayouts {
	k.t.Helper()
	cl := k.AgentToken(who, "modules:read")
	tok, _ := cl.Must(http.StatusCreated, http.MethodPost, "/api/v1/modules/"+workflows.ID+"/context-tokens", map[string]any{}).JSON["token"].(string)
	if tok == "" {
		k.t.Fatalf("%s: the agent got no context token", who)
	}
	return agentLayouts{t: k.t, who: who, cl: cl, tok: tok}
}

// do makes one call and wants status (and code, when set); an OK answer is the
// arrangement after it.
func (a agentLayouts) do(method, path string, body any, want int, code string) modulekit.LayoutArrangement {
	a.t.Helper()
	r := a.cl.Do(method, "/m/"+workflows.ID+"/api/layouts/"+path, body, coretest.ContextHeader, a.tok)
	if r.Code != want || (code != "" && !strings.Contains(r.Body, `"code":"`+code+`"`)) {
		a.t.Fatalf("%s %s %s: %d %s", a.who, method, path, r.Code, r.Body)
	}
	var arr modulekit.LayoutArrangement
	if want == http.StatusOK {
		if err := json.Unmarshal([]byte(r.Body), &arr); err != nil || len(arr.Panels) == 0 {
			a.t.Fatalf("%s %s %s: no arrangement in the answer", a.who, method, path)
		}
	}
	return arr
}

func (a agentLayouts) ok(method, path string, body any) modulekit.LayoutArrangement {
	a.t.Helper()
	return a.do(method, path, body, http.StatusOK, "")
}

// arranged is the drawn order: each panel's id, with :side or :hidden where it applies.
func arranged(a modulekit.LayoutArrangement) string {
	var out []string
	for _, p := range a.Panels {
		v := p.ID
		if p.Column == "side" {
			v += ":side"
		}
		if p.Hidden {
			v += ":hidden"
		}
		out = append(out, v)
	}
	return strings.Join(out, " ")
}

func setupNamed(a modulekit.LayoutArrangement, name string) (modulekit.LayoutSetup, bool) {
	for _, st := range a.Setups {
		if st.Name == name {
			return st, true
		}
	}
	return modulekit.LayoutSetup{}, false
}

// Every layout action through this module's JSON endpoints, as an agent: the agent's
// bearer token gets a context token from the core, and the module calls the real core
// with it. Save, apply, default, rename, overwrite, delete, Reset to the default and to
// the standard layout, a duplicate name, the setup limit, and a role's starting layout
// that an admin may set, an attorney and staff may not, and Reset to standard restores
// exactly. The pinned core gives API tokens the modules:read scope only for admins and
// attorneys, so the agents here act for those two; staff is refused through the frame.
func TestLayoutsAgentEndpointsOnTheCore(t *testing.T) {
	k := installed(t)
	atty := k.agentLayouts(coretest.Attorney)

	standard := atty.ok(http.MethodGet, "tasks", nil)
	if got := arranged(standard); got != "filters list runs" || standard.Page != "m.workflows.tasks" {
		t.Fatalf("standard tasks %s %q", standard.Page, got)
	}
	// An admin-only screen's layout is not the attorney's to read.
	atty.do(http.MethodGet, "templates", nil, http.StatusNotFound, "not_found")

	atty.ok(http.MethodPost, "tasks/panels/list/up", map[string]any{"past": "filters"})
	saved := atty.ok(http.MethodPost, "tasks/setups", map[string]any{"name": "Morning", "default": true})
	morning, ok := setupNamed(saved, "Morning")
	if !ok || !morning.Default || saved.Current != "Morning" || arranged(saved) != "list filters runs" {
		t.Fatalf("save default: ok %v default %v current %q order %q", ok, morning.Default, saved.Current, arranged(saved))
	}
	atty.ok(http.MethodPost, "tasks/panels/runs/hide", map[string]any{})
	saved = atty.ok(http.MethodPost, "tasks/setups", map[string]any{"name": "Quiet"})
	quiet, ok := setupNamed(saved, "Quiet")
	if !ok || quiet.Default {
		t.Fatalf("save second: ok %v default %v", ok, quiet.Default)
	}
	quietOrder := arranged(saved)

	// Rename keeps the setup and changes its name.
	renamed := atty.ok(http.MethodPost, "tasks/setups/"+string(quiet.ID)+"/rename", map[string]any{"name": "Quiet day"})
	if st, ok := setupNamed(renamed, "Quiet day"); !ok || st.ID != quiet.ID {
		t.Fatalf("rename: found %v", ok)
	}
	if _, ok := setupNamed(renamed, "Quiet"); ok {
		t.Fatal("rename kept the old name")
	}

	// Apply opens a setup exactly as saved.
	if got := arranged(atty.ok(http.MethodPost, "tasks/setups/"+string(morning.ID)+"/apply", map[string]any{})); got != "list filters runs" {
		t.Fatalf("apply Morning %q", got)
	}

	// Overwrite replaces Morning with the arrangement on screen now.
	atty.ok(http.MethodPost, "tasks/panels/filters/side", map[string]any{})
	atty.ok(http.MethodPost, "tasks/setups/"+string(morning.ID)+"/overwrite", map[string]any{})
	atty.ok(http.MethodPost, "tasks/setups/"+string(quiet.ID)+"/apply", map[string]any{})
	overwritten := arranged(atty.ok(http.MethodPost, "tasks/setups/"+string(morning.ID)+"/apply", map[string]any{}))
	if !strings.Contains(overwritten, "filters:side") {
		t.Fatalf("after overwrite %q", overwritten)
	}

	// Make Quiet day the default; Reset with no choice opens it, offered first.
	def := atty.ok(http.MethodPost, "tasks/setups/"+string(quiet.ID)+"/default", map[string]any{})
	if st, _ := setupNamed(def, "Quiet day"); !st.Default || arranged(def) != quietOrder {
		t.Fatalf("make default: default %v order %q", st.Default, arranged(def))
	}
	reset := atty.ok(http.MethodPost, "tasks/reset", map[string]any{})
	if arranged(reset) != quietOrder || len(reset.Options) == 0 || reset.Options[0].ID != quiet.ID {
		t.Fatalf("reset to the default: order %q, default offered first %v", arranged(reset), len(reset.Options) > 0 && reset.Options[0].ID == quiet.ID)
	}

	// Delete takes Morning off the list.
	if _, ok := setupNamed(atty.ok(http.MethodDelete, "tasks/setups/"+string(morning.ID), nil), "Morning"); ok {
		t.Fatal("delete kept the setup")
	}

	// Reset to the standard layout puts the screen back as the module ships it.
	if got := arranged(atty.ok(http.MethodPost, "tasks/reset", map[string]any{"setup_id": string(modulekit.LayoutStandard)})); got != arranged(standard) {
		t.Fatalf("reset to standard %q", got)
	}
	if got := layoutOrder(k.page(k.do(coretest.Attorney, http.MethodGet, "/tasks", "", nil))); got != "filters list runs" {
		t.Fatalf("attorney tasks drawn after reset %q", got)
	}

	// A duplicate name and one setup past the limit are each 409.
	atty.do(http.MethodPost, "tasks/setups", map[string]any{"name": "Quiet day"}, http.StatusConflict, "conflict")
	full := atty.ok(http.MethodGet, "tasks", nil)
	for i := len(full.Setups); i < full.SetupLimit; i++ {
		atty.ok(http.MethodPost, "tasks/setups", map[string]any{"name": "Extra " + strconv.Itoa(i)})
	}
	atty.do(http.MethodPost, "tasks/setups", map[string]any{"name": "One too many"}, http.StatusConflict, "layout_limit")

	// An admin gives staff a starting layout of the matter screen: messages first and
	// the applied list hidden.
	admin := k.agentLayouts(coretest.Admin)
	declared := arranged(admin.ok(http.MethodGet, "matter", nil))
	admin.ok(http.MethodPost, "matter/panels/messages/up", map[string]any{"past": "actions"})
	role := arranged(admin.ok(http.MethodPost, "matter/panels/applied/hide", map[string]any{}))
	if role == declared || !strings.HasPrefix(role, "messages ") {
		t.Fatalf("admin matter %q (declared %q)", role, declared)
	}
	admin.ok(http.MethodPost, "matter/role-layout", map[string]any{"role": "attorney"})

	// An attorney's agent may not set a role's starting layout, and neither may staff.
	atty.do(http.MethodPost, "matter/role-layout", map[string]any{"role": "attorney"}, http.StatusForbidden, "")
	if r := k.do(coretest.Staff, http.MethodPost, "/api/layouts/matter/role-layout", "", map[string]any{"role": "staff"}); r.Code != http.StatusForbidden || !strings.Contains(r.Body, `"code":"forbidden"`) {
		t.Fatalf("staff role layout: %d %s", r.Code, r.Body)
	}
	// The attorney starts from the role layout, saves a different default, and Reset to
	// standard restores the role layout exactly.
	if got := arranged(atty.ok(http.MethodGet, "matter", nil)); got != role {
		t.Fatalf("attorney starts from %q, want the role layout %q", got, role)
	}
	atty.ok(http.MethodPost, "matter/panels/messages/hide", map[string]any{})
	mine := atty.ok(http.MethodPost, "matter/setups", map[string]any{"name": "Mine", "default": true})
	if arranged(mine) == role {
		t.Fatalf("attorney default matches the role layout %q", arranged(mine))
	}
	offered := false
	for _, o := range mine.Options {
		offered = offered || o.ID == modulekit.LayoutStandard
	}
	if !offered {
		t.Fatal("Reset does not offer the role layout")
	}
	if got := arranged(atty.ok(http.MethodPost, "matter/reset", map[string]any{"setup_id": string(modulekit.LayoutStandard)})); got != role {
		t.Fatalf("attorney reset to standard %q, want the role layout %q", got, role)
	}
	// Staff has no starting layout from the admin and keeps the declared screen.
	var sa modulekit.LayoutArrangement
	k.decode(k.want(k.do(coretest.Staff, http.MethodGet, "/api/layouts/matter", "", nil), http.StatusOK), &sa)
	if arranged(sa) != declared {
		t.Fatalf("staff matter %q, want %q", arranged(sa), declared)
	}
}
