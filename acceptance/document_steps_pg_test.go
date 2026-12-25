package acceptance

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	workflows "github.com/CharitonMedia/togavsu-workflows"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// Document steps against the fake documents.generate.v1 provider, and the two pages
// that read the firm's user directory.

const (
	hintUnlinked = "Documents isn't connected. An admin installs Documents and links it to Workflows on the Modules page."
	hintDown     = "Documents can't be reached right now. Try again."
	hintReady    = "Ready. Press Generate to make this document."
	hintOld      = "Install the documents module"
)

// docTemplate makes a template with a task step and a document step that sets the
// doc_made milestone when it is done.
func (k *kit) docTemplate(name string) templateRec {
	k.t.Helper()
	tm := k.createTemplate(coretest.Admin, name)
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addMilestone(coretest.Admin, tm.ID, "doc_made", "Document made", 1)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "document", "title": "Engagement letter", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"document_template_id": "tmpl-fixture", "sets_milestone_key": "doc_made", "position": 0,
	})
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Review the letter", "milestone_key": "matter_opened",
		"offset_days": 1, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 1,
	})
	return tm
}

func (k *kit) docStep(who, matter, appID string) stepRec {
	k.t.Helper()
	st := stepByKind(k.applicationSteps(who, matter, appID), "document")
	if st.ID == "" {
		k.t.Fatal("no document step")
	}
	return st
}

// retry posts JSON to the step's retry endpoint, as an agent does.
func (k *kit) retry(who, matter, stepID string, inputs map[string]string) coretest.Resp {
	k.t.Helper()
	var body any
	if inputs != nil {
		body = map[string]any{"inputs": inputs}
	}
	return k.do(who, "POST", "/api/steps/"+stepID+"/retry", matter, body)
}

// retryForm posts the matter page's Retry or Generate form, as a browser does.
func (k *kit) retryForm(who, matter, appID, stepID string, inputs map[string]string) {
	k.t.Helper()
	u := k.As(who)
	fields := url.Values{
		"context": {k.ctx(who, matter)}, "csrf": {k.frameCSRF(u)},
		"_return": {"/matter?matter_id=" + matter + "&application_id=" + appID},
	}
	for token, v := range inputs {
		fields.Set("input."+token, v)
	}
	r := u.Do(http.MethodPost, workflows.Prefix+"/api/steps/"+stepID+"/retry", fields, "X-CSRF-Token", "")
	if r.Code != http.StatusOK && r.Code != http.StatusSeeOther {
		k.t.Fatalf("retry form: %d %s", r.Code, r.Body)
	}
}

func (k *kit) matterPage(who, matter string) string {
	k.t.Helper()
	return k.want(k.do(who, "GET", "/matter?matter_id="+matter, matter, nil), http.StatusOK).Body
}

// stepDoneEvents counts the workflow.step_done events the core holds for a step.
func (k *kit) stepDoneEvents(matter, stepID string) int {
	k.t.Helper()
	var page struct {
		Data []struct {
			Action   string `json:"action"`
			RecordID string `json:"record_id"`
		} `json:"data"`
	}
	if r := k.coreJSON(coretest.Admin, "/api/v1/events?limit=100&matter_id="+matter, &page); r.Code != http.StatusOK {
		k.t.Fatalf("timeline: %d %s", r.Code, r.Body)
	}
	n := 0
	for _, e := range page.Data {
		if e.Action == "workflow.step_done" && e.RecordID == stepID {
			n++
		}
	}
	return n
}

// holds lists the module tables with a row that contains the text.
func (k *kit) holds(text string) []string {
	k.t.Helper()
	db := k.ModuleDB(workflows.ID)
	rows, err := db.Query(`SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'`)
	if err != nil {
		k.t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			k.t.Fatal(err)
		}
		names = append(names, n)
	}
	rows.Close()
	if len(names) == 0 {
		k.t.Fatal("no module tables found")
	}
	var found []string
	for _, n := range names {
		var c int
		if err := db.QueryRow(fmt.Sprintf(`SELECT count(*) FROM %q t WHERE strpos(t::text, $1) > 0`, n), text).Scan(&c); err != nil {
			k.t.Fatalf("%s: %v", n, err)
		}
		if c > 0 {
			found = append(found, n)
		}
	}
	return found
}

