package acceptance

import (
	"encoding/json"
	"html"
	"net/http"
	"strings"
	"testing"

	workflows "github.com/CharitonMedia/togavsu-workflows"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// E08 constrains who may hold a workflow assignment to the eligible internal roles
// (admin, attorney, staff) and explains a step that waits on what the firm must still
// supply (a missing assignee, an undated milestone) in the API, the persisted run and
// step state, and the matter page. These tests pin the one rule the pickers, the
// template endpoints, createTask and trigger execution share, and the waiting
// explanations. Synthetic data only: the batch 1 fixture firm and matter.

// taskRow reads a firm task's assignee and due date straight from the module schema.
func (k *kit) taskRow(matter, title string) (assignee, due string) {
	k.t.Helper()
	if err := k.ModuleDB(workflows.ID).QueryRow(
		`SELECT assignee_user_id, COALESCE(due_on::text, '') FROM firm_tasks WHERE matter_id = $1 AND title = $2`,
		matter, title,
	).Scan(&assignee, &due); err != nil {
		k.t.Fatalf("firm_task %q: %v", title, err)
	}
	return assignee, due
}

// A staffed matter and a dated milestone: the matter.created trigger delivers the task
// once even when the event arrives twice, owned by the responsible attorney, due two
// business days after the Monday the matter opened.
func TestE08TriggerTwiceOneTaskTwoBusinessDays(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	k.setModuleSetting("business_weekdays", "1,2,3,4,5")

	const opened = "2026-03-02" // Monday
	tm := k.createTemplate(coretest.Admin, "E08 intake")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "E08 intake task", "milestone_key": "matter_opened",
		"offset_days": 2, "offset_unit": "business", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	k.addTrigger(coretest.Admin, tm.ID, map[string]any{
		"event_action": "matter.created", "practice_area_id": k.PracticeArea,
		"mode": "apply_workflow", "active": true,
	})

	w := k.worldOpened(opened)
	if sent := k.DeliverEvents(); sent == 0 {
		t.Fatal("core delivered no matter.created event")
	}

	var appID string
	if err := k.ModuleDB(workflows.ID).QueryRow(
		`SELECT id FROM applications WHERE matter_id = $1 AND trigger_id IS NOT NULL`, w.Matter,
	).Scan(&appID); err != nil {
		t.Fatalf("no triggered application: %v", err)
	}
	task := stepByTitle(k.applicationSteps(coretest.Admin, w.Matter, appID), "E08 intake task")
	if task.ID == "" {
		t.Fatal("missing task step")
	}
	if task.DueOn != "2026-03-04" {
		t.Errorf("step due %q, want 2026-03-04 (Monday + 2 business days)", task.DueOn)
	}
	if task.TaskID == "" {
		t.Fatal("task step made no task")
	}
	assignee, due := k.taskRow(w.Matter, "E08 intake task")
	if assignee != k.Attorney.ID {
		t.Errorf("assignee %q, want the responsible attorney %q", assignee, k.Attorney.ID)
	}
	if due != "2026-03-04" {
		t.Errorf("task due %q, want 2026-03-04", due)
	}

	// Deliver the same event again: idempotent, still one task and one application.
	var eventID string
	if err := k.ModuleDB(workflows.ID).QueryRow(
		`SELECT event_id FROM received_events WHERE action = 'matter.created' AND (record_id = $1 OR matter_id = $1) ORDER BY received_at DESC LIMIT 1`,
		w.Matter,
	).Scan(&eventID); err != nil || eventID == "" {
		_ = k.ModuleDB(workflows.ID).QueryRow(
			`SELECT event_id FROM runs WHERE matter_id = $1 AND trigger_id IS NOT NULL ORDER BY started_at DESC LIMIT 1`,
			w.Matter,
		).Scan(&eventID)
	}
	if eventID == "" {
		t.Fatal("no event_id recorded for the trigger run")
	}
	payload, _ := json.Marshal(map[string]any{
		"id": eventID, "action": "matter.created", "record_type": "matter",
		"record_id": w.Matter, "matter_id": w.Matter,
	})
	if st := k.postEvent(string(payload)); st != http.StatusOK {
		t.Fatalf("repeat event status %d", st)
	}
	if n := k.moduleCount(`SELECT count(*) FROM firm_tasks WHERE matter_id = $1`, w.Matter); n != 1 {
		t.Fatalf("duplicate delivery made %d tasks, want 1", n)
	}
	if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id = $1`, w.Matter); n != 1 {
		t.Fatalf("duplicate delivery made %d applications, want 1", n)
	}
}

// A task step timed from a milestone the firm has not dated yet waits with an
// explanation instead of making an undated record; the matter page shows the note and a
// Retry button, and dating the milestone then retrying makes the task.
func TestE08UndatedMilestoneWaitsAndRetry(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	w := k.world()
	tm := k.createTemplate(coretest.Admin, "E08 undated")
	k.addMilestone(coretest.Admin, tm.ID, "petition_filed", "Petition filed", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "E08 file petition", "milestone_key": "petition_filed",
		"offset_days": 1, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	st := stepByTitle(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "E08 file petition")
	if st.Status != "open" || st.TaskID != "" {
		t.Fatalf("waiting step should stay open with no task: %+v", st)
	}
	const wantNote = `milestone "petition_filed" has no date yet`
	if st.ErrorMessage != wantNote {
		t.Errorf("wait note %q, want %q", st.ErrorMessage, wantNote)
	}

	// The matter page explains the wait (muted) and offers Retry.
	page := k.matterPage(coretest.Attorney, w.Matter)
	if !strings.Contains(page, "has no date yet") || !strings.Contains(page, "<button>Retry</button>") {
		t.Fatalf("matter page lacks the wait note or Retry:\n%s", page)
	}

	// Dating the milestone and pressing Retry makes the task, timed from the new date.
	k.moveMilestone(coretest.Attorney, w.Matter, app.ID, "petition_filed", "2026-03-02")
	k.want(k.retry(coretest.Attorney, w.Matter, st.ID, nil), http.StatusOK)
	after := stepByTitle(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "E08 file petition")
	if after.TaskID == "" || after.ErrorMessage != "" {
		t.Fatalf("retried step: %+v", after)
	}
	if after.DueOn != "2026-03-03" {
		t.Errorf("retried due %q, want 2026-03-03", after.DueOn)
	}
}

// A matter with no responsible attorney: the responsible_attorney step waits with an
// explanation; naming one and retrying makes the task for them.
func TestE08MissingAttorneyWaitsAndRetry(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	matter := k.id(k.Admin.Must(http.StatusCreated, "POST", "/api/v1/matters", map[string]any{
		"name": "E08 No Attorney Matter", "practice_area_id": k.PracticeArea,
		"billing_type": "hourly", "opened_on": "2026-03-02",
	}))
	tm := k.createTemplate(coretest.Admin, "E08 attorney")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "E08 attorney task", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	app := k.applyWorkflow(coretest.Admin, matter, tm.ID)
	st := stepByTitle(k.applicationSteps(coretest.Admin, matter, app.ID), "E08 attorney task")
	if st.Status != "open" || st.TaskID != "" || st.ErrorMessage != "matter has no responsible attorney" {
		t.Fatalf("waiting step: %+v", st)
	}

	k.Admin.Must(http.StatusOK, "PATCH", "/api/v1/matters/"+matter, map[string]any{
		"responsible_attorney_user_id": k.Attorney.ID,
	})
	k.want(k.retry(coretest.Admin, matter, st.ID, nil), http.StatusOK)
	assignee, _ := k.taskRow(matter, "E08 attorney task")
	if assignee != k.Attorney.ID {
		t.Fatalf("assignee %q, want the responsible attorney %q", assignee, k.Attorney.ID)
	}
}

// A matter with no assigned staff: the paralegal step waits with an explanation;
// assigning staff and retrying makes the task for them.
func TestE08NoStaffParalegalWaitsAndRetry(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	w := k.world() // the fixture matter has a responsible attorney but no assigned staff
	tm := k.createTemplate(coretest.Admin, "E08 paralegal")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "E08 paralegal task", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "paralegal",
		"position": 0,
	})
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	st := stepByTitle(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "E08 paralegal task")
	if st.Status != "open" || st.TaskID != "" || st.ErrorMessage != "matter has no assigned staff for paralegal" {
		t.Fatalf("waiting step: %+v", st)
	}

	k.Admin.Must(http.StatusOK, "PATCH", "/api/v1/matters/"+w.Matter, map[string]any{
		"assigned_staff_user_ids": []string{k.Staff.ID},
	})
	k.want(k.retry(coretest.Attorney, w.Matter, st.ID, nil), http.StatusOK)
	assignee, _ := k.taskRow(w.Matter, "E08 paralegal task")
	if assignee != k.Staff.ID {
		t.Fatalf("assignee %q, want the assigned staff %q", assignee, k.Staff.ID)
	}
}

// A trigger whose step waits keeps the run 'applied' (a waiting step does not fail the
// run) and carries the joined explanation in the run's persisted error_message.
func TestE08WaitingRunCarriesExplanation(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	tm := k.createTemplate(coretest.Admin, "E08 run note")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "E08 noted task", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	k.addTrigger(coretest.Admin, tm.ID, map[string]any{
		"event_action": "matter.created", "practice_area_id": k.PracticeArea,
		"mode": "apply_workflow", "active": true,
	})
	matter := k.id(k.Admin.Must(http.StatusCreated, "POST", "/api/v1/matters", map[string]any{
		"name": "E08 No Attorney Run", "practice_area_id": k.PracticeArea,
		"billing_type": "hourly", "opened_on": "2026-03-02",
	}))
	k.DeliverEvents()

	var result, msg string
	if err := k.ModuleDB(workflows.ID).QueryRow(
		`SELECT result, error_message FROM runs WHERE matter_id = $1 ORDER BY started_at DESC LIMIT 1`, matter,
	).Scan(&result, &msg); err != nil {
		t.Fatalf("no run recorded: %v", err)
	}
	if result != "applied" {
		t.Errorf("run result %q, want applied (a waiting step does not fail the run)", result)
	}
	if !strings.Contains(msg, "matter has no responsible attorney") {
		t.Errorf("run error_message %q, want it to carry the waiting explanation", msg)
	}
}

// The server holds the same line as the picker: a template step, a reassignment and a
// task may not name a client or an accountant.
func TestE08IneligibleAssigneeRefused(t *testing.T) {
	k := installed(t)
	w := k.world()
	tm := k.createTemplate(coretest.Admin, "E08 refusal")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "E08 good step", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	stepID := k.currentVersionStepID(coretest.Admin, tm.ID)

	for _, u := range []*coretest.User{k.Client, k.Accountant} {
		r := k.do(coretest.Admin, "POST", "/api/templates/"+tm.ID+"/steps", "", map[string]any{
			"kind": "task", "title": "E08 bad assignee", "milestone_key": "matter_opened",
			"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "named_user",
			"assignee_user_id": u.ID, "position": 1,
		})
		if r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body, "is not an eligible assignee") {
			t.Fatalf("addStep %s: %d %s", u.Role, r.Code, r.Body)
		}
		// Reassigning the existing step to an ineligible user is refused the same way.
		r = k.do(coretest.Admin, "PATCH", "/api/templates/"+tm.ID+"/steps/"+stepID, "", map[string]any{
			"assignee_rule": "named_user", "assignee_user_id": u.ID,
		})
		if r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body, "is not an eligible assignee") {
			t.Fatalf("updateStep %s: %d %s", u.Role, r.Code, r.Body)
		}
		// A task may not be assigned to an ineligible user either.
		r = k.do(coretest.Attorney, "POST", "/api/tasks", w.Matter, map[string]any{
			"matter_id": w.Matter, "title": "E08 bad task", "assignee_user_id": u.ID,
		})
		if r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body, "is not an eligible assignee") {
			t.Fatalf("createTask %s: %d %s", u.Role, r.Code, r.Body)
		}
	}
}

// The assignment pickers list only the eligible internal roles: an attorney and staff
// appear, a client and an accountant do not, on both the matter and the quick page.
func TestE08PickerListsOnlyEligibleRoles(t *testing.T) {
	k := installed(t)
	w := k.world()
	for _, path := range []string{"/matter/add-task?matter_id=" + w.Matter, "/quick/task?matter_id=" + w.Matter} {
		page := k.want(k.do(coretest.Attorney, "GET", path, w.Matter, nil), http.StatusOK).Body
		for _, u := range []*coretest.User{k.Attorney, k.Staff} {
			if opt := `<option value="` + u.ID + `">` + html.EscapeString(u.Name) + `</option>`; !strings.Contains(page, opt) {
				t.Fatalf("%s lacks eligible %s:\n%s", path, opt, page)
			}
		}
		for _, u := range []*coretest.User{k.Client, k.Accountant} {
			if opt := `<option value="` + u.ID + `">`; strings.Contains(page, opt) {
				t.Fatalf("%s lists ineligible %s:\n%s", path, u.Role, page)
			}
		}
	}
}

// A task completed before a milestone date change is left alone: moving the milestone
// moves open steps only.
func TestE08CompletedTaskUnchangedOnDateChange(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	const opened = "2026-03-02" // Monday
	w := k.worldOpened(opened)
	tm := k.createTemplate(coretest.Admin, "E08 done stays")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "E08 done task", "milestone_key": "matter_opened",
		"offset_days": 2, "offset_unit": "business", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	st := stepByTitle(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "E08 done task")
	if st.DueOn != "2026-03-04" {
		t.Fatalf("initial due %q, want 2026-03-04", st.DueOn)
	}
	k.markAppliedStepDone(coretest.Attorney, w.Matter, st)

	k.moveMilestone(coretest.Attorney, w.Matter, app.ID, "matter_opened", "2026-03-16")
	after := stepByTitle(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "E08 done task")
	if after.DueOn != "2026-03-04" {
		t.Fatalf("done step due moved: %q, want 2026-03-04", after.DueOn)
	}
	if after.Status != "done" {
		t.Fatalf("done step status became %q", after.Status)
	}
	assignee, due := k.taskRow(w.Matter, "E08 done task")
	if due != "2026-03-04" || assignee != k.Attorney.ID {
		t.Fatalf("done firm task changed: assignee %q due %q", assignee, due)
	}
}
