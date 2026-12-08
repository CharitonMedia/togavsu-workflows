package acceptance

import (
	"net/http"
	"testing"
	"time"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// firmToday is today in the fixture firm's time zone (world sets America/Chicago).
func firmToday(t *testing.T) time.Time {
	t.Helper()
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(loc)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

func milestoneOn(ms []milestoneRec, key string) string {
	for _, m := range ms {
		if m.Key == key {
			return m.OccursOn
		}
	}
	return ""
}

// Spec 12.4: a milestone's date is set by hand or by a step completing, and moving it
// moves the open steps that hang on it. A task step done sets its milestone to the
// firm's today; the open deadline and task on that milestone follow, in the core too.
func TestStepCompletingSetsItsMilestone(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	w := k.worldOpened("2026-03-02")

	tm := k.createTemplate(coretest.Admin, "Petition")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addMilestone(coretest.Admin, tm.ID, "petition_filed", "Petition filed", 1)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "File the petition", "milestone_key": "matter_opened",
		"offset_days": 1, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"sets_milestone_key": "petition_filed", "position": 0,
	})
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "deadline", "title": "Answer due", "milestone_key": "petition_filed",
		"offset_days": 30, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 1,
	})
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Serve the petition", "milestone_key": "petition_filed",
		"offset_days": 2, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 2,
	})
	// The filing date is estimated by hand at apply time.
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID, map[string]string{"petition_filed": "2026-03-20"})
	steps := k.applicationSteps(coretest.Attorney, w.Matter, app.ID)
	file, answer, serve := stepByTitle(steps, "File the petition"), stepByTitle(steps, "Answer due"), stepByTitle(steps, "Serve the petition")
	if answer.DeadlineID == "" || answer.DueOn != "2026-04-19" || serve.DueOn != "2026-03-22" {
		t.Fatalf("applied steps: %+v", steps)
	}

	k.markAppliedStepDone(coretest.Attorney, w.Matter, file)

	today := firmToday(t)
	if got := milestoneOn(k.applicationMilestones(coretest.Attorney, w.Matter, app.ID), "petition_filed"); got != today.Format(time.DateOnly) {
		t.Fatalf("petition_filed = %q, want the firm's today %s", got, today.Format(time.DateOnly))
	}
	after := k.applicationSteps(coretest.Attorney, w.Matter, app.ID)
	wantAnswer := today.AddDate(0, 0, 30).Format(time.DateOnly)
	if got := stepByTitle(after, "Answer due").DueOn; got != wantAnswer {
		t.Fatalf("answer step due %q, want %s", got, wantAnswer)
	}
	if got := k.coreDeadlineDue(coretest.Attorney, answer.DeadlineID); got != wantAnswer {
		t.Fatalf("core deadline due %q, want %s", got, wantAnswer)
	}
	if got := stepByTitle(after, "Serve the petition").DueOn; got != today.AddDate(0, 0, 2).Format(time.DateOnly) {
		t.Fatalf("serve step due %q", got)
	}
	// The done step itself keeps its date.
	if got := stepByTitle(after, "File the petition"); got.Status != "done" || got.DueOn != "2026-03-03" {
		t.Fatalf("done step: %+v", got)
	}
}

// A deadline step completed in the core (deadline.updated to done) sets its milestone
// once, from the background, even when the event arrives twice.
func TestDeadlineDoneSetsItsMilestoneOnce(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	w := k.worldOpened("2026-03-02")

	tm := k.createTemplate(coretest.Admin, "Hearing")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addMilestone(coretest.Admin, tm.ID, "hearing", "Hearing", 1)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "deadline", "title": "Request a hearing", "milestone_key": "matter_opened",
		"offset_days": 1, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"sets_milestone_key": "hearing", "position": 0,
	})
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Prepare exhibits", "milestone_key": "hearing",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 1,
	})
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	dl := stepByTitle(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "Request a hearing")
	if dl.DeadlineID == "" {
		t.Fatalf("no deadline: %+v", dl)
	}
	if got := milestoneOn(k.applicationMilestones(coretest.Attorney, w.Matter, app.ID), "hearing"); got != "" {
		t.Fatalf("hearing set before the step completed: %q", got)
	}
	k.Attorney.Must(http.StatusOK, "PATCH", "/api/v1/deadlines/"+dl.DeadlineID, map[string]string{"status": "done"})
	payload := eventPayload("deadline-sets-hearing", "deadline.updated", dl.DeadlineID, w.Matter)
	for delivery := 0; delivery < 2; delivery++ {
		if code := k.postEvent(payload); code != http.StatusOK {
			t.Fatalf("delivery %d status %d", delivery, code)
		}
	}
	today := firmToday(t).Format(time.DateOnly)
	if got := milestoneOn(k.applicationMilestones(coretest.Attorney, w.Matter, app.ID), "hearing"); got != today {
		t.Fatalf("hearing = %q, want %s", got, today)
	}
	if got := stepByTitle(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "Prepare exhibits").DueOn; got != today {
		t.Fatalf("exhibits due %q, want %s", got, today)
	}
	if n := k.moduleCount(`SELECT count(*) FROM applied_steps WHERE id=$1 AND milestone_set_on IS NOT NULL`, dl.ID); n != 1 {
		t.Fatal("the deadline step's milestone was not recorded as set")
	}
}

func TestSetsMilestoneKeyIsValidated(t *testing.T) {
	k := installed(t)
	tm := k.createTemplate(coretest.Admin, "Bad key")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	r := k.do(coretest.Admin, "POST", "/api/templates/"+tm.ID+"/steps", "", map[string]any{
		"kind": "task", "title": "Bad", "milestone_key": "matter_opened", "offset_days": 0,
		"assignee_rule": "responsible_attorney", "sets_milestone_key": "Petition Filed", "position": 0,
	})
	if r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad sets_milestone_key: status %d, want 422", r.Code)
	}
}

// Spec 12.6: the module writes task.created. A task added by hand is on the matter
// timeline like one a workflow step adds, and task.done follows it.
func TestManualTaskWritesTimelineEvents(t *testing.T) {
	k := installed(t)
	w := k.world()
	task := k.createTask(coretest.Attorney, w.Matter, "Call Avery Sample", k.Attorney.ID, "")
	k.patchTask(coretest.Attorney, w.Matter, task.ID, map[string]any{"status": "done"})
	var page struct {
		Data []struct {
			Action   string `json:"action"`
			RecordID string `json:"record_id"`
		} `json:"data"`
	}
	if r := k.coreJSON(coretest.Admin, "/api/v1/events?limit=100&matter_id="+w.Matter, &page); r.Code != http.StatusOK {
		t.Fatalf("timeline: %d %s", r.Code, r.Body)
	}
	seen := map[string]bool{}
	for _, e := range page.Data {
		if e.RecordID == task.ID {
			seen[e.Action] = true
		}
	}
	if !seen["task.created"] || !seen["task.done"] {
		t.Fatalf("timeline events for the task: %v", seen)
	}
}