func wantFileLink(t *testing.T, page, fileID string) {
	t.Helper()
	if link := `<a href="/files/` + fileID + `" target="_blank" rel="noopener">Open document</a>`; !strings.Contains(page, link) {
		t.Fatalf("matter page lacks %s:\n%s", link, page)
	}
}

// Add task on a matter and the quick New task page open and list the firm's users.
func TestTaskPagesListTheDirectory(t *testing.T) {
	k := installed(t)
	w := k.world()
	for _, path := range []string{"/matter/add-task?matter_id=" + w.Matter, "/quick/task?matter_id=" + w.Matter} {
		page := k.want(k.do(coretest.Attorney, "GET", path, w.Matter, nil), http.StatusOK).Body
		for _, u := range []*coretest.User{k.Attorney, k.Staff} {
			if opt := `<option value="` + u.ID + `">` + html.EscapeString(u.Name) + `</option>`; !strings.Contains(page, opt) {
				t.Fatalf("%s lacks %s:\n%s", path, opt, page)
			}
		}
	}
}

// A document step that succeeds while applying is done, has its file, writes one
// workflow.step_done, sets the milestone it names, and links the file.
func TestDocumentStepDoneOnApply(t *testing.T) {
	k := installedWithDocs(t)
	k.needs("CORE-30")
	w := k.world()
	tm := k.docTemplate("Letter on apply")
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	doc := k.docStep(coretest.Attorney, w.Matter, app.ID)
	if doc.Status != "done" || doc.DocumentFileID != k.docsFakeFile || doc.ErrorMessage != "" || len(doc.DocumentMissing) != 0 {
		t.Fatalf("document step: %+v", doc)
	}
	if n := k.stepDoneEvents(w.Matter, doc.ID); n != 1 {
		t.Fatalf("%d workflow.step_done events, want 1", n)
	}
	today := firmToday(t).Format(time.DateOnly)
	if got := milestoneOn(k.applicationMilestones(coretest.Attorney, w.Matter, app.ID), "doc_made"); got != today {
		t.Fatalf("doc_made = %q, want %s", got, today)
	}
	wantFileLink(t, k.matterPage(coretest.Attorney, w.Matter), k.docsFakeFile)
	calls := k.docs.calls("generate")
	if len(calls) != 1 || calls[0].RequestID != doc.ID || calls[0].TemplateID != "tmpl-fixture" || calls[0].MatterID != w.Matter ||
		calls[0].OnBehalfOf != k.Attorney.ID || !calls[0].HasContext || calls[0].Inputs == nil || len(calls[0].Inputs) != 0 {
		t.Fatalf("generate requests: %+v", calls)
	}
}

