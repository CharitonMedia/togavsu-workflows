package acceptance

import (
	"net/http"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// MOD-WFL-02 Moving a milestone moves the open steps on it and leaves done steps alone.
func TestMODWFL02MoveMilestoneOpenOnly(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	const opened = "2026-03-02" // Monday
	w := k.worldOpened(opened)

	tm := k.createTemplate(coretest.Admin, "Milestone move")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	for i, title := range []string{"Open task A", "Open task B"} {
		k.addStep(coretest.Admin, tm.ID, map[string]any{
			"kind": "task", "title": title, "milestone_key": "matter_opened",
			"offset_days": 3, "offset_unit": "business", "assignee_rule": "responsible_attorney",
			"position": i,
		})
	}
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	steps := k.applicationSteps(coretest.Attorney, w.Matter, app.ID)
	a := stepByTitle(steps, "Open task A")
	b := stepByTitle(steps, "Open task B")
	if a.ID == "" || b.ID == "" {
		t.Fatalf("steps: %+v", steps)
	}
	firstDue := a.DueOn
	if firstDue == "" || a.DueOn != b.DueOn {
		t.Fatalf("initial dues a=%q b=%q", a.DueOn, b.DueOn)
	}

	k.markAppliedStepDone(coretest.Attorney, w.Matter, a)

	const moved = "2026-03-16" // two weeks later, Monday
	k.moveMilestone(coretest.Attorney, w.Matter, app.ID, "matter_opened", moved)
	after := k.applicationSteps(coretest.Attorney, w.Matter, app.ID)
	a2 := stepByTitle(after, "Open task A")
	b2 := stepByTitle(after, "Open task B")
	if a2.DueOn != firstDue {
		t.Fatalf("done step due moved: was %q now %q", firstDue, a2.DueOn)
	}
	if b2.DueOn == firstDue || b2.DueOn == "" {
		t.Fatalf("open step due did not move: still %q", b2.DueOn)
	}
	if a2.Status != "done" {
		t.Fatalf("done step status became %q", a2.Status)
	}
	if b2.Status != "open" {
		t.Fatalf("open step status became %q", b2.Status)
	}

	ms := k.applicationMilestones(coretest.Attorney, w.Matter, app.ID)
	found := false
	for _, m := range ms {
		if m.Key == "matter_opened" {
			found = true
			if m.OccursOn != moved {
				t.Fatalf("milestone occurs_on %q, want %q", m.OccursOn, moved)
			}
		}
	}
	if !found {
		t.Fatal("matter_opened milestone missing after move")
	}
}

// Failure: moving an unknown milestone key is refused.
func TestMODWFL02MoveUnknownMilestoneFails(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	w := k.world()
	tm := k.createTemplate(coretest.Admin, "Move fail")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Only", "milestone_key": "matter_opened",
		"offset_days": 1, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	r := k.do(coretest.Attorney, "POST", "/api/applications/"+app.ID+"/milestones/not_a_key", w.Matter, map[string]any{
		"occurs_on": "2026-04-01",
	})
	if r.Code < 400 {
		t.Fatalf("unknown milestone move accepted: %d %s", r.Code, r.Body)
	}
	if r.Code == http.StatusOK {
		t.Fatal("unexpected 200")
	}
}
