package acceptance

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// MOD-WFL-07 Every firm user sees every matter's tasks on the tasks tab, widget and
// search; a client sees no task on a matter that isn't theirs.
func TestMODWFL07FirmUsersSeeEveryMattersTasks(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	w := k.world()

	sampleTitle := "Sample v. Placeholder firm task"
	openTitle := "Open Estate task"

	// Task on the synthetic matter (attorney creates).
	sampleTask := k.createTask(coretest.Attorney, w.Matter, sampleTitle, k.Attorney.ID, time.Now().UTC().Format(time.DateOnly))
	if sampleTask.ID == "" {
		t.Fatal("empty task id")
	}

	// Task on the open matter (coretest.Open).
	_ = k.createTask(coretest.Attorney, k.Open, openTitle, k.Staff.ID, time.Now().UTC().Format(time.DateOnly))

	tm := k.createTemplate(coretest.Admin, "Firm workflow")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Firm workflow task", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)

	// Staff, attorney and admin see both matters' tasks on every surface.
	for _, who := range []string{coretest.Staff, coretest.Attorney, coretest.Admin} {
		tasks := k.listTasks(who, "")
		if !tasksMention(tasks, w.Matter, sampleTitle) || !tasksMention(tasks, k.Open, openTitle) {
			t.Fatalf("%s tasks API missing a firm task: %+v", who, tasks)
		}
		tab := k.want(k.do(who, "GET", "/tasks?scope=team", "", nil), http.StatusOK)
		if !strings.Contains(tab.Body, sampleTitle) || !strings.Contains(tab.Body, openTitle) {
			t.Fatalf("%s tasks tab missing a firm task:\n%s", who, tab.Body)
		}
		if !tasksMention(k.searchTasks(who, "Sample"), w.Matter, sampleTitle) {
			t.Fatalf("%s search missing the firm task", who)
		}
		searchPage := k.want(k.do(who, "GET", "/search?q=Sample", "", nil), http.StatusOK)
		if !strings.Contains(searchPage.Body, sampleTitle) {
			t.Fatalf("%s search page missing the firm task:\n%s", who, searchPage.Body)
		}
		if r := k.do(who, "GET", "/api/tasks/"+sampleTask.ID, k.Open, nil); r.Code != http.StatusOK {
			t.Fatalf("%s get task %d, want 200: %s", who, r.Code, r.Body)
		}
		if r := k.do(who, "GET", "/api/applications/"+app.ID+"/steps", k.Open, nil); r.Code != http.StatusOK {
			t.Fatalf("%s list steps %d, want 200: %s", who, r.Code, r.Body)
		}
	}
	if r := k.Staff.Do("GET", "/modules/workflows/tabs/matter-workflow?matter_id="+w.Matter, nil); r.Code != http.StatusOK {
		t.Fatalf("staff matter workflow tab %d, want 200: %s", r.Code, r.Body)
	}
	// The widget lists the viewer's tasks: the attorney's task on the synthetic matter.
	if !tasksMention(k.widgetTasks(coretest.Attorney), w.Matter, sampleTitle) {
		t.Fatal("attorney widget missing the task")
	}
	widgetPage := k.want(k.do(coretest.Attorney, "GET", "/widget/my-tasks", "", nil), http.StatusOK)
	if !strings.Contains(widgetPage.Body, sampleTitle) {
		t.Fatalf("attorney widget page missing the task:\n%s", widgetPage.Body)
	}

	// A client signed in on the open matter can't read a task or steps on another matter.
	tok := k.ctx(coretest.ClientRole, k.Open)
	if tok == "" {
		t.Fatal("core issued the client no context token")
	}
	u := k.As(coretest.ClientRole)
	if r := k.doTok(u, tok, "GET", "/api/tasks/"+sampleTask.ID, nil); r.Code != http.StatusNotFound {
		t.Fatalf("client get task %d, want 404", r.Code)
	}
	if r := k.doTok(u, tok, "GET", "/api/applications/"+app.ID+"/steps", nil); r.Code != http.StatusNotFound {
		t.Fatalf("client list steps %d, want 404", r.Code)
	}
}

// Staff create a task on any matter.
func TestMODWFL07StaffCreateOnAnyMatter(t *testing.T) {
	k := installed(t)
	w := k.world()
	r := k.do(coretest.Staff, "POST", "/api/tasks", w.Matter, map[string]any{
		"matter_id": w.Matter, "title": "Staff task", "assignee_user_id": k.Staff.ID,
	})
	if r.Code >= 400 {
		t.Fatalf("staff could not create a task: %d %s", r.Code, r.Body)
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
