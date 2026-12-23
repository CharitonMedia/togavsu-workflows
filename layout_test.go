package workflows

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// screenTemplates maps each layout page to the template that draws it.
var screenTemplates = map[string]string{layoutTasks: "tasks", layoutMatter: "matter", layoutTemplates: "templates",
	layoutTemplate: "template", layoutQuick: "quick", layoutSearch: "search"}

func TestLayoutPagesDeclaredAndDrawn(t *testing.T) {
	decl, err := declaredLayouts()
	if err != nil {
		t.Fatal(err)
	}
	if len(decl) != len(screenTemplates) {
		t.Fatalf("manifest declares %d layout pages, screens draw %d", len(decl), len(screenTemplates))
	}
	for id, name := range screenTemplates {
		p, ok := decl[id]
		if !ok {
			t.Fatalf("layout page %s missing from the manifest", id)
		}
		if pages.Lookup(name) == nil {
			t.Fatalf("no template %s", name)
		}
		for _, panel := range p.Panels {
			if pages.Lookup(name+"."+panel.ID) == nil {
				t.Errorf("page %s panel %s has no template %s.%s", id, panel.ID, name, panel.ID)
			}
		}
	}
}

var panelRE = regexp.MustCompile(`data-panel="([a-z-]+)"`)

func panelOrder(body string) string {
	var out []string
	for _, m := range panelRE.FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	return strings.Join(out, " ")
}

func drawTemplates(t *testing.T, s *Server, query string) string {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/templates?context="+testContextToken+query, nil)
	w := httptest.NewRecorder()
	s.screen(w, r, viewer{UserID: "u-staff", Roles: []string{"staff"}, Token: testContextToken}, "templates", layoutTemplates, "Workflow templates", nil,
		map[string]any{"Templates": []Template{{ID: "t1", Name: "Sample v. Placeholder intake", Status: "active"}}, "Status": ""})
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	return w.Body.String()
}

