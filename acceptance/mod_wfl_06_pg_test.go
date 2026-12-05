package acceptance

import (
	"net/http"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// MOD-WFL-06 With no documents provider linked, a document step shows "Install the
// documents module" and the rest of the workflow runs.
func TestMODWFL06NoDocumentsProvider(t *testing.T) {
	k := installed(t) // deliberately no docs fixture / no contract-link
	k.needs("CORE-30")
	k.needs("CORE-31")
	w := k.world()

	tm := k.createTemplate(coretest.Admin, "Docs optional")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Still runs", "milestone_key": "matter_opened",
		"offset_days": 1, "offset_unit": "business", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "deadline", "title": "Still a deadline", "milestone_key": "matter_opened",
		"offset_days": 1, "offset_unit": "business", "assignee_rule": "responsible_attorney",
		"position": 1,
	})
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "document", "title": "Needs documents module", "milestone_key": "matter_opened",
		"offset_days": 1, "offset_unit": "business", "assignee_rule": "responsible_attorney",
		"document_template_id": "tmpl-fixture", "position": 2,
	})

	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	steps := k.applicationSteps(coretest.Attorney, w.Matter, app.ID)

	task := stepByKind(steps, "task")
	dl := stepByKind(steps, "deadline")
	doc := stepByKind(steps, "document")
	if task.TaskID == "" || task.Status == "failed" {
		t.Fatalf("task did not run: %+v", task)
	}
	if dl.DeadlineID == "" || dl.Status == "failed" {
		t.Fatalf("deadline did not run: %+v", dl)
	}
	if doc.DocumentFileID != "" {
		t.Fatalf("document step produced a file without a provider: %+v", doc)
	}
	if doc.Status != "failed" && doc.Status != "skipped" {
		t.Fatalf("document step status %q, want failed or skipped: %+v", doc.Status, doc)
	}
	msg := doc.ErrorMessage + " " + doc.InstallHint
	if !strings.Contains(msg, "Install the documents module") {
		t.Fatalf("document error/hint %q, want Install the documents module", msg)
	}

	page := k.want(k.do(coretest.Attorney, "GET", "/matter?matter_id="+w.Matter, w.Matter, nil), http.StatusOK)
	if !strings.Contains(page.Body, "Install the documents module") {
		t.Fatalf("matter tab missing install prompt:\n%s", page.Body)
	}
	if !strings.Contains(page.Body, "Still runs") {
		t.Fatalf("matter tab missing surviving task:\n%s", page.Body)
	}
}

// Failure: with a provider linked, the install prompt must not appear on success.
func TestMODWFL06LinkedProviderNoInstallPrompt(t *testing.T) {
	k := installedWithDocs(t)
	k.needs("CORE-30", "CORE-31")
	w := k.world()
	tm := k.fourKindTemplate(coretest.Admin, "Docs linked", 0)
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	doc := stepByKind(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "document")
	if doc.DocumentFileID == "" {
		t.Fatalf("linked provider produced no file: %+v", doc)
	}
	msg := doc.ErrorMessage + " " + doc.InstallHint
	if strings.Contains(msg, "Install the documents module") {
		t.Fatalf("linked provider still shows install prompt: %+v", doc)
	}
	page := k.want(k.do(coretest.Attorney, "GET", "/matter?matter_id="+w.Matter, w.Matter, nil), http.StatusOK)
	if strings.Contains(page.Body, "Install the documents module") {
		t.Fatalf("matter tab shows install prompt with provider linked:\n%s", page.Body)
	}
}
