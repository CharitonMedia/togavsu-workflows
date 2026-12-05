package acceptance

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// MOD-WFL-07 A walled matter's tasks never show to a user outside the wall, on the
// tasks tab, widget or search.
func TestMODWFL07WalledMatterTasksHidden(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	w := k.world()

	// Wall the synthetic matter to the attorney only; staff (and admin) are outside.
	k.Wall(w.Matter, k.Attorney)

	secretTitle := "Walled Sample v. Placeholder task"
	openTitle := "Open Estate task"

	// Task on the walled matter (attorney creates).
	walledTask := k.createTask(coretest.Attorney, w.Matter, secretTitle, k.Attorney.ID, time.Now().UTC().Format(time.DateOnly))
	if walledTask.ID == "" {
		t.Fatal("empty walled task id")
	}

	// Task on an open matter staff can see (coretest.Open).
	_ = k.createTask(coretest.Attorney, k.Open, openTitle, k.Staff.ID, time.Now().UTC().Format(time.DateOnly))

	tm := k.createTemplate(coretest.Admin, "Walled workflow")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Walled workflow task", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)

	// Staff: tasks tab / API must omit the walled matter's task and keep the open one.
	staffTasks := k.listTasks(coretest.Staff, "")
	if tasksMention(staffTasks, w.Matter, secretTitle) {
		t.Fatalf("staff tasks API leaked walled matter: %+v", staffTasks)
	}
	if !tasksMention(staffTasks, k.Open, openTitle) {
		t.Fatalf("staff tasks API missing open matter task: %+v", staffTasks)
	}

	tab := k.want(k.do(coretest.Staff, "GET", "/tasks", "", nil), http.StatusOK)
	if strings.Contains(tab.Body, secretTitle) || strings.Contains(tab.Body, w.Matter) {
		t.Fatalf("staff tasks tab leaked walled matter:\n%s", tab.Body)
	}
	if !strings.Contains(tab.Body, openTitle) {
		t.Fatalf("staff tasks tab missing open task:\n%s", tab.Body)
	}

	// Widget.
	widgetAPI := k.widgetTasks(coretest.Staff)
	if tasksMention(widgetAPI, w.Matter, secretTitle) {
		t.Fatalf("staff widget API leaked walled matter: %+v", widgetAPI)
	}
	widgetPage := k.want(k.do(coretest.Staff, "GET", "/widget/my-tasks", "", nil), http.StatusOK)
	if strings.Contains(widgetPage.Body, secretTitle) {
		t.Fatalf("staff widget page leaked walled matter:\n%s", widgetPage.Body)
	}

	// Search.
	searchAPI := k.searchTasks(coretest.Staff, "Walled")
	if tasksMention(searchAPI, w.Matter, secretTitle) {
		t.Fatalf("staff search API leaked walled matter: %+v", searchAPI)
	}
	searchPage := k.want(k.do(coretest.Staff, "GET", "/search?q=Walled", "", nil), http.StatusOK)
	if strings.Contains(searchPage.Body, secretTitle) {
		t.Fatalf("staff search page leaked walled matter:\n%s", searchPage.Body)
	}

	// Get-by-id, steps and milestones for staff are not_found (context on an open matter).
	if r := k.do(coretest.Staff, "GET", "/api/tasks/"+walledTask.ID, k.Open, nil); r.Code != http.StatusNotFound {
		t.Fatalf("staff get task %d, want 404: %s", r.Code, r.Body)
	}
	if r := k.do(coretest.Staff, "GET", "/api/applications/"+app.ID+"/steps", k.Open, nil); r.Code != http.StatusNotFound {
		t.Fatalf("staff list steps %d, want 404: %s", r.Code, r.Body)
	}
	if r := k.do(coretest.Staff, "GET", "/api/applications/"+app.ID+"/milestones", k.Open, nil); r.Code != http.StatusNotFound {
		t.Fatalf("staff list milestones %d, want 404: %s", r.Code, r.Body)
	}
	if r := k.do(coretest.Staff, "GET", "/api/runs", "", nil); r.Code == http.StatusOK {
		var out listResp[map[string]any]
		_ = json.Unmarshal([]byte(r.Body), &out)
		for _, row := range out.Data {
			if mid, _ := row["matter_id"].(string); mid == w.Matter {
				t.Fatalf("staff runs leaked walled matter: %+v", row)
			}
			if aid, _ := row["application_id"].(string); aid == app.ID {
				t.Fatalf("staff runs leaked walled application: %+v", row)
			}
		}
	}

	// Accountant (and client when the core issues a context token): wall refusals on get-by-id.
	for _, who := range []string{coretest.Accountant, coretest.ClientRole} {
		matter := ""
		if who == coretest.ClientRole {
			matter = k.Open
		}
		tok := k.ctx(who, matter)
		if tok == "" {
			t.Fatalf("core issued %s no context token", who)
		}
		u := k.As(who)
		if r := k.doTok(u, tok, "GET", "/api/tasks/"+walledTask.ID, nil); r.Code != http.StatusNotFound {
			t.Fatalf("%s get task %d, want 404", who, r.Code)
		}
		if r := k.doTok(u, tok, "GET", "/api/applications/"+app.ID+"/steps", nil); r.Code != http.StatusNotFound {
			t.Fatalf("%s list steps %d, want 404", who, r.Code)
		}
	}

	// Attorney inside the wall still sees it on all three surfaces.
	if !tasksMention(k.listTasks(coretest.Attorney, ""), w.Matter, secretTitle) {
		t.Fatal("attorney tasks API missing walled task")
	}
	attTab := k.want(k.do(coretest.Attorney, "GET", "/tasks", "", nil), http.StatusOK)
	if !strings.Contains(attTab.Body, secretTitle) {
		t.Fatalf("attorney tasks tab missing walled task:\n%s", attTab.Body)
	}
	if !tasksMention(k.widgetTasks(coretest.Attorney), w.Matter, secretTitle) {
		t.Fatal("attorney widget missing walled task")
	}
	if !tasksMention(k.searchTasks(coretest.Attorney, "Walled"), w.Matter, secretTitle) {
		t.Fatal("attorney search missing walled task")
	}

	// Matter Workflow tab for staff on the walled matter is not_found.
	if r := k.Staff.Do("GET", "/modules/workflows/tabs/matter-workflow?matter_id="+w.Matter, nil); r.Code != http.StatusNotFound {
		t.Fatalf("staff matter workflow tab %d, want 404: %s", r.Code, r.Body)
	}
	// Staff may get no context token for a walled matter; when they do, module paths stay 404.
	if tok := k.ctx(coretest.Staff, w.Matter); tok != "" {
		if r := k.doTok(k.Staff, tok, "GET", "/matter?matter_id="+w.Matter, nil); r.Code != http.StatusNotFound {
			t.Fatalf("staff matter page with context %d, want 404", r.Code)
		}
		if r := k.doTok(k.Staff, tok, "GET", "/api/tasks?matter_id="+w.Matter, nil); r.Code != http.StatusNotFound && tasksMention(decodeTasks(t, r), w.Matter, secretTitle) {
			t.Fatalf("staff filtered tasks leaked wall: %d %s", r.Code, r.Body)
		}
	}
	// Firm-wide staff context still must not leak the walled task via matter_id filter.
	if tok := k.ctx(coretest.Staff, ""); tok == "" {
		t.Fatal("staff firm context token missing")
	} else if r := k.doTok(k.Staff, tok, "GET", "/api/tasks?matter_id="+w.Matter, nil); r.Code != http.StatusNotFound && tasksMention(decodeTasks(t, r), w.Matter, secretTitle) {
		t.Fatalf("staff firm context leaked walled tasks: %d %s", r.Code, r.Body)
	}
}

