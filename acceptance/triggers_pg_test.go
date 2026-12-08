package acceptance

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

func TestTriggerMatterUpdatedFieldValue(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	w := k.world()

	tm := k.createTemplate(coretest.Admin, "On status")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Status changed task", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	k.addTrigger(coretest.Admin, tm.ID, map[string]any{
		"event_action": "matter.updated", "field_path": "status", "field_value": "open",
		"mode": "apply_workflow", "active": true,
	})

	eventID := fmt.Sprintf("evt-mu-%d", time.Now().UnixNano())
	payload, _ := json.Marshal(map[string]any{
		"id": eventID, "action": "matter.updated", "record_type": "matter",
		"record_id": w.Matter, "matter_id": w.Matter,
	})
	if st := k.postEvent(string(payload)); st != http.StatusOK {
		t.Fatalf("matter.updated status %d", st)
	}
	if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id = $1 AND trigger_id IS NOT NULL`, w.Matter); n != 1 {
		t.Fatalf("%d applications, want 1", n)
	}
}

// A matter.updated trigger can name other matter fields, such as its court, not only
// its status.
func TestTriggerMatterUpdatedCourt(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	w := k.world()
	tm := k.createTemplate(coretest.Admin, "Trial prep")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Prepare trial notebook", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	k.addTrigger(coretest.Admin, tm.ID, map[string]any{
		"event_action": "matter.updated", "field_path": "court", "field_value": "Testcounty Circuit Court",
		"mode": "apply_workflow", "active": true,
	})
	for i, court := range []string{"Testcounty Associate Circuit Court", "Testcounty Circuit Court"} {
		k.Attorney.Must(http.StatusOK, "PATCH", "/api/v1/matters/"+w.Matter, map[string]any{"court": court})
		if st := k.postEvent(eventPayload(fmt.Sprintf("court-%d", i), "matter.updated", w.Matter, w.Matter)); st != http.StatusOK {
			t.Fatalf("%s status %d", court, st)
		}
		if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id = $1 AND trigger_id IS NOT NULL`, w.Matter); n != i {
			t.Fatalf("court %s: %d applications, want %d", court, n, i)
		}
	}
}

func TestTriggerDeadlineUpdatedDone(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	w := k.worldOpened("2026-03-02")

	tm := k.createTemplate(coretest.Admin, "Deadline sync")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "deadline", "title": "Court deadline", "milestone_key": "matter_opened",
		"offset_days": 1, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	steps := k.applicationSteps(coretest.Attorney, w.Matter, app.ID)
	dl := stepByKind(steps, "deadline")
	if dl.DeadlineID == "" {
		t.Fatalf("no deadline id: %+v", dl)
	}

	k.addTrigger(coretest.Admin, tm.ID, map[string]any{"event_action": "deadline.updated", "field_path": "status", "field_value": "done", "mode": "apply_workflow", "active": true})
	// Core 2d permits background reads on this non-walled matter. Only an
	// authoritative done deadline completes the step and applies the trigger.
	for _, status := range []string{"open", "done"} {
		k.Attorney.Must(http.StatusOK, "PATCH", "/api/v1/deadlines/"+dl.DeadlineID, map[string]string{"status": status})
		payload := eventPayload("readable-deadline-"+status, "deadline.updated", dl.DeadlineID, w.Matter)
		if code := k.postEvent(payload); code != http.StatusOK {
			t.Fatalf("%s deadline delivery status=%d", status, code)
		}
		after := stepByKind(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "deadline")
		if after.Status != status {
			t.Fatalf("%s deadline step: %+v", status, after)
		}
		want := 0
		if status == "done" {
			want = 1
		}
		if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id=$1 AND trigger_id IS NOT NULL`, w.Matter); n != want {
			t.Fatalf("%s deadline triggered %d workflows, want %d", status, n, want)
		}
		if code := k.postEvent(payload); code != http.StatusOK {
			t.Fatalf("duplicate %s deadline delivery status=%d", status, code)
		}
		if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id=$1 AND trigger_id IS NOT NULL`, w.Matter); n != want {
			t.Fatalf("duplicate %s deadline triggered %d workflows, want %d", status, n, want)
		}
	}
}