// The same through Retry: a refused step that then succeeds is done, has its file,
// writes one workflow.step_done, sets its milestone, and links the file.
func TestDocumentStepDoneThroughRetry(t *testing.T) {
	k := installedWithDocs(t)
	k.needs("CORE-30")
	w := k.world()
	tm := k.docTemplate("Letter on retry")
	k.docs.set(func(d *docsFake) { d.refuse = "unavailable" })
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	doc := k.docStep(coretest.Attorney, w.Matter, app.ID)
	if doc.Status != "failed" || doc.ErrorMessage != docsRefusals["unavailable"] || doc.DocumentFileID != "" {
		t.Fatalf("refused step: %+v", doc)
	}
	if got := milestoneOn(k.applicationMilestones(coretest.Attorney, w.Matter, app.ID), "doc_made"); got != "" {
		t.Fatalf("doc_made set to %q by a refused step", got)
	}
	page := k.matterPage(coretest.Attorney, w.Matter)
	if !strings.Contains(page, "<button>Retry</button>") || !strings.Contains(page, html.EscapeString(docsRefusals["unavailable"])) {
		t.Fatalf("matter page lacks Retry or the refusal:\n%s", page)
	}

	k.docs.set(func(d *docsFake) { d.refuse = "" })
	k.retryForm(coretest.Attorney, w.Matter, app.ID, doc.ID, nil)
	doc = k.docStep(coretest.Attorney, w.Matter, app.ID)
	if doc.Status != "done" || doc.DocumentFileID != k.docsFakeFile || doc.ErrorMessage != "" {
		t.Fatalf("retried step: %+v", doc)
	}
	if n := k.stepDoneEvents(w.Matter, doc.ID); n != 1 {
		t.Fatalf("%d workflow.step_done events, want 1", n)
	}
	today := firmToday(t).Format(time.DateOnly)
	if got := milestoneOn(k.applicationMilestones(coretest.Attorney, w.Matter, app.ID), "doc_made"); got != today {
		t.Fatalf("doc_made = %q, want %s", got, today)
	}
	page = k.matterPage(coretest.Attorney, w.Matter)
	wantFileLink(t, page, k.docsFakeFile)
	if strings.Contains(page, "<button>Retry</button>") || strings.Contains(page, "<button>Generate</button>") {
		t.Fatalf("a finished step still offers a button:\n%s", page)
	}
}

// missing_input marks the step failed and shows a field per item. Submitting them
// sends exactly those inputs with the same request_id, and the step becomes done. A
// typed value appears in no Workflows table or log line.
func TestDocumentStepMissingInput(t *testing.T) {
	k := installedWithDocs(t)
	k.needs("CORE-30")
	w := k.world()
	tm := k.docTemplate("Letter with questions")
	need := []docsMissing{
		{Token: "client_contact_id", Label: "Client", Type: "choice", Required: true, Choices: []docsChoice{{Value: w.Avery, Label: "Avery Sample"}}},
		{Token: "school_name", Label: "School name", Type: "text", Required: true},
		{Token: "hearing_on", Label: "Hearing date", Type: "date"},
		{Token: "answers.notes", Label: "Notes", Type: "long_text"},
		{Token: "answers.sealed", Label: "Sealed", Type: "yes_no", Required: true},
	}
	k.docs.set(func(d *docsFake) { d.need = need })
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	doc := k.docStep(coretest.Attorney, w.Matter, app.ID)
	if doc.Status != "failed" || doc.ErrorMessage != docsRefusals["missing_input"] || doc.DocumentFileID != "" {
		t.Fatalf("step after missing_input: %+v", doc)
	}
	if len(doc.DocumentMissing) != len(need) || doc.DocumentMissing[0].Token != "client_contact_id" || len(doc.DocumentMissing[0].Choices) != 1 ||
		doc.DocumentMissing[1].Type != "text" || !doc.DocumentMissing[1].Required {
		t.Fatalf("document_missing: %+v", doc.DocumentMissing)
	}
	page := k.matterPage(coretest.Attorney, w.Matter)
	for _, field := range []string{
		`<select name="input.client_contact_id" required><option value=""></option><option value="` + w.Avery + `">Avery Sample</option></select>`,
		`<input type="text" name="input.school_name" required>`,
		`<input type="date" name="input.hearing_on">`,
		`<textarea name="input.answers.notes"></textarea>`,
		`<select name="input.answers.sealed" required><option value=""></option><option value="yes">Yes</option><option value="no">No</option></select>`,
		"School name", "Hearing date", "<button>Retry</button>",
	} {
		if !strings.Contains(page, field) {
			t.Fatalf("matter page lacks %s:\n%s", field, page)
		}
	}

	// One value isn't enough: Documents asks again, and the value was kept nowhere.
	const typed = "Zebra Quartz 9931 Academy"
	k.retryForm(coretest.Attorney, w.Matter, app.ID, doc.ID, map[string]string{"school_name": typed, "hearing_on": ""})
	again := k.docStep(coretest.Attorney, w.Matter, app.ID)
	if again.Status != "failed" || len(again.DocumentMissing) != len(need) || again.DocumentFileID != "" {
		t.Fatalf("step after a second refusal: %+v", again)
	}
	if found := k.holds(typed); len(found) != 0 {
		t.Fatalf("the typed value is stored in %v", found)
	}
	if strings.Contains(k.matterPage(coretest.Attorney, w.Matter), typed) {
		t.Fatal("the matter page shows the typed value again")
	}

	all := map[string]string{"client_contact_id": w.Avery, "school_name": typed, "answers.sealed": "yes"}
	fields := map[string]string{"hearing_on": "", "answers.notes": "  "}
	for token, v := range all {
		fields[token] = v
	}
	k.retryForm(coretest.Attorney, w.Matter, app.ID, doc.ID, fields)
	final := k.docStep(coretest.Attorney, w.Matter, app.ID)
	if final.Status != "done" || final.DocumentFileID != k.docsFakeFile || final.ErrorMessage != "" || len(final.DocumentMissing) != 0 {
		t.Fatalf("step after the values were sent: %+v", final)
	}
	calls := k.docs.calls("generate")
	if len(calls) != 3 {
		t.Fatalf("%d generate requests, want 3: %+v", len(calls), calls)
	}
	for _, c := range calls {
		if c.RequestID != doc.ID {
			t.Fatalf("request_id %q, want the step id %q", c.RequestID, doc.ID)
		}
	}
	if len(calls[0].Inputs) != 0 || !reflect.DeepEqual(calls[1].Inputs, map[string]string{"school_name": typed}) || !reflect.DeepEqual(calls[2].Inputs, all) {
		t.Fatalf("inputs sent: %+v", calls)
	}
	if found := k.holds(typed); len(found) != 0 {
		t.Fatalf("the typed value is stored in %v", found)
	}
	if strings.Contains(k.logs.String(), typed) {
		t.Fatalf("the typed value is in the module log:\n%s", k.logs.String())
	}
	if n := k.stepDoneEvents(w.Matter, doc.ID); n != 1 {
		t.Fatalf("%d workflow.step_done events, want 1", n)
	}
}

