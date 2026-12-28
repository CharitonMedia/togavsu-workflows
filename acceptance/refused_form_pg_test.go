package acceptance

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	workflows "github.com/CharitonMedia/togavsu-workflows"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// A form a person posts from a page is never answered with JSON. A refusal they can
// fix goes back to the page with its message; an agent's JSON post still gets JSON.
func TestRefusedFormShowsTheMessageOnThePage(t *testing.T) {
	k := installed(t)
	w := k.world()
	u := k.As(coretest.Attorney)
	const msg = "title, matter_id and assignee_user_id are required"
	fields := url.Values{
		"context": {k.ctx(coretest.Attorney, w.Matter)}, "csrf": {k.frameCSRF(u)},
		"_return": {"/matter/add-task?matter_id=" + w.Matter}, "matter_id": {w.Matter},
	}
	r := u.Do(http.MethodPost, workflows.Prefix+"/api/tasks", fields, "X-CSRF-Token", "")
	if r.Code != http.StatusSeeOther || strings.Contains(r.Body, `"message"`) {
		t.Fatalf("refused form: %d %s", r.Code, r.Body)
	}
	back, err := url.Parse(r.Loc)
	if err != nil || back.Path != workflows.Prefix+"/matter/add-task" || back.Query().Get("error") != msg || back.Query().Get("matter_id") != w.Matter {
		t.Fatalf("refused form goes to %q", r.Loc)
	}
	page := k.want(u.Do(http.MethodGet, r.Loc, nil), http.StatusOK).Body
	if want := `<p class="error" role="alert">` + msg + `</p>`; !strings.Contains(page, want) || !strings.Contains(page, "Save task") {
		t.Fatalf("the page lacks %s:\n%s", want, page)
	}

	// A record the person can't reach: a page, not JSON, and no way back to a form.
	fields.Set("_return", "/matter?matter_id="+w.Matter)
	gone := u.Do(http.MethodPost, workflows.Prefix+"/api/message-drafts/00000000-0000-4000-8000-000000000000/send", fields, "X-CSRF-Token", "")
	if gone.Code != http.StatusNotFound || !strings.Contains(gone.Body, "<h1>Not found</h1>") || strings.Contains(gone.Body, `"code"`) {
		t.Fatalf("missing record from a form: %d %s", gone.Code, gone.Body)
	}

	// The same refusal to an agent's JSON post is unchanged.
	api := k.do(coretest.Attorney, http.MethodPost, "/api/tasks", w.Matter, map[string]any{"matter_id": w.Matter})
	if api.Code != http.StatusUnprocessableEntity || api.JSON["message"] != msg {
		t.Fatalf("JSON post: %d %s", api.Code, api.Body)
	}
}

func TestTaskFormsConfirmSavedTaskForAnotherAssignee(t *testing.T) {
	k := installed(t)
	w := k.world()
	u := k.As(coretest.Attorney)
	for _, back := range []string{"/matter?matter_id=" + w.Matter, "/tasks"} {
		fields := url.Values{"context": {k.ctx(coretest.Attorney, w.Matter)}, "csrf": {k.frameCSRF(u)}, "_return": {back}, "matter_id": {w.Matter}, "title": {"Review Sample exhibits"}, "assignee_user_id": {k.Staff.ID}, "due_on": {"2026-11-19"}}
		r := k.want(u.Do(http.MethodPost, workflows.Prefix+"/api/tasks", fields, "X-CSRF-Token", ""), http.StatusSeeOther)
		loc, err := url.Parse(r.Loc)
		if err != nil || loc.Path != workflows.Prefix+"/tasks" || loc.Query().Get("task_id") == "" || loc.Query().Get("context") != fields.Get("context") {
			t.Fatalf("unexpected confirmation location: %s", r.Loc)
		}
		page := k.want(u.Do(http.MethodGet, r.Loc, nil), http.StatusOK).Body
		if !strings.Contains(page, "Task saved.") || !strings.Contains(page, "Review Sample exhibits") || !strings.Contains(page, "/tasks/"+loc.Query().Get("task_id")+"/comments") {
			t.Fatalf("no saved task confirmation: %s", page)
		}
	}
}
