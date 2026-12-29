package acceptance

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	workflows "github.com/CharitonMedia/togavsu-workflows"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// triggered makes a one-task template with the trigger and returns the template and the
// trigger's id.
func (k *kit) triggered(name string, trig map[string]any) (templateRec, string) {
	k.t.Helper()
	tm := k.createTemplate(coretest.Admin, name)
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": name, "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney", "position": 0,
	})
	if trig["mode"] == "run_step" {
		trig["step_id"] = k.currentVersionStepID(coretest.Admin, tm.ID)
	}
	return tm, k.addTrigger(coretest.Admin, tm.ID, trig)
}

// saveMatter patches the matter, delivers its matter.updated event and expects want
// triggered workflows on it.
func (k *kit) saveMatter(event, matter string, patch map[string]any, want int) {
	k.t.Helper()
	k.Attorney.Must(http.StatusOK, "PATCH", "/api/v1/matters/"+matter, patch)
	if st := k.postEvent(eventPayload(event, "matter.updated", matter, matter)); st != http.StatusOK {
		k.t.Fatalf("%s: status %d", event, st)
	}
	k.wantTriggered(event, matter, want)
}

func (k *kit) wantTriggered(when, matter string, want int) {
	k.t.Helper()
	if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id=$1 AND trigger_id IS NOT NULL`, matter); n != want {
		k.t.Fatalf("%s: %d triggered workflows, want %d", when, n, want)
	}
}

// A Matter updated trigger applies its workflow when the matter starts to match, not on
// every later save, and again only after the matter stopped matching.
func TestTriggerMatterUpdatedOncePerMatch(t *testing.T) {
	for _, mode := range []string{"apply_workflow", "run_step"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			k := installed(t)
			w := k.world()
			k.triggered("Trial prep", map[string]any{"event_action": "matter.updated", "field_path": "court", "field_value": "Testcounty Circuit Court", "mode": mode, "active": true})
			circuit, associate := map[string]any{"court": "Testcounty Circuit Court"}, map[string]any{"court": "Testcounty Associate Circuit Court"}
			k.saveMatter("no-match", w.Matter, associate, 0)
			k.saveMatter("first-match", w.Matter, circuit, 1)
			k.saveMatter("same-court", w.Matter, circuit, 1)
			k.saveMatter("other-field", w.Matter, map[string]any{"case_number": "26AR-CV00001"}, 1)
			// Each save's version is kept, so an older answer that arrives late can't end the
			// match and start the workflow again.
			now := k.Attorney.Must(http.StatusOK, "GET", "/api/v1/matters/"+w.Matter, nil).JSON["updated_at"]
			if n := k.moduleCount(`SELECT count(*) FROM trigger_matches WHERE subject_id=$1 AND matching AND event_id='first-match' AND record_version=$2::timestamptz`, w.Matter, now); n != 1 {
				t.Fatalf("a save that still matches didn't keep its version %v", now)
			}
			k.saveMatter("left", w.Matter, associate, 1)
			k.saveMatter("matches-again", w.Matter, circuit, 2)
			k.saveMatter("saved-again", w.Matter, map[string]any{"case_number": "26AR-CV00002"}, 2)
			if n := k.moduleCount(`SELECT count(*) FROM runs WHERE event_id='same-court' AND result='skipped'`); n != 1 {
				t.Fatalf("%d skipped runs for a save that still matches, want 1", n)
			}
		})
	}
}

// A trigger with no field matches every save, so it runs once on each matter. Saves
// delivered at the same moment start one workflow.
func TestTriggerMatterUpdatedNoFieldAndAtOnce(t *testing.T) {
	k := installed(t)
	w := k.world()
	k.triggered("Any save", map[string]any{"event_action": "matter.updated", "mode": "apply_workflow", "active": true})
	var wg sync.WaitGroup
	codes := make([]int, 6)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = k.postEvent(eventPayload(fmt.Sprintf("at-once-%d", i), "matter.updated", w.Matter, w.Matter))
		}()
	}
	wg.Wait()
	for i, c := range codes {
		if c != http.StatusOK {
			t.Fatalf("delivery %d: status %d", i, c)
		}
	}
	k.wantTriggered("six saves at once", w.Matter, 1)
	k.saveMatter("later", w.Matter, map[string]any{"case_number": "26AR-CV00003"}, 1)
}

// A deadline that is done and saved again doesn't apply the workflow again; one that is
// opened and done again does.
func TestTriggerDeadlineDoneOnce(t *testing.T) {
	k := installed(t)
	w := k.world()
	k.triggered("After filing", map[string]any{"event_action": "deadline.updated", "mode": "apply_workflow", "active": true})
	deadline := func(title string) string {
		return k.id(k.Attorney.Must(http.StatusCreated, "POST", "/api/v1/deadlines", map[string]any{
			"title": title, "due_on": "2027-03-01", "matter_id": w.Matter, "responsible_user_id": k.Attorney.ID}))
	}
	answer, reply := deadline("Answer"), deadline("Reply")
	for i, step := range []struct {
		id    string
		patch map[string]any
		want  int
	}{
		{answer, map[string]any{"status": "done"}, 1},
		{answer, map[string]any{"title": "Answer filed"}, 1},
		{reply, map[string]any{"status": "done"}, 2},
		{answer, map[string]any{"status": "open"}, 2},
		{answer, map[string]any{"status": "done"}, 3},
	} {
		k.Attorney.Must(http.StatusOK, "PATCH", "/api/v1/deadlines/"+step.id, step.patch)
		event := fmt.Sprintf("deadline-%d", i)
		if st := k.postEvent(eventPayload(event, "deadline.updated", step.id, w.Matter)); st != http.StatusOK {
			t.Fatalf("%s: status %d", event, st)
		}
		k.wantTriggered(fmt.Sprintf("%s %v", event, step.patch), w.Matter, step.want)
	}
}

// Archiving a template stops its triggers, on every event, and making it active again
// starts them.
func TestArchivedTemplateTriggersStop(t *testing.T) {
	k := installed(t)
	w := k.world()
	updated, _ := k.triggered("On save", map[string]any{"event_action": "matter.updated", "mode": "apply_workflow", "active": true})
	created, _ := k.triggered("On open", map[string]any{"event_action": "matter.created", "mode": "apply_workflow", "active": true})
	for _, tm := range []templateRec{updated, created} {
		k.patchTemplate(coretest.Admin, tm.ID, map[string]any{"name": tm.Name, "status": "archived"})
	}
	page := k.want(k.do(coretest.Admin, "GET", "/templates/"+updated.ID, "", nil), http.StatusOK)
	if !strings.Contains(string(page.Body), "off while archived") {
		t.Fatal("an archived template's page doesn't say its trigger is off")
	}
	k.saveMatter("archived-save", w.Matter, map[string]any{"case_number": "26AR-CV00004"}, 0)
	if st := k.postEvent(eventPayload("archived-open", "matter.created", w.Matter, w.Matter)); st != http.StatusOK {
		t.Fatalf("matter.created: status %d", st)
	}
	k.wantTriggered("matter.created on an archived template", w.Matter, 0)
	if n := k.moduleCount(`SELECT count(*) FROM runs WHERE event_id LIKE 'archived-%'`); n != 0 {
		t.Fatalf("%d runs logged for archived templates, want 0", n)
	}
	k.patchTemplate(coretest.Admin, updated.ID, map[string]any{"name": updated.Name, "status": "active"})
	k.saveMatter("active-save", w.Matter, map[string]any{"case_number": "26AR-CV00005"}, 1)
}

// A trigger that could not start its workflow is tried again on the next save, not taken
// as done.
func TestTriggerFailedStartIsTriedAgain(t *testing.T) {
	k := installed(t)
	w := k.world()
	tm, trig := k.triggered("One step", map[string]any{"event_action": "matter.updated", "mode": "run_step", "active": true})
	step := k.currentVersionStepID(coretest.Admin, tm.ID)
	db := k.ModuleDB(workflows.ID)
	if _, err := db.Exec(`UPDATE triggers SET step_id=NULL WHERE id=$1`, trig); err != nil {
		t.Fatal(err)
	}
	if st := k.postEvent(eventPayload("no-step", "matter.updated", w.Matter, w.Matter)); st != http.StatusInternalServerError {
		t.Fatalf("a trigger with no step: status %d, want 500", st)
	}
	k.wantTriggered("no step", w.Matter, 0)
	if _, err := db.Exec(`UPDATE triggers SET step_id=$2 WHERE id=$1`, trig, step); err != nil {
		t.Fatal(err)
	}
	k.saveMatter("step-back", w.Matter, map[string]any{"case_number": "26AR-CV00006"}, 1)
	k.saveMatter("step-back-2", w.Matter, map[string]any{"case_number": "26AR-CV00007"}, 1)
}

// A trigger that ran on a matter before the module kept matches doesn't add the steps
// once more on the first save after the upgrade, and still fires when the matter leaves
// and matches again.
func TestUpgradeKeepsEarlierTriggerRuns(t *testing.T) {
	k := installed(t)
	w := k.world()
	k.triggered("Before the upgrade", map[string]any{"event_action": "matter.updated", "field_path": "court", "field_value": "Testcounty Circuit Court", "mode": "apply_workflow", "active": true})
	k.saveMatter("before", w.Matter, map[string]any{"court": "Testcounty Circuit Court"}, 1)
	if _, err := k.ModuleDB(workflows.ID).Exec(`DELETE FROM trigger_matches`); err != nil {
		t.Fatal(err)
	}
	k.saveMatter("after", w.Matter, map[string]any{"case_number": "26AR-CV00009"}, 1)
	k.saveMatter("after-again", w.Matter, map[string]any{"case_number": "26AR-CV00010"}, 1)
	k.saveMatter("left", w.Matter, map[string]any{"court": "Testcounty Associate Circuit Court"}, 1)
	k.saveMatter("back", w.Matter, map[string]any{"court": "Testcounty Circuit Court"}, 2)
}