// A refusal followed by a Retry with the same inputs reaches the provider again; the
// core doesn't answer it from a stored copy.
func TestDocumentRetryReachesTheProviderAgain(t *testing.T) {
	k := installedWithDocs(t)
	k.needs("CORE-30")
	w := k.world()
	tm := k.docTemplate("Letter refused")
	k.docs.set(func(d *docsFake) { d.refuse = "invalid_input" })
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	doc := k.docStep(coretest.Attorney, w.Matter, app.ID)
	inputs := map[string]string{"school_name": "Sample Academy"}
	for i := 0; i < 2; i++ {
		var got stepRec
		k.decode(k.want(k.retry(coretest.Attorney, w.Matter, doc.ID, inputs), http.StatusOK), &got)
		if got.Status != "failed" || got.ErrorMessage != docsRefusals["invalid_input"] {
			t.Fatalf("retry %d: %+v", i, got)
		}
	}
	calls := k.docs.calls("generate")
	if len(calls) != 3 || calls[1].RequestID != doc.ID || calls[2].RequestID != doc.ID || !reflect.DeepEqual(calls[1].Inputs, inputs) || !reflect.DeepEqual(calls[2].Inputs, inputs) {
		t.Fatalf("generate requests: %+v", calls)
	}
	k.docs.set(func(d *docsFake) { d.refuse = "" })
	var got stepRec
	k.decode(k.want(k.retry(coretest.Attorney, w.Matter, doc.ID, inputs), http.StatusOK), &got)
	if got.Status != "done" || got.DocumentFileID != k.docsFakeFile {
		t.Fatalf("retry after the refusal cleared: %+v", got)
	}
}

