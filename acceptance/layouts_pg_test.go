package acceptance

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

var layoutPanelRE = regexp.MustCompile(`data-panel="([a-z-]+)"`)

func layoutOrder(body string) string {
	var out []string
	for _, m := range layoutPanelRE.FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	return strings.Join(out, " ")
}

// Every Workflows staff screen is arranged per person through the core: staff arrange
// it like anyone else, one person's arrangement leaves another's alone, and agents read
// it with the core's layout endpoints.
func TestLayoutsStaffArrangeWorkflowScreens(t *testing.T) {
	k := installed(t)

	pages := k.want(k.Staff.Do(http.MethodGet, "/api/v1/layout-pages", nil), http.StatusOK).Body
	for _, id := range []string{"tasks", "matter", "templates", "template", "quick", "search"} {
		if !strings.Contains(pages, `"m.workflows.`+id+`"`) {
			t.Fatalf("layout pages lack m.workflows.%s", id)
		}
	}

	matter := k.want(k.do(coretest.Staff, http.MethodGet, "/matter?matter_id="+k.Open, k.Open, nil), http.StatusOK).Body
	if got := layoutOrder(matter); got != "actions apply applied messages" {
		t.Fatalf("matter panels %q", got)
	}
	tasks := k.want(k.do(coretest.Staff, http.MethodGet, "/tasks", "", nil), http.StatusOK).Body
	if got := layoutOrder(tasks); got != "filters list runs" || !strings.Contains(tasks, `id="page-setups"`) {
		t.Fatalf("tasks panels %q, setup bar %v", got, strings.Contains(tasks, `id="page-setups"`))
	}
	if edit := k.want(k.do(coretest.Staff, http.MethodGet, "/tasks?edit=1", "", nil), http.StatusOK).Body; !strings.Contains(edit, `action="/m/workflows/layout/panel"`) {
		t.Fatalf("Customize lacks panel buttons; drawn %q", layoutOrder(edit))
	}

	// Staff move the task list above the filters and hide failed runs. The form's
	// context token is the frame's, the same one the address carries.
	tok := k.ctx(coretest.Staff, "")
	for _, op := range []url.Values{
		{"panel": {"list"}, "op": {"up"}, "past": {"filters"}},
		{"panel": {"runs"}, "op": {"hide"}},
	} {
		op.Set("context", tok)
		op.Set("page", "tasks")
		op.Set("back", "/m/workflows/tasks")
		r := k.doTok(k.As(coretest.Staff), tok, http.MethodPost, "/layout/panel", op)
		if r.Code != http.StatusSeeOther && r.Code != http.StatusOK || strings.Contains(r.Body, "couldn") {
			t.Fatalf("layout change answered %d", r.Code)
		}
	}
	if got := layoutOrder(k.want(k.do(coretest.Staff, http.MethodGet, "/tasks", "", nil), http.StatusOK).Body); got != "list filters" {
		t.Fatalf("staff tasks after Customize %q", got)
	}
	if got := layoutOrder(k.want(k.do(coretest.Attorney, http.MethodGet, "/tasks", "", nil), http.StatusOK).Body); got != "filters list runs" {
		t.Fatalf("attorney tasks changed with the staff change %q", got)
	}
	var me struct {
		Widgets []struct {
			ID string `json:"widget_id"`
			Y  int    `json:"y"`
		} `json:"widgets"`
	}
	k.decode(k.want(k.Staff.Do(http.MethodGet, "/api/v1/me/layout?page=m.workflows.tasks", nil), http.StatusOK), &me)
	rows := map[string]int{}
	for _, w := range me.Widgets {
		rows[w.ID] = w.Y
	}
	if _, ok := rows["list"]; !ok || rows["list"] >= rows["filters"] {
		t.Fatalf("agent layout read disagrees with the screen: %+v", me)
	}
}