func TestTriggerCalendarEventCreated(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	w := k.world()

	tm := k.createTemplate(coretest.Admin, "Cal created")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "After calendar", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	k.addTrigger(coretest.Admin, tm.ID, map[string]any{
		"event_action": "calendar_event.created", "field_path": "kind", "field_value": "client_meeting",
		"mode": "apply_workflow", "active": true,
	})

	var matchingCalendarID string
	for _, kind := range []string{"court_date", "client_meeting"} {
		calID := k.id(k.Attorney.Must(http.StatusCreated, "POST", "/api/v1/calendar-events", map[string]any{
			"title": "Kickoff", "kind": kind, "all_day": true,
			"starts_at": "2026-04-01T00:00:00Z", "ends_at": "2026-04-02T00:00:00Z",
			"matter_id": w.Matter, "attendee_user_ids": []string{k.Attorney.ID},
		}))
		payload := eventPayload("readable-calendar-"+kind, "calendar_event.created", calID, w.Matter)
		want := 0
		if kind == "client_meeting" {
			want = 1
			matchingCalendarID = calID
		}
		for delivery := 0; delivery < 2; delivery++ {
			if code := k.postEvent(payload); code != http.StatusOK {
				t.Fatalf("%s calendar delivery status=%d", kind, code)
			}
			if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id=$1 AND trigger_id IS NOT NULL`, w.Matter); n != want {
				t.Fatalf("%s calendar triggered %d workflows, want %d", kind, n, want)
			}
		}
	}
	// Losing service access must still leave the event unresolved, even when
	// its kind matched before the wall was added.
	k.Wall(w.Matter, k.Attorney)
	if code := k.postEvent(eventPayload("walled-calendar", "calendar_event.created", matchingCalendarID, w.Matter)); code != http.StatusInternalServerError {
		t.Fatalf("walled calendar delivery status=%d", code)
	}
	if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id=$1 AND trigger_id IS NOT NULL`, w.Matter); n != 1 {
		t.Fatalf("walled calendar changed application count to %d", n)
	}
	if n := k.moduleCount(`SELECT count(*) FROM received_events WHERE event_id='walled-calendar' AND status='unresolved'`); n != 1 {
		t.Fatal("walled calendar was not left unresolved")
	}
}

func TestTriggerDocTenderAndIntake(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	w := k.world()

	// A file categorized by Doc Tender is doc_tender.published on the file, with its
	// matter. An intake questionnaire submitted is the intake module's event.
	for _, action := range []string{"doc_tender.published", "intake.questionnaire_submitted"} {
		tm := k.createTemplate(coretest.Admin, "Trig "+action)
		k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
		k.addStep(coretest.Admin, tm.ID, map[string]any{
			"kind": "task", "title": "From " + action, "milestone_key": "matter_opened",
			"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
			"position": 0,
		})
		k.addTrigger(coretest.Admin, tm.ID, map[string]any{
			"event_action": action, "mode": "apply_workflow", "active": true,
		})
		eventID := fmt.Sprintf("evt-%s-%d", action, time.Now().UnixNano())
		payload, _ := json.Marshal(map[string]any{
			"id": eventID, "action": action, "record_type": "file",
			"record_id": "rec-1", "matter_id": w.Matter,
		})
		if st := k.postEvent(string(payload)); st != http.StatusOK {
			t.Fatalf("%s status %d", action, st)
		}
	}
	if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id = $1 AND trigger_id IS NOT NULL`, w.Matter); n != 2 {
		t.Fatalf("doc_tender/intake triggers applied %d, want 2", n)
	}

	// A file outside any matter has nothing to apply to: the run is skipped and the
	// event is handled, never left failing toward the attempt cap.
	noMatter := eventPayload("published-no-matter", "doc_tender.published", "file-without-matter", "")
	if st := k.postEvent(noMatter); st != http.StatusOK {
		t.Fatalf("doc_tender.published without a matter status %d", st)
	}
	if n := k.moduleCount(`SELECT count(*) FROM received_events WHERE event_id='published-no-matter' AND status='handled'`); n != 1 {
		t.Fatal("doc_tender.published without a matter was not handled")
	}
	if n := k.moduleCount(`SELECT count(*) FROM runs WHERE event_id='published-no-matter' AND result='skipped'`); n != 1 {
		t.Fatalf("%d skipped runs for doc_tender.published without a matter, want 1", n)
	}
	if n := k.moduleCount(`SELECT count(*) FROM applications WHERE trigger_id IS NOT NULL`); n != 2 {
		t.Fatalf("%d triggered applications after a matterless event, want 2", n)
	}
}

func TestTriggerRefusesEventsItNeverHears(t *testing.T) {
	k := installed(t)
	tm := k.createTemplate(coretest.Admin, "Never fires")
	// doc_tender.category_updated is an admin edit of a category, with no matter;
	// calendar.* is never delivered to a module; a typo is never emitted.
	for _, action := range []string{"doc_tender.category_updated", "calendar.synced", "matter.creatd"} {
		r := k.do(coretest.Admin, "POST", "/api/templates/"+tm.ID+"/triggers", "", map[string]any{
			"event_action": action, "mode": "apply_workflow", "active": true,
		})
		if r.Code != http.StatusUnprocessableEntity {
			t.Fatalf("trigger on %s: status %d, want 422", action, r.Code)
		}
	}
	r := k.do(coretest.Admin, "POST", "/api/templates/"+tm.ID+"/triggers", "", map[string]any{
		"event_action": "matter.created", "mode": "run_step", "active": true,
	})
	if r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("run_step trigger without a step: status %d, want 422", r.Code)
	}
	if n := k.moduleCount(`SELECT count(*) FROM triggers WHERE template_id=$1`, tm.ID); n != 0 {
		t.Fatalf("%d refused triggers were saved", n)
	}
}

func TestTriggerRunStepMode(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")

	tm := k.createTemplate(coretest.Admin, "Run step")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Single step only", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	stepID := k.currentVersionStepID(coretest.Admin, tm.ID)
	k.addTrigger(coretest.Admin, tm.ID, map[string]any{
		"event_action": "matter.created", "mode": "run_step", "step_id": stepID, "active": true,
	})

	opened := time.Now().UTC().Format(time.DateOnly)
	matter := k.id(k.Admin.Must(http.StatusCreated, "POST", "/api/v1/matters", map[string]any{
		"name": "Run step matter", "practice_area_id": k.PracticeArea,
		"billing_type": "hourly", "opened_on": opened,
		"responsible_attorney_user_id": k.Attorney.ID,
	}))
	eventID := fmt.Sprintf("evt-rs-%d", time.Now().UnixNano())
	payload, _ := json.Marshal(map[string]any{
		"id": eventID, "action": "matter.created", "record_type": "matter",
		"record_id": matter, "matter_id": matter,
	})
	if st := k.postEvent(string(payload)); st != http.StatusOK {
		t.Fatalf("run_step status %d", st)
	}
	if n := k.moduleCount(`SELECT count(*) FROM firm_tasks WHERE matter_id = $1 AND title = $2`, matter, "Single step only"); n != 1 {
		t.Fatalf("run_step tasks %d, want 1", n)
	}
	if n := k.moduleCount(`SELECT count(*) FROM runs WHERE matter_id = $1 AND result = 'step_done'`, matter); n < 1 {
		t.Fatalf("no step_done run recorded")
	}
}

func TestManualApplyAllowsSecondWhileOpen(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	w := k.world()
	tm := k.createTemplate(coretest.Admin, "One open")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Still open", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	_ = k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)

	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := k.do(coretest.Attorney, "POST", "/api/matters/"+w.Matter+"/apply", w.Matter, map[string]any{
				"template_id": tm.ID,
			})
			codes <- r.Code
		}()
	}
	wg.Wait()
	close(codes)
	ok, conflicted := 0, 0
	for c := range codes {
		switch {
		case c == http.StatusCreated:
			ok++
		case c == http.StatusConflict || c >= 400:
			conflicted++
		}
	}
	if ok != 2 || conflicted != 0 {
		t.Fatalf("re-apply responses: ok=%d refused=%d", ok, conflicted)
	}
	if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id = $1 AND template_id = $2 AND trigger_id IS NULL`, w.Matter, tm.ID); n != 3 {
		t.Fatalf("%d manual applications while open, want 3 (ok=%d conflicted=%d)", n, ok, conflicted)
	}
}
