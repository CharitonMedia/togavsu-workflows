package acceptance

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	workflows "github.com/CharitonMedia/togavsu-workflows"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// MOD-WFL-04 A trigger on matter.created for a practice area applies the workflow once,
// even when the event arrives twice.
func TestMODWFL04TriggerMatterCreatedOnce(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")

	tm := k.createTemplate(coretest.Admin, "Auto on create")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Triggered intake task", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	trigID := k.addTrigger(coretest.Admin, tm.ID, map[string]any{
		"event_action": "matter.created", "practice_area_id": k.PracticeArea,
		"mode": "apply_workflow", "active": true,
	})
	if trigID == "" {
		t.Fatal("empty trigger id")
	}

	opened := time.Now().UTC().Format(time.DateOnly)
	matter := k.id(k.Admin.Must(http.StatusCreated, "POST", "/api/v1/matters", map[string]any{
		"name": "Trigger Sample v. Placeholder", "practice_area_id": k.PracticeArea,
		"billing_type": "hourly", "opened_on": opened,
		"responsible_attorney_user_id": k.Attorney.ID,
	}))
	if sent := k.DeliverEvents(); sent == 0 {
		t.Fatal("core delivered no matter.created event")
	}

	apps := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id = $1 AND trigger_id IS NOT NULL`, matter)
	if apps != 1 {
		t.Fatalf("%d triggered applications, want 1", apps)
	}
	tasks := k.moduleCount(`SELECT count(*) FROM firm_tasks WHERE matter_id = $1 AND title = $2`, matter, "Triggered intake task")
	if tasks != 1 {
		t.Fatalf("%d triggered tasks, want 1", tasks)
	}

	var eventID string
	if err := k.ModuleDB(workflows.ID).QueryRow(
		`SELECT event_id FROM received_events WHERE action = 'matter.created' AND (record_id = $1 OR matter_id = $1) ORDER BY received_at DESC LIMIT 1`,
		matter,
	).Scan(&eventID); err != nil || eventID == "" {
		_ = k.ModuleDB(workflows.ID).QueryRow(
			`SELECT event_id FROM runs WHERE matter_id = $1 AND trigger_id IS NOT NULL ORDER BY started_at DESC LIMIT 1`,
			matter,
		).Scan(&eventID)
	}
	if eventID == "" {
		t.Fatal("no event_id recorded for the trigger run")
	}

	payload, _ := json.Marshal(map[string]any{
		"id": eventID, "action": "matter.created", "record_type": "matter",
		"record_id": matter, "matter_id": matter,
		"payload": map[string]any{
			"id": matter, "practice_area_id": k.PracticeArea, "opened_on": opened,
			"responsible_attorney_user_id": k.Attorney.ID,
		},
	})
	if st := k.postEvent(string(payload)); st != http.StatusOK {
		t.Fatalf("repeat event status %d", st)
	}
	if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id = $1`, matter); n != 1 {
		t.Fatalf("duplicate event created %d applications", n)
	}
	if n := k.moduleCount(`SELECT count(*) FROM firm_tasks WHERE matter_id = $1`, matter); n != 1 {
		t.Fatalf("duplicate event created %d tasks", n)
	}
}

// Failure: a matter.created for a different practice area does not apply the trigger.
func TestMODWFL04TriggerWrongPracticeAreaSkipped(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")

	tm := k.createTemplate(coretest.Admin, "PA gated")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Should not appear", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	k.addTrigger(coretest.Admin, tm.ID, map[string]any{
		"event_action": "matter.created", "practice_area_id": k.PracticeArea,
		"mode": "apply_workflow", "active": true,
	})

	otherPA := k.id(k.Admin.Must(http.StatusCreated, "POST", "/api/v1/practice-areas", map[string]any{
		"name": fmt.Sprintf("Other area %d", time.Now().UnixNano()), "stages": []string{"Intake"},
	}))
	matter := k.id(k.Admin.Must(http.StatusCreated, "POST", "/api/v1/matters", map[string]any{
		"name": "Wrong PA matter", "practice_area_id": otherPA,
		"billing_type": "hourly", "opened_on": time.Now().UTC().Format(time.DateOnly),
		"responsible_attorney_user_id": k.Attorney.ID,
	}))
	k.DeliverEvents()
	if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id = $1`, matter); n != 0 {
		t.Fatalf("wrong practice area still applied: %d", n)
	}
}

// Concurrent duplicate deliveries hit the unique (trigger_id, source_event_id) path once.
func TestMODWFL04ConcurrentDuplicateDelivery(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")

	tm := k.createTemplate(coretest.Admin, "Concurrent once")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Once only", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	trigID := k.addTrigger(coretest.Admin, tm.ID, map[string]any{
		"event_action": "matter.created", "practice_area_id": k.PracticeArea,
		"mode": "apply_workflow", "active": true,
	})

	opened := time.Now().UTC().Format(time.DateOnly)
	matter := k.id(k.Admin.Must(http.StatusCreated, "POST", "/api/v1/matters", map[string]any{
		"name": "Concurrent Sample v. Placeholder", "practice_area_id": k.PracticeArea,
		"billing_type": "hourly", "opened_on": opened,
		"responsible_attorney_user_id": k.Attorney.ID,
	}))
	eventID := fmt.Sprintf("evt-concurrent-%d", time.Now().UnixNano())
	payload, _ := json.Marshal(map[string]any{
		"id": eventID, "action": "matter.created", "record_type": "matter",
		"record_id": matter, "matter_id": matter,
	})
	var wg sync.WaitGroup
	errs := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- k.postEvent(string(payload))
		}()
	}
	wg.Wait()
	close(errs)
	for st := range errs {
		if st != http.StatusOK && st != http.StatusInternalServerError {
			t.Fatalf("concurrent delivery status %d", st)
		}
	}
	if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id = $1 AND trigger_id = $2`, matter, trigID); n != 1 {
		t.Fatalf("%d applications after concurrent delivery, want 1", n)
	}
}
