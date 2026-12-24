package acceptance

import (
	"net/http"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// MOD-WFL-01 Applying a template with a task, a deadline, a calendar event and a
// document step creates all four, timed from Matter opened in business days, skipping
// a holiday.
func TestMODWFL01ApplyFourKindsSkipHoliday(t *testing.T) {
	k := installedWithDocs(t)
	k.needs("CORE-30", "CORE-31")

	// Wednesday 2026-07-01 + 2 business days lands on Friday 2026-07-03; mark that a
	// federal holiday so the due date must skip to Monday 2026-07-06.
	const (
		opened  = "2026-07-01"
		holiday = "2026-07-03"
		wantDue = "2026-07-06"
	)
	w := k.worldOpened(opened)
	k.setModuleSetting("federal_holidays", holiday)
	k.setModuleSetting("business_weekdays", "1,2,3,4,5")

	tm := k.fourKindTemplate(coretest.Admin, "Divorce kickoff", 2)
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	steps := k.applicationSteps(coretest.Attorney, w.Matter, app.ID)
	if len(steps) != 4 {
		t.Fatalf("%d steps, want 4: %+v", len(steps), steps)
	}

	task := stepByKind(steps, "task")
	dl := stepByKind(steps, "deadline")
	cal := stepByKind(steps, "calendar_event")
	doc := stepByKind(steps, "document")
	for _, s := range []stepRec{task, dl, cal, doc} {
		if s.ID == "" {
			t.Fatalf("missing step kind among %+v", steps)
		}
		if s.DueOn != wantDue {
			t.Errorf("%s due_on %q, want %q (holiday %s skipped)", s.Kind, s.DueOn, wantDue, holiday)
		}
		if s.Status == "failed" || s.Status == "skipped" {
			t.Errorf("%s status %s error %q hint %q", s.Kind, s.Status, s.ErrorMessage, s.InstallHint)
		}
	}
	if task.TaskID == "" {
		t.Fatal("task step created no firm task")
	}
	if dl.DeadlineID == "" {
		t.Fatal("deadline step created no core deadline")
	}
	if cal.CalendarEventID == "" {
		t.Fatal("calendar step created no core calendar event")
	}
	if doc.DocumentFileID == "" || doc.DocumentFileID != k.docsFakeFile {
		t.Fatalf("document file_id %q, want fixture %q", doc.DocumentFileID, k.docsFakeFile)
	}
	if doc.Status != "done" || doc.ErrorMessage != "" {
		t.Fatalf("document step status %q error %q, want done", doc.Status, doc.ErrorMessage)
	}
	if got := k.coreDeadlineDue(coretest.Attorney, dl.DeadlineID); got != wantDue {
		t.Fatalf("core deadline due_on %q, want %q", got, wantDue)
	}

	page := k.want(k.do(coretest.Attorney, "GET", "/matter?matter_id="+w.Matter, w.Matter, nil), http.StatusOK)
	if !strings.Contains(page.Body, "Open file checklist") || !strings.Contains(page.Body, "Engagement letter") {
		t.Fatalf("matter tab missing steps:\n%s", page.Body)
	}
}

// Failure: apply with an unknown template id is refused; no application rows appear.
func TestMODWFL01ApplyUnknownTemplateFails(t *testing.T) {
	k := installed(t)
	w := k.world()
	before := k.moduleCount(`SELECT count(*) FROM applications`)
	r := k.do(coretest.Attorney, "POST", "/api/matters/"+w.Matter+"/apply", w.Matter, map[string]any{
		"template_id": "00000000-0000-7000-8000-000000000099",
	})
	if r.Code < 400 {
		t.Fatalf("unknown template accepted: %d %s", r.Code, r.Body)
	}
	if k.moduleCount(`SELECT count(*) FROM applications`) != before {
		t.Fatal("failed apply wrote an application")
	}
}

// Failure: apply without template_id is refused.
func TestMODWFL01ApplyMissingTemplateFails(t *testing.T) {
	k := installed(t)
	w := k.world()
	r := k.do(coretest.Attorney, "POST", "/api/matters/"+w.Matter+"/apply", w.Matter, map[string]any{})
	if r.Code < 400 {
		t.Fatalf("empty apply accepted: %d %s", r.Code, r.Body)
	}
}