// An answer with ok true and no file is a failure.
func TestDocumentStepNoFileFails(t *testing.T) {
	k := installedWithDocs(t)
	k.needs("CORE-30")
	w := k.world()
	tm := k.docTemplate("Letter with no file")
	k.docs.set(func(d *docsFake) { d.noFile = true })
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	doc := k.docStep(coretest.Attorney, w.Matter, app.ID)
	if doc.Status != "failed" || doc.ErrorMessage != "Documents returned no file" || doc.DocumentFileID != "" {
		t.Fatalf("step: %+v", doc)
	}
	if n := k.stepDoneEvents(w.Matter, doc.ID); n != 0 {
		t.Fatalf("%d workflow.step_done events for a step with no file", n)
	}
}

// A step saved with the old hint shows the new one.
func TestOldDocumentHintShowsTheNewText(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30", "CORE-31")
	w := k.world()
	tm := k.docTemplate("Letter with the old hint")
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	doc := k.docStep(coretest.Attorney, w.Matter, app.ID)
	for _, status := range []string{"skipped", "failed"} {
		if _, err := k.ModuleDB(workflows.ID).Exec(`UPDATE applied_steps SET status=$2, error_message=$3 WHERE id=$1`, doc.ID, status, hintOld); err != nil {
			t.Fatal(err)
		}
		got := k.docStep(coretest.Attorney, w.Matter, app.ID)
		if got.ErrorMessage != hintUnlinked || got.InstallHint != hintUnlinked {
			t.Fatalf("%s step saved with the old hint: %+v", status, got)
		}
		page := k.matterPage(coretest.Attorney, w.Matter)
		if !strings.Contains(page, html.EscapeString(hintUnlinked)) || strings.Contains(page, hintOld) {
			t.Fatalf("matter page for a %s step saved with the old hint:\n%s", status, page)
		}
	}
}