func TestLayoutFallbackDrawsDeclaredOrder(t *testing.T) {
	s := New(Config{})
	body := drawTemplates(t, s, "&edit=1")
	if got := panelOrder(body); got != "actions filters list" {
		t.Fatalf("fallback order %q", got)
	}
	if strings.Contains(body, "page-setups") || strings.Contains(body, `name="op"`) || !strings.Contains(body, "Sample v. Placeholder intake") {
		t.Fatal("fallback drew layout controls or lost content")
	}
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"code":"internal","message":"down"}`, http.StatusInternalServerError)
	}))
	defer core.Close()
	if got := panelOrder(drawTemplates(t, New(Config{Core: core.URL, Token: testModuleToken}), "")); got != "actions filters list" {
		t.Fatalf("order with a failing core %q", got)
	}
}

// fakeLayoutCore keeps one viewer's arrangement of the templates screen and answers
// the module layout API the way the core does.
type fakeLayoutCore struct {
	mu     sync.Mutex
	order  []string
	hidden map[string]bool
	ops    []string
}

func (f *fakeLayoutCore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/api/v1/modules/"+ID+"/context-tokens/verify" {
		_ = json.NewEncoder(w).Encode(map[string]any{"viewer_user_id": "u-admin", "roles": []string{"admin"}})
		return
	}
	base := "/api/v1/modules/workflows/layout-pages/" + layoutTemplates
	if r.Header.Get("Authorization") != "Bearer "+testModuleToken || r.Header.Get("X-Togavsu-Context-Token") != testContextToken || !strings.HasPrefix(r.URL.Path, base) {
		http.Error(w, `{"code":"forbidden","message":"no"}`, http.StatusForbidden)
		return
	}
	if rest := strings.TrimPrefix(r.URL.Path, base); strings.HasPrefix(rest, "/panels/") && r.Method == http.MethodPost {
		parts := strings.Split(strings.TrimPrefix(rest, "/panels/"), "/")
		panel, op := parts[0], parts[1]
		f.ops = append(f.ops, panel+":"+op)
		for i, id := range f.order {
			if id != panel {
				continue
			}
			switch {
			case op == modulekit.PanelUp && i > 0:
				f.order[i], f.order[i-1] = f.order[i-1], f.order[i]
			case op == modulekit.PanelHide:
				f.hidden[panel] = true
			}
			break
		}
	}
	decl, _ := declaredLayouts()
	titles := map[string]string{}
	for _, p := range decl[layoutTemplates].Panels {
		titles[p.ID] = p.Title
	}
	a := modulekit.LayoutArrangement{Page: modulekit.LayoutPageID(ID, layoutTemplates), SetupLimit: 10, CanSave: true,
		Options: []modulekit.LayoutSetup{{ID: modulekit.LayoutStandard, Name: "Standard", Current: true}}}
	for i, id := range f.order {
		a.Panels = append(a.Panels, modulekit.LayoutPanel{ID: id, Title: titles[id], Column: "main", Hidden: f.hidden[id], Order: i})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(a)
}

func TestLayoutFollowsCoreAndCustomizeRoundTrip(t *testing.T) {
	fake := &fakeLayoutCore{order: []string{"actions", "filters", "list"}, hidden: map[string]bool{}}
	core := httptest.NewServer(fake)
	defer core.Close()
	s := New(Config{Core: core.URL, Token: testModuleToken})

	body := drawTemplates(t, s, "")
	if got := panelOrder(body); got != "actions filters list" {
		t.Fatalf("standard order %q", got)
	}
	if !strings.Contains(body, `id="page-setups"`) || !strings.Contains(body, `href="/ui/static/app.css"`) || strings.Contains(body, `name="op"`) {
		t.Fatal("screen lacks the setup bar or core stylesheet, or shows Customize buttons outside Customize")
	}
	if edit := drawTemplates(t, s, "&edit=1"); !strings.Contains(edit, `action="/m/workflows/layout/panel"`) || !strings.Contains(edit, `value="up"`) {
		t.Fatalf("Customize lacks panel buttons; drawn %q", panelOrder(edit))
	}

	h := s.Handler()
	post := func(panel, op, past string) {
		t.Helper()
		form := url.Values{"context": {testContextToken}, "page": {layoutTemplates}, "back": {"/m/workflows/templates?context=" + testContextToken},
			"edit": {"1"}, "panel": {panel}, "op": {op}, "past": {past}}
		r := httptest.NewRequest(http.MethodPost, "/layout/panel", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/m/workflows/templates?") {
			t.Fatalf("panel op answered %d %q", w.Code, pathOnly(w.Header().Get("Location")))
		}
	}
	post("list", modulekit.PanelUp, "filters")
	post("actions", modulekit.PanelHide, "")
	if strings.Join(fake.ops, " ") != "list:up actions:hide" {
		t.Fatalf("core saw %v", fake.ops)
	}
	body = drawTemplates(t, s, "")
	if got := panelOrder(body); got != "list filters" || strings.Contains(body, "New template</a>") {
		t.Fatalf("order after Customize %q", got)
	}
	if edit := drawTemplates(t, s, "&edit=1"); !strings.Contains(edit, `id="hidden-panels"`) {
		t.Fatal("Customize does not list the hidden panel")
	}
}

// conditionalCore answers one arrangement for every layout read.
func conditionalCore(t *testing.T, page string, ids ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := modulekit.LayoutArrangement{Page: modulekit.LayoutPageID(ID, page), SetupLimit: ten, CanSave: true,
			Options: []modulekit.LayoutSetup{{ID: modulekit.LayoutStandard, Name: "Standard", Current: true}}}
		for i, id := range ids {
			a.Panels = append(a.Panels, modulekit.LayoutPanel{ID: id, Title: id, Column: "main", Order: i})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(a)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// panelHTML is one drawn panel's section.
func panelHTML(body, id string) string {
	_, rest, ok := strings.Cut(body, `id="panel-`+id+`"`)
	if !ok {
		return ""
	}
	sec, _, _ := strings.Cut(rest, "</section>")
	return sec
}

// Customize buttons move past panels that are drawn. On a matter with no workflow the
// Milestones and Steps panels have no body, so Messages moves up past Applied
// workflows; on quick-create with a matter chosen only Task details is drawn, so it has
// no move buttons at all.
func TestLayoutButtonsSkipPanelsNotDrawn(t *testing.T) {
	core := conditionalCore(t, layoutMatter, "actions", "apply", "applied", "milestones", "steps", "messages")
	s := New(Config{Core: core.URL, Token: testModuleToken})
	v := viewer{UserID: "u-staff", Roles: []string{"staff"}, Token: testContextToken}
	r := httptest.NewRequest(http.MethodGet, "/matter?matter_id=m1&edit=1&context="+testContextToken, nil)
	w := httptest.NewRecorder()
	s.screen(w, r, v, "matter", layoutMatter, "Workflow", &coreMatter{ID: "m1", Number: "0001", Name: "Sample v. Placeholder"}, map[string]any{
		"Drafts": nil, "Applications": nil, "Steps": nil, "Milestones": nil, "Selected": "", "Templates": nil})
	body := w.Body.String()
	if got := panelOrder(body); got != "actions apply applied messages" {
		t.Fatalf("matter with no workflow drew %q", got)
	}
	msgs := panelHTML(body, "messages")
	if !strings.Contains(msgs, `name="past" value="applied"`) || strings.Contains(msgs, `value="steps"`) {
		t.Errorf("Messages moves up past a panel that isn't drawn")
	}
	if strings.Contains(panelHTML(body, "applied"), `name="past" value="milestones"`) {
		t.Errorf("Applied workflows moves down past Milestones, which isn't drawn")
	}

	quick := conditionalCore(t, layoutQuick, "find", "matters", "task")
	s = New(Config{Core: quick.URL, Token: testModuleToken})
	r = httptest.NewRequest(http.MethodGet, "/quick/task?matter_id=m1&edit=1&context="+testContextToken, nil)
	w = httptest.NewRecorder()
	s.screen(w, r, v, "quick", layoutQuick, "New task", nil, map[string]any{"Matters": nil, "Users": nil, "Q": "", "MatterID": "m1"})
	body = w.Body.String()
	task := panelHTML(body, "task")
	if got := panelOrder(body); got != "task" || strings.Contains(task, `value="up"`) || strings.Contains(task, `value="down"`) || !strings.Contains(task, `value="hide"`) {
		t.Errorf("quick-create with a matter drew %q and move buttons past hidden-from-view panels", got)
	}
}

// With every panel moved to the side, the panels still sit in the side column.
func TestLayoutSideOnly(t *testing.T) {
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"page":"m.workflows.templates","panels":[{"id":"filters","title":"Filters","side":true},{"id":"list","title":"List","side":true}]}`))
	}))
	defer core.Close()
	body := drawTemplates(t, New(Config{Core: core.URL, Token: testModuleToken}), "")
	main, side, ok := strings.Cut(body, `<div class="matter-side">`)
	if !ok || !strings.Contains(main, `<div class="matter-main"></div>`) || panelOrder(side) != "filters list" {
		t.Errorf("side-only screen lost its columns")
	}
}

