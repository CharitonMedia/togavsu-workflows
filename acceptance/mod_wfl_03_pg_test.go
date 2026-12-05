package acceptance

import (
	"net/http"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// MOD-WFL-03 Editing the template after applying leaves the applied matter's steps
// unchanged.
func TestMODWFL03EditTemplateLeavesApplied(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	w := k.world()

	tm := k.createTemplate(coretest.Admin, "Versioned intake")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Original step", "milestone_key": "matter_opened",
		"offset_days": 1, "offset_unit": "business", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	before := k.applicationSteps(coretest.Attorney, w.Matter, app.ID)
	if len(before) != 1 || before[0].Title != "Original step" {
		t.Fatalf("applied steps: %+v", before)
	}
	versionBefore := k.getTemplate(coretest.Admin, tm.ID).CurrentVersionID

	// Edit without pre-creating a version: an applied version must fork automatically.
	k.patchTemplate(coretest.Admin, tm.ID, map[string]any{"name": "Versioned intake v2"})
	stepID := k.currentVersionStepID(coretest.Admin, tm.ID)
	k.want(k.do(coretest.Admin, "PATCH", "/api/templates/"+tm.ID+"/steps/"+stepID, "", map[string]any{
		"title": "Edited step must not appear", "offset_days": 5,
	}), http.StatusOK)

	afterEdit := k.getTemplate(coretest.Admin, tm.ID)
	if afterEdit.CurrentVersionID == "" || afterEdit.CurrentVersionID == versionBefore {
		t.Fatalf("template version did not advance: before %q after %+v", versionBefore, afterEdit)
	}

	after := k.applicationSteps(coretest.Attorney, w.Matter, app.ID)
	if len(after) != 1 || after[0].Title != "Original step" {
		t.Fatalf("applied steps changed after template edit: %+v", after)
	}
	if after[0].OffsetDays != before[0].OffsetDays {
		t.Fatalf("applied offset changed: %+v vs %+v", before[0], after[0])
	}
	if app.VersionID == afterEdit.CurrentVersionID {
		t.Fatal("application points at the new template version")
	}

	// A second manual application is allowed while the original tasks are open.
	app2 := k.applyWorkflow(coretest.Staff, w.Matter, tm.ID)
	fresh := k.applicationSteps(coretest.Staff, w.Matter, app2.ID)
	if len(fresh) != 1 || fresh[0].Title != "Edited step must not appear" {
		t.Fatalf("fresh apply did not take new version: %+v", fresh)
	}
}

// Failure: patching an unknown template is refused.
func TestMODWFL03PatchUnknownTemplateFails(t *testing.T) {
	k := installed(t)
	r := k.do(coretest.Admin, "PATCH", "/api/templates/00000000-0000-7000-8000-000000000077", "", map[string]any{
		"name": "nope",
	})
	if r.Code < 400 {
		t.Fatalf("unknown template patch accepted: %d %s", r.Code, r.Body)
	}
}