// Failure: staff cannot create a task on a walled matter.
func TestMODWFL07StaffCannotCreateOnWalled(t *testing.T) {
	k := installed(t)
	w := k.world()
	k.Wall(w.Matter, k.Attorney)
	r := k.do(coretest.Staff, "POST", "/api/tasks", w.Matter, map[string]any{
		"matter_id": w.Matter, "title": "Should fail", "assignee_user_id": k.Staff.ID,
	})
	if r.Code < 400 {
		t.Fatalf("staff created task on walled matter: %d %s", r.Code, r.Body)
	}
}

// Failure: missing context token is refused.
func TestMODWFL07MissingContextTokenFails(t *testing.T) {
	k := installed(t)
	r := k.As(coretest.Attorney).Do("GET", "/m/workflows/api/tasks", nil)
	if r.Code != http.StatusUnauthorized && r.Code != http.StatusNotFound {
		t.Fatalf("missing context status %d, want 401 or 404: %s", r.Code, r.Body)
	}
}

func decodeTasks(t *testing.T, r coretest.Resp) []taskRec {
	t.Helper()
	if r.Code != http.StatusOK {
		return nil
	}
	var out listResp[taskRec]
	if err := json.Unmarshal([]byte(r.Body), &out); err != nil {
		t.Fatalf("tasks json: %v", err)
	}
	return out.Data
}