// The failed-runs panel names how many recent runs it checked, since the run list is
// one page (runs_page_limit) and older failures may not be on it.
func TestRunsPanelEmptyStateNamesWhatItChecked(t *testing.T) {
	draw := func(runs []Run) string {
		t.Helper()
		var b strings.Builder
		if err := pages.ExecuteTemplate(&b, "tasks.runs", struct{ Data map[string]any }{map[string]any{"Runs": runs}}); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	if got := draw(nil); !strings.Contains(got, "No workflow runs yet.") {
		t.Fatalf("no runs: %q", got)
	}
	ok := []Run{{Result: "ok", EventAction: "matter.created"}, {Result: "skipped", EventAction: "matter.updated"}}
	if got := draw(ok); !strings.Contains(got, "No failed runs among the newest 2 workflow runs.") || strings.Contains(got, "No workflow runs yet") {
		t.Fatalf("runs with no failure: %q", got)
	}
	if got := draw(append(ok, Run{Result: "failed", EventAction: "matter.closed", ErrorMessage: "no template"})); strings.Contains(got, "data-runs-empty") || !strings.Contains(got, "no template") {
		t.Fatalf("a failed run: %q", got)
	}
}

// pathOnly is a redirect address without its query, for failure messages: the query
// carries the context token.
func pathOnly(loc string) string {
	path, _, _ := strings.Cut(loc, "?")
	return path
}