// A triggered workflow leaves the document step open and doesn't call the provider.
// The event is handled, a second delivery adds nothing, and Generate finishes the
// step as the person who pressed it. Both trigger modes.
func TestTriggeredDocumentStepWaitsForAPerson(t *testing.T) {
	for _, mode := range []string{"apply_workflow", "run_step"} {
		t.Run(mode, func(t *testing.T) {
			k := installedWithDocs(t)
			k.needs("CORE-30")
			w := k.world()
			tm := k.docTemplate("Triggered letter " + mode)
			trig := map[string]any{"event_action": "matter.updated", "field_path": "status", "field_value": "open", "mode": mode, "active": true}
			if mode == "run_step" {
				trig["step_id"] = k.currentVersionStepID(coretest.Admin, tm.ID)
			}
			k.addTrigger(coretest.Admin, tm.ID, trig)

			payload := eventPayload("doc-wait-"+mode, "matter.updated", w.Matter, w.Matter)
			for i := 0; i < 2; i++ {
				if code := k.postEvent(payload); code != http.StatusOK {
					t.Fatalf("delivery %d: status %d", i, code)
				}
				if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id=$1 AND trigger_id IS NOT NULL`, w.Matter); n != 1 {
					t.Fatalf("delivery %d: %d triggered applications, want 1", i, n)
				}
			}
			if n := k.moduleCount(`SELECT count(*) FROM runs WHERE matter_id=$1 AND result IN ('failed','unresolved')`, w.Matter); n != 0 {
				t.Fatalf("%d failed or unresolved runs", n)
			}
			var appID string
			if err := k.ModuleDB(workflows.ID).QueryRow(`SELECT id FROM applications WHERE matter_id=$1 AND trigger_id IS NOT NULL`, w.Matter).Scan(&appID); err != nil {
				t.Fatal(err)
			}
			doc := k.docStep(coretest.Attorney, w.Matter, appID)
			if doc.Status != "open" || doc.ErrorMessage != hintReady || doc.DocumentFileID != "" {
				t.Fatalf("triggered document step: %+v", doc)
			}
			if calls := k.docs.calls("generate"); len(calls) != 0 {
				t.Fatalf("a triggered run called the provider: %+v", calls)
			}
			page := k.want(k.do(coretest.Attorney, "GET", "/matter?matter_id="+w.Matter+"&application_id="+appID, w.Matter, nil), http.StatusOK).Body
			if !strings.Contains(page, "<button>Generate</button>") || !strings.Contains(page, hintReady) {
				t.Fatalf("matter page lacks Generate:\n%s", page)
			}

			k.retryForm(coretest.Attorney, w.Matter, appID, doc.ID, nil)
			doc = k.docStep(coretest.Attorney, w.Matter, appID)
			if doc.Status != "done" || doc.DocumentFileID != k.docsFakeFile || doc.ErrorMessage != "" {
				t.Fatalf("generated step: %+v", doc)
			}
			calls := k.docs.calls("generate")
			if len(calls) != 1 || calls[0].RequestID != doc.ID || calls[0].OnBehalfOf != k.Attorney.ID || !calls[0].HasContext {
				t.Fatalf("generate requests: %+v", calls)
			}
			today := firmToday(t).Format(time.DateOnly)
			if got := milestoneOn(k.applicationMilestones(coretest.Attorney, w.Matter, appID), "doc_made"); got != today {
				t.Fatalf("doc_made = %q, want %s", got, today)
			}
		})
	}
}

// Pressing Generate on a finished step is refused, and the provider isn't called.
func TestFinishedDocumentStepRefusesGenerate(t *testing.T) {
	k := installedWithDocs(t)
	k.needs("CORE-30")
	w := k.world()
	tm := k.docTemplate("Letter made once")
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	doc := k.docStep(coretest.Attorney, w.Matter, app.ID)
	if doc.Status != "done" {
		t.Fatalf("step: %+v", doc)
	}
	r := k.retry(coretest.Attorney, w.Matter, doc.ID, nil)
	if r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body, "This document is already made.") {
		t.Fatalf("generate on a finished step: %d %s", r.Code, r.Body)
	}
	if calls := k.docs.calls("generate"); len(calls) != 1 {
		t.Fatalf("%d generate requests, want 1", len(calls))
	}
	if after := k.docStep(coretest.Attorney, w.Matter, app.ID); after.Status != "done" || after.DocumentFileID != k.docsFakeFile {
		t.Fatalf("finished step changed: %+v", after)
	}
}

// The provider being down marks the step failed with the "can't be reached" text and
// leaves the rest of the workflow alone.
func TestDocumentsDownFailsOnlyTheDocumentStep(t *testing.T) {
	k := installedWithDocs(t)
	k.needs("CORE-30")
	w := k.world()
	tm := k.docTemplate("Letter while down")
	k.docs.set(func(d *docsFake) { d.down = true })
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	steps := k.applicationSteps(coretest.Attorney, w.Matter, app.ID)
	doc, task := stepByKind(steps, "document"), stepByKind(steps, "task")
	if doc.Status != "failed" || doc.ErrorMessage != hintDown || doc.DocumentFileID != "" || doc.InstallHint != "" {
		t.Fatalf("document step while Documents is down: %+v", doc)
	}
	if task.Status != "open" || task.TaskID == "" {
		t.Fatalf("task step while Documents is down: %+v", task)
	}
	if page := k.matterPage(coretest.Attorney, w.Matter); !strings.Contains(page, html.EscapeString(hintDown)) || !strings.Contains(page, "<button>Retry</button>") {
		t.Fatalf("matter page while Documents is down:\n%s", page)
	}
	k.docs.set(func(d *docsFake) { d.down = false })
	k.retryForm(coretest.Attorney, w.Matter, app.ID, doc.ID, nil)
	if doc = k.docStep(coretest.Attorney, w.Matter, app.ID); doc.Status != "done" || doc.DocumentFileID != k.docsFakeFile {
		t.Fatalf("retry after Documents came back: %+v", doc)
	}
}

// The template page lists document templates by name, and shows a step's template by
// name, or by id when Documents doesn't list it.
func TestTemplatePageListsDocumentTemplates(t *testing.T) {
	k := installedWithDocs(t)
	tm := k.docTemplate("Letter picker")
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "document", "title": "Retired form", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"document_template_id": "tmpl-retired", "position": 2,
	})
	page := k.want(k.do(coretest.Admin, "GET", "/templates/"+tm.ID, "", nil), http.StatusOK).Body
	for _, part := range []string{
		`<select name="document_template_id">`, `<option value="tmpl-fixture">Fixture</option>`,
		`Engagement letter <small class="muted">Fixture</small>`, `Retired form <small class="muted">tmpl-retired</small>`,
	} {
		if !strings.Contains(page, part) {
			t.Fatalf("template page lacks %s:\n%s", part, page)
		}
	}
	if strings.Contains(page, `<input name="document_template_id">`) {
		t.Fatal("template page still asks for a typed template id")
	}
	calls := k.docs.calls("list_templates")
	if len(calls) != 1 || len(calls[0].RequestID) != 36 || !calls[0].HasContext {
		t.Fatalf("list_templates requests: %+v", calls)
	}

	// Documents down: the page still opens and says so.
	k.docs.set(func(d *docsFake) { d.down = true })
	page = k.want(k.do(coretest.Admin, "GET", "/templates/"+tm.ID, "", nil), http.StatusOK).Body
	if !strings.Contains(page, html.EscapeString(hintDown)) || strings.Contains(page, `name="document_template_id"`) || !strings.Contains(page, "tmpl-fixture") {
		t.Fatalf("template page while Documents is down:\n%s", page)
	}
}

// The template page still opens when Documents isn't linked.
func TestTemplatePageOpensWithoutDocuments(t *testing.T) {
	k := installed(t)
	k.needs("CORE-31")
	tm := k.docTemplate("Letter without Documents")
	page := k.want(k.do(coretest.Admin, "GET", "/templates/"+tm.ID, "", nil), http.StatusOK).Body
	if !strings.Contains(page, html.EscapeString(hintUnlinked)) || strings.Contains(page, `name="document_template_id"`) {
		t.Fatalf("template page without Documents:\n%s", page)
	}
	if !strings.Contains(page, `Engagement letter <small class="muted">tmpl-fixture</small>`) {
		t.Fatalf("template page lacks the step's template id:\n%s", page)
	}
}

// A document step with no template is refused, when added and when edited.
func TestDocumentStepNeedsATemplate(t *testing.T) {
	k := installed(t)
	tm := k.createTemplate(coretest.Admin, "No template picked")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	step := map[string]any{
		"kind": "document", "title": "Letter", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney", "position": 0,
	}
	for _, id := range []any{nil, "", "  "} {
		body := copyMap(step)
		if id != nil {
			body["document_template_id"] = id
		}
		r := k.do(coretest.Admin, "POST", "/api/templates/"+tm.ID+"/steps", "", body)
		if r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body, "Pick a document template.") {
			t.Fatalf("document step with template %#v: %d %s", id, r.Code, r.Body)
		}
	}
	if n := k.moduleCount(`SELECT count(*) FROM steps WHERE kind='document'`); n != 0 {
		t.Fatalf("%d refused document steps were saved", n)
	}
	step["document_template_id"] = "tmpl-fixture"
	k.addStep(coretest.Admin, tm.ID, step)
	stepID := k.currentVersionStepID(coretest.Admin, tm.ID)
	r := k.do(coretest.Admin, "PATCH", "/api/templates/"+tm.ID+"/steps/"+stepID, "", map[string]any{"document_template_id": ""})
	if r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body, "Pick a document template.") {
		t.Fatalf("clearing a document step's template: %d %s", r.Code, r.Body)
	}
	if n := k.moduleCount(`SELECT count(*) FROM steps WHERE kind='document' AND document_template_id='tmpl-fixture'`); n != 1 {
		t.Fatalf("%d document steps keep their template, want 1", n)
	}
}
