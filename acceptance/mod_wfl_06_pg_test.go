package acceptance

import (
	"html"
	"net/http"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// MOD-WFL-06 With no documents provider linked, a document step is skipped with the
// "Documents isn't connected" hint and the rest of the workflow runs. After the link
// is made, Generate finishes the step.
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
	if doc.Status != "skipped" || doc.ErrorMessage != hintUnlinked || doc.InstallHint != hintUnlinked {
		t.Fatalf("document step without a provider: %+v", doc)
	}

	page := k.want(k.do(coretest.Attorney, "GET", "/matter?matter_id="+w.Matter, w.Matter, nil), http.StatusOK)
	if !strings.Contains(page.Body, html.EscapeString(hintUnlinked)) || strings.Contains(page.Body, hintOld) {
		t.Fatalf("matter tab missing the hint:\n%s", page.Body)
	}
	if !strings.Contains(page.Body, "Still runs") {
		t.Fatalf("matter tab missing surviving task:\n%s", page.Body)
	}
	if !strings.Contains(page.Body, "<button>Generate</button>") {
		t.Fatalf("matter tab offers no Generate on the skipped step:\n%s", page.Body)
	}

	// An admin installs Documents and links it; Generate then finishes the step.
	k.installDocsFixture()
	k.linkDocs()
	k.retryForm(coretest.Attorney, w.Matter, app.ID, doc.ID, nil)
	doc = k.docStep(coretest.Attorney, w.Matter, app.ID)
	if doc.Status != "done" || doc.DocumentFileID != k.docsFakeFile || doc.ErrorMessage != "" || doc.InstallHint != "" {
		t.Fatalf("document step after linking: %+v", doc)
	}
	if page := k.matterPage(coretest.Attorney, w.Matter); strings.Contains(page, html.EscapeString(hintUnlinked)) {
		t.Fatalf("matter tab still shows the hint after the document was made:\n%s", page)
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
	if strings.Contains(msg, hintUnlinked) || strings.Contains(msg, hintOld) {
		t.Fatalf("linked provider still shows install prompt: %+v", doc)
	}
	page := k.want(k.do(coretest.Attorney, "GET", "/matter?matter_id="+w.Matter, w.Matter, nil), http.StatusOK)
	if strings.Contains(page.Body, html.EscapeString(hintUnlinked)) || strings.Contains(page.Body, hintOld) {
		t.Fatalf("matter tab shows install prompt with provider linked:\n%s", page.Body)
	}
}
