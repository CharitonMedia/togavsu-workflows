package acceptance

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"html"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	documents "github.com/CharitonMedia/togavsu-documents"
	workflows "github.com/CharitonMedia/togavsu-workflows"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// Document steps against the real Documents module. Both modules are installed in the
// test core from their own signed packages, approved, served in this process and
// linked through the core's contract-links API, so every call takes the path it takes
// on a firm's install: Workflows -> core -> Documents -> core files.
//
// Documents is imported by this test only. scripts/ci/extra.sh checks that the shipped
// binary doesn't depend on it.

// realGeneratePath is where the core posts documents.generate.v1's generate.
const realGeneratePath = "/contracts/" + docsGenerateContract + "/generate"

// realDocs is the real Documents module beside Workflows in one test core.
type realDocs struct {
	k    *kit
	logs *syncBuffer
	// lose drops Documents' next generate answer after Documents has finished it.
	lose atomic.Bool
	// generates counts the generate calls that reached Documents.
	generates atomic.Int32
	mu        sync.Mutex
	lost      []string
	linkID    string
}

// withRealDocs is installed plus the real Documents module: served with coretest the
// way the harness serves Workflows, installed from its package and approved. link
// also links it to Workflows as the provider of documents.generate.v1.
func withRealDocs(t *testing.T, link bool) (*kit, *realDocs) {
	t.Helper()
	k := installed(t)
	// These tests never skip: a core without contract links can't run them at all.
	for _, item := range []string{"CORE-30", "CORE-31"} {
		if !k.landed(item) {
			t.Fatalf("the pinned core lacks %s", item)
		}
	}
	d := &realDocs{k: k, logs: &syncBuffer{}}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("documents log:\n%s", d.logs.String())
		}
	})
	k.Serve(documents.ID, func(m coretest.Module) http.Handler {
		h := documents.New(documents.Config{
			Core: m.CoreURL, Token: m.Token, WebhookSecret: m.WebhookSecret, DB: m.DB,
			HTTP: &http.Client{}, SkewSeconds: 300, Log: log.New(d.logs, "", 0),
		}).Handler()
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Path == realGeneratePath {
				d.generates.Add(1)
				if d.lose.CompareAndSwap(true, false) {
					// Documents does all of its work and writes its answer, and the
					// connection drops before the core reads a byte of it.
					rec := httptest.NewRecorder()
					h.ServeHTTP(rec, r)
					d.mu.Lock()
					d.lost = append(d.lost, rec.Body.String())
					d.mu.Unlock()
					panic(http.ErrAbortHandler)
				}
			}
			h.ServeHTTP(w, r)
		})
	})
	files, err := documents.Files()
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signed, _, err := modulekit.BuildInstallable(priv, files)
	if err != nil {
		t.Fatal(err)
	}
	k.TrustKey("Documents test key", pub)
	k.Install(signed)
	k.ApproveAll(documents.ID)
	if link {
		d.link()
	}
	return k, d
}

// link links Workflows to the real Documents, as an admin does on the Modules page.
func (d *realDocs) link() {
	d.k.t.Helper()
	r := d.k.Admin.Must(http.StatusCreated, "POST", "/api/v1/modules/contract-links", map[string]any{
		"contract": docsGenerateContract, "consumer_id": workflows.ID, "provider_id": documents.ID,
	})
	d.linkID = d.k.id(r)
}

// unlink removes the link.
func (d *realDocs) unlink() {
	d.k.t.Helper()
	d.k.Admin.Must(http.StatusNoContent, "DELETE", "/api/v1/modules/contract-links/"+d.linkID, nil)
	d.linkID = ""
}

// do calls a Documents endpoint as who through the core's /m/documents/ route, with
// only the context token, as the module's frame does.
func (d *realDocs) do(who, method, path string, body any) coretest.Resp {
	d.k.t.Helper()
	p := documents.Prefix + path + "?context=" + url.QueryEscape(d.k.ContextFor(who, documents.ID, ""))
	frame := d.k.NewClient()
	if raw, ok := body.(*bytes.Buffer); ok {
		return frame.Raw(method, p, raw.Bytes(), "Content-Type", multipartType)
	}
	return frame.Do(method, p, body)
}

const (
	multipartBoundary = "workflowsrealdocumentstest"
	multipartType     = "multipart/form-data; boundary=" + multipartBoundary
)

// template uploads a one-paragraph DOCX template to Documents and returns its id.
func (d *realDocs) template(name, text string) string {
	d.k.t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if err := w.SetBoundary(multipartBoundary); err != nil {
		d.k.t.Fatal(err)
	}
	_ = w.WriteField("mode", "upload")
	_ = w.WriteField("name", name)
	fw, err := w.CreateFormFile("file", "template.docx")
	if err != nil {
		d.k.t.Fatal(err)
	}
	_, _ = fw.Write(oneParagraphDocx(d.k.t, text))
	if err := w.Close(); err != nil {
		d.k.t.Fatal(err)
	}
	return d.k.id(d.k.want(d.do(coretest.Attorney, "POST", "/api/templates", &buf), http.StatusCreated))
}

// setArchived archives or unarchives a Documents template.
func (d *realDocs) setArchived(templateID string, archived bool) {
	d.k.t.Helper()
	verb := "unarchive"
	if archived {
		verb = "archive"
	}
	d.k.want(d.do(coretest.Attorney, "POST", "/api/templates/"+templateID+"/"+verb, nil), http.StatusOK)
}

// coreFiles counts every file the core holds.
func (d *realDocs) coreFiles() int {
	d.k.t.Helper()
	return d.k.Count(`SELECT count(*) FROM core.files`)
}

// count runs a counting query on Documents' own schema.
func (d *realDocs) count(q string, args ...any) int {
	d.k.t.Helper()
	var n int
	if err := d.k.ModuleDB(documents.ID).QueryRow(q, args...).Scan(&n); err != nil {
		d.k.t.Fatalf("%s: %v", q, err)
	}
	return n
}

// wantOneDocument fails unless the core holds exactly one more file than before, that
// file is fileID on matter, made by Documents and not shared with the client, and
// Documents holds one finished run and one request row for the step.
func (d *realDocs) wantOneDocument(before int, fileID, matter, stepID string) {
	d.k.t.Helper()
	if got := d.coreFiles(); got != before+1 {
		d.k.t.Fatalf("the core holds %d more files than before, want 1", got-before)
	}
	var f struct {
		MatterID         *string `json:"matter_id"`
		SharedWithClient *bool   `json:"shared_with_client"`
		Source           string  `json:"source"`
	}
	d.k.want(d.k.coreJSON(coretest.Attorney, "/api/v1/files/"+fileID, &f), http.StatusOK)
	if f.MatterID == nil || *f.MatterID != matter {
		d.k.t.Fatalf("file %s is on matter %v, want %s", fileID, f.MatterID, matter)
	}
	if f.SharedWithClient == nil || *f.SharedWithClient {
		d.k.t.Fatalf("file %s shared_with_client = %v, want false", fileID, f.SharedWithClient)
	}
	if f.Source != documents.ID {
		d.k.t.Fatalf("file %s source %q, want %s", fileID, f.Source, documents.ID)
	}
	if n := d.count(`SELECT count(*) FROM generation_runs WHERE outcome = 'succeeded'`); n != 1 {
		d.k.t.Fatalf("Documents holds %d finished runs, want 1", n)
	}
	if n := d.count(`SELECT count(*) FROM generated_files`); n != 1 {
		d.k.t.Fatalf("Documents holds %d generated files, want 1", n)
	}
	if n := d.count(`SELECT count(*) FROM generated_files WHERE file_id = $1`, fileID); n != 1 {
		d.k.t.Fatalf("Documents doesn't hold file %s as generated", fileID)
	}
	if n := d.count(`SELECT count(*) FROM contract_requests WHERE consumer = $1 AND request_id = $2`, workflows.ID, stepID); n != 1 {
		d.k.t.Fatalf("Documents holds %d requests from Workflows for step %s, want 1", n, stepID)
	}
}

// text is the visible text of a core file's newest version, a DOCX.
func (d *realDocs) text(fileID string) string {
	d.k.t.Helper()
	var vs struct {
		Data []struct {
			ID     string `json:"id"`
			Number int    `json:"number"`
		} `json:"data"`
	}
	d.k.want(d.k.coreJSON(coretest.Admin, "/api/v1/files/"+fileID+"/versions", &vs), http.StatusOK)
	best := -1
	for i, v := range vs.Data {
		if best < 0 || v.Number > vs.Data[best].Number {
			best = i
		}
	}
	if best < 0 {
		d.k.t.Fatalf("file %s has no versions", fileID)
	}
	r := d.k.want(d.k.Admin.Do("GET", "/api/v1/files/"+fileID+"/versions/"+vs.Data[best].ID+"/download", nil), http.StatusOK)
	zr, err := zip.NewReader(strings.NewReader(r.Body), int64(len(r.Body)))
	if err != nil {
		d.k.t.Fatalf("file %s isn't a DOCX: %v", fileID, err)
	}
	for _, f := range zr.File {
		if f.Name != "word/document.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			d.k.t.Fatal(err)
		}
		defer rc.Close()
		x, err := io.ReadAll(rc)
		if err != nil {
			d.k.t.Fatal(err)
		}
		return strings.TrimSpace(html.UnescapeString(xmlTags.ReplaceAllString(string(x), "")))
	}
	d.k.t.Fatalf("file %s has no word/document.xml", fileID)
	return ""
}

var xmlTags = regexp.MustCompile(`<[^>]*>`)

// oneParagraphDocx is a DOCX whose body is one paragraph of text.
func oneParagraphDocx(t *testing.T, text string) []byte {
	t.Helper()
	const ns = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
	parts := [][2]string{
		{"[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`},
		{"_rels/.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`},
		{"word/document.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document ` + ns + `><w:body><w:p><w:r><w:t xml:space="preserve">` + html.EscapeString(text) + `</w:t></w:r></w:p><w:sectPr/></w:body></w:document>`},
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, p := range parts {
		w, err := zw.Create(p[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, p[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// realDocTemplate is docTemplate with a template the real Documents holds.
func (k *kit) realDocTemplate(name, documentTemplateID string) templateRec {
	k.t.Helper()
	tm := k.createTemplate(coretest.Admin, name)
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addMilestone(coretest.Admin, tm.ID, "doc_made", "Document made", 1)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "document", "title": "Engagement letter", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"document_template_id": documentTemplateID, "sets_milestone_key": "doc_made", "position": 0,
	})
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Review the letter", "milestone_key": "matter_opened",
		"offset_days": 1, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 1,
	})
	return tm
}

// wantHeld fails unless the document step isn't done, has no file, and the core holds
// no more files than before.
func (d *realDocs) wantHeld(doc stepRec, status string, before int) {
	d.k.t.Helper()
	if doc.Status != status || doc.DocumentFileID != "" {
		d.k.t.Fatalf("document step, want %s with no file: %+v", status, doc)
	}
	if got := d.coreFiles(); got != before {
		d.k.t.Fatalf("a held step left %d new files in the core", got-before)
	}
	if n := d.count(`SELECT count(*) FROM generation_runs WHERE outcome = 'succeeded'`); n != 0 {
		d.k.t.Fatalf("a held step left %d finished runs in Documents", n)
	}
}

// A document step makes one file on the step's matter, not shared with the client,
// and the step is done and points to that file. Pressing the step again, and Workflows
// asking Documents again for the same step, make no second file.
func TestRealDocumentsStepMakesOneFile(t *testing.T) {
	k, d := withRealDocs(t, true)
	w := k.world()
	letter := d.template("Engagement letter", "Engagement letter for {{client_full_name}}")
	tm := k.realDocTemplate("Letter from Documents", letter)

	// The step editor lists the real template by name.
	page := k.want(k.do(coretest.Admin, "GET", "/templates/"+tm.ID, "", nil), http.StatusOK).Body
	if opt := `<option value="` + letter + `">Engagement letter</option>`; !strings.Contains(page, opt) {
		t.Fatalf("template page lacks %s:\n%s", opt, page)
	}

	before := d.coreFiles()
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	doc := k.docStep(coretest.Attorney, w.Matter, app.ID)
	if doc.Status != "done" || doc.DocumentFileID == "" || doc.ErrorMessage != "" || len(doc.DocumentMissing) != 0 {
		t.Fatalf("document step: %+v", doc)
	}
	fileID := doc.DocumentFileID
	d.wantOneDocument(before, fileID, w.Matter, doc.ID)
	if got := d.text(fileID); got != "Engagement letter for Avery Sample" {
		t.Fatalf("the document reads %q", got)
	}
	if n := k.Count(`SELECT count(*) FROM core.files WHERE id = $1 AND created_by = $2`, fileID, k.Attorney.ID); n != 1 {
		t.Fatal("the file isn't authored by the person who applied the workflow")
	}
	if n := k.stepDoneEvents(w.Matter, doc.ID); n != 1 {
		t.Fatalf("%d workflow.step_done events, want 1", n)
	}
	today := firmToday(t).Format(time.DateOnly)
	if got := milestoneOn(k.applicationMilestones(coretest.Attorney, w.Matter, app.ID), "doc_made"); got != today {
		t.Fatalf("doc_made = %q, want %s", got, today)
	}
	wantFileLink(t, k.matterPage(coretest.Attorney, w.Matter), fileID)
	if n := d.generates.Load(); n != 1 {
		t.Fatalf("%d generate calls reached Documents, want 1", n)
	}

	// Pressing the finished step again is refused before Documents is asked.
	if r := k.retry(coretest.Attorney, w.Matter, doc.ID, nil); r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body, "This document is already made.") {
		t.Fatalf("generate on a finished step: %d %s", r.Code, r.Body)
	}
	if n := d.generates.Load(); n != 1 {
		t.Fatalf("a finished step reached Documents: %d generate calls", n)
	}
	d.wantOneDocument(before, fileID, w.Matter, doc.ID)

	// Workflows loses its own record of the file and asks again for the same step.
	// Documents answers with the file it already made.
	if _, err := k.ModuleDB(workflows.ID).Exec(`UPDATE applied_steps SET document_file_id = NULL, status = 'failed', error_message = 'The record was lost.' WHERE id = $1`, doc.ID); err != nil {
		t.Fatal(err)
	}
	k.retryForm(coretest.Attorney, w.Matter, app.ID, doc.ID, nil)
	again := k.docStep(coretest.Attorney, w.Matter, app.ID)
	if again.Status != "done" || again.DocumentFileID != fileID || again.ErrorMessage != "" {
		t.Fatalf("the repeated step, want done with file %s: %+v", fileID, again)
	}
	if n := d.generates.Load(); n != 2 {
		t.Fatalf("%d generate calls reached Documents, want 2", n)
	}
	d.wantOneDocument(before, fileID, w.Matter, doc.ID)
}

// Documents makes the file and its answer is lost on the way back. The step shows a
// failure staff can retry, and the retry finishes it with the file Documents already
// made: one file.
func TestRealDocumentsLostAnswerLeavesOneFile(t *testing.T) {
	k, d := withRealDocs(t, true)
	w := k.world()
	letter := d.template("Engagement letter", "Engagement letter for {{client_full_name}}")
	tm := k.realDocTemplate("Letter with a lost answer", letter)

	before := d.coreFiles()
	d.lose.Store(true)
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	doc := k.docStep(coretest.Attorney, w.Matter, app.ID)
	if doc.Status != "failed" || doc.ErrorMessage != hintDown || doc.DocumentFileID != "" {
		t.Fatalf("step after the answer was lost: %+v", doc)
	}
	d.mu.Lock()
	lost := append([]string(nil), d.lost...)
	d.mu.Unlock()
	if len(lost) != 1 {
		t.Fatalf("%d answers were dropped, want 1", len(lost))
	}
	var answer struct {
		OK     bool `json:"ok"`
		Result struct {
			Files []struct {
				FileID string `json:"file_id"`
			} `json:"files"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lost[0]), &answer); err != nil || !answer.OK || len(answer.Result.Files) != 1 || answer.Result.Files[0].FileID == "" {
		t.Fatalf("the dropped answer wasn't a made document: %s", lost[0])
	}
	fileID := answer.Result.Files[0].FileID
	// The file exists, and nothing says the step is done.
	if got := d.coreFiles(); got != before+1 {
		t.Fatalf("the core holds %d more files than before, want 1", got-before)
	}
	if n := k.stepDoneEvents(w.Matter, doc.ID); n != 0 {
		t.Fatalf("%d workflow.step_done events for a step that isn't done", n)
	}
	if got := milestoneOn(k.applicationMilestones(coretest.Attorney, w.Matter, app.ID), "doc_made"); got != "" {
		t.Fatalf("doc_made set to %q by a step that isn't done", got)
	}
	page := k.matterPage(coretest.Attorney, w.Matter)
	if !strings.Contains(page, "<button>Retry</button>") || !strings.Contains(page, html.EscapeString(hintDown)) {
		t.Fatalf("matter page lacks Retry or the failure:\n%s", page)
	}

	k.retryForm(coretest.Attorney, w.Matter, app.ID, doc.ID, nil)
	doc = k.docStep(coretest.Attorney, w.Matter, app.ID)
	if doc.Status != "done" || doc.DocumentFileID != fileID || doc.ErrorMessage != "" {
		t.Fatalf("retried step, want done with file %s: %+v", fileID, doc)
	}
	d.wantOneDocument(before, fileID, w.Matter, doc.ID)
	if n := d.generates.Load(); n != 2 {
		t.Fatalf("%d generate calls reached Documents, want 2", n)
	}
	if n := k.stepDoneEvents(w.Matter, doc.ID); n != 1 {
		t.Fatalf("%d workflow.step_done events, want 1", n)
	}
	wantFileLink(t, k.matterPage(coretest.Attorney, w.Matter), fileID)
}

// A template value the matter can't fill holds the step and makes no file. The matter
// page asks for it, and supplying it finishes the step with one file that carries the
// value. Workflows keeps the value nowhere.
func TestRealDocumentsMissingValueHoldsTheStep(t *testing.T) {
	k, d := withRealDocs(t, true)
	w := k.world()
	letter := d.template("Enrollment letter", "Enrollment letter for {{client_full_name}} at {{school_name}}")
	tm := k.realDocTemplate("Letter with a question", letter)

	before := d.coreFiles()
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	doc := k.docStep(coretest.Attorney, w.Matter, app.ID)
	d.wantHeld(doc, "failed", before)
	if len(doc.DocumentMissing) != 1 || doc.DocumentMissing[0].Token != "school_name" || !doc.DocumentMissing[0].Required || doc.DocumentMissing[0].Type != "text" {
		t.Fatalf("document_missing: %+v", doc.DocumentMissing)
	}
	if doc.ErrorMessage == "" {
		t.Fatalf("a held step says nothing: %+v", doc)
	}
	page := k.matterPage(coretest.Attorney, w.Matter)
	for _, part := range []string{`<input type="text" name="input.school_name" required>`, "<button>Retry</button>", html.EscapeString(doc.ErrorMessage)} {
		if !strings.Contains(page, part) {
			t.Fatalf("matter page lacks %s:\n%s", part, page)
		}
	}
	if n := k.stepDoneEvents(w.Matter, doc.ID); n != 0 {
		t.Fatalf("%d workflow.step_done events for a held step", n)
	}

	// Retry without the value: still held, still no file.
	k.retryForm(coretest.Attorney, w.Matter, app.ID, doc.ID, nil)
	doc = k.docStep(coretest.Attorney, w.Matter, app.ID)
	d.wantHeld(doc, "failed", before)
	if len(doc.DocumentMissing) != 1 || doc.DocumentMissing[0].Token != "school_name" {
		t.Fatalf("document_missing after a retry with no value: %+v", doc.DocumentMissing)
	}

	const typed = "Zebra Quartz 9931 Academy"
	k.retryForm(coretest.Attorney, w.Matter, app.ID, doc.ID, map[string]string{"school_name": typed})
	doc = k.docStep(coretest.Attorney, w.Matter, app.ID)
	if doc.Status != "done" || doc.DocumentFileID == "" || doc.ErrorMessage != "" || len(doc.DocumentMissing) != 0 {
		t.Fatalf("step after the value was sent: %+v", doc)
	}
	d.wantOneDocument(before, doc.DocumentFileID, w.Matter, doc.ID)
	if got := d.text(doc.DocumentFileID); got != "Enrollment letter for Avery Sample at "+typed {
		t.Fatalf("the document reads %q", got)
	}
	if found := k.holds(typed); len(found) != 0 {
		t.Fatalf("Workflows stores the typed value in %v", found)
	}
	if strings.Contains(k.logs.String(), typed) || strings.Contains(d.logs.String(), typed) {
		t.Fatal("the typed value is in a module log")
	}
	if n := k.stepDoneEvents(w.Matter, doc.ID); n != 1 {
		t.Fatalf("%d workflow.step_done events, want 1", n)
	}
	wantFileLink(t, k.matterPage(coretest.Attorney, w.Matter), doc.DocumentFileID)
}

// An archived template fails the step with Documents' reason and a Retry button, and
// makes no file. Once the template is active again, Retry finishes the step.
func TestRealDocumentsArchivedTemplateFailsTheStep(t *testing.T) {
	k, d := withRealDocs(t, true)
	w := k.world()
	letter := d.template("Engagement letter", "Engagement letter for {{client_full_name}}")
	tm := k.realDocTemplate("Letter from an archived template", letter)
	d.setArchived(letter, true)

	before := d.coreFiles()
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	steps := k.applicationSteps(coretest.Attorney, w.Matter, app.ID)
	doc := stepByKind(steps, "document")
	d.wantHeld(doc, "failed", before)
	if !strings.Contains(doc.ErrorMessage, "Engagement letter") || !strings.Contains(doc.ErrorMessage, "archived") || len(doc.DocumentMissing) != 0 {
		t.Fatalf("step for an archived template: %+v", doc)
	}
	if task := stepByKind(steps, "task"); task.Status != "open" || task.TaskID == "" {
		t.Fatalf("the task step beside the failed document step: %+v", task)
	}
	page := k.matterPage(coretest.Attorney, w.Matter)
	if !strings.Contains(page, "<button>Retry</button>") || !strings.Contains(page, html.EscapeString(doc.ErrorMessage)) {
		t.Fatalf("matter page lacks Retry or the reason:\n%s", page)
	}
	if n := k.stepDoneEvents(w.Matter, doc.ID); n != 0 {
		t.Fatalf("%d workflow.step_done events for a failed step", n)
	}

	// Retry while it is still archived fails the same way.
	k.retryForm(coretest.Attorney, w.Matter, app.ID, doc.ID, nil)
	d.wantHeld(k.docStep(coretest.Attorney, w.Matter, app.ID), "failed", before)

	d.setArchived(letter, false)
	k.retryForm(coretest.Attorney, w.Matter, app.ID, doc.ID, nil)
	doc = k.docStep(coretest.Attorney, w.Matter, app.ID)
	if doc.Status != "done" || doc.DocumentFileID == "" || doc.ErrorMessage != "" {
		t.Fatalf("step after the template was unarchived: %+v", doc)
	}
	d.wantOneDocument(before, doc.DocumentFileID, w.Matter, doc.ID)
}

// With Documents installed and not linked, and again after an admin removes the link,
// the step isn't done, makes no file, says Documents isn't connected and offers a
// button. Once the link is made, that button finishes the step.
//
// docs/SPEC.md (MOD-WFL-06) calls this state "skipped" with a Generate button, where
// a refusal from Documents is "failed" with Retry. Both run the same retry endpoint.
func TestRealDocumentsUnlinkedStepCanBeRunAgain(t *testing.T) {
	k, d := withRealDocs(t, false)
	w := k.world()
	letter := d.template("Engagement letter", "Engagement letter for {{client_full_name}}")

	unlinked := func(name string) (applicationRec, stepRec, int) {
		t.Helper()
		tm := k.realDocTemplate(name, letter)
		before := d.coreFiles()
		app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
		steps := k.applicationSteps(coretest.Attorney, w.Matter, app.ID)
		doc := stepByKind(steps, "document")
		if doc.Status != "skipped" || doc.DocumentFileID != "" || doc.ErrorMessage != hintUnlinked || doc.InstallHint != hintUnlinked {
			t.Fatalf("document step with Documents unlinked: %+v", doc)
		}
		if got := d.coreFiles(); got != before {
			t.Fatalf("an unlinked step left %d new files in the core", got-before)
		}
		if task := stepByKind(steps, "task"); task.Status != "open" || task.TaskID == "" {
			t.Fatalf("the task step beside the unlinked document step: %+v", task)
		}
		page := k.want(k.do(coretest.Attorney, "GET", "/matter?matter_id="+w.Matter+"&application_id="+app.ID, w.Matter, nil), http.StatusOK).Body
		if !strings.Contains(page, "<button>Generate</button>") || !strings.Contains(page, html.EscapeString(hintUnlinked)) {
			t.Fatalf("matter page lacks Generate or the reason:\n%s", page)
		}
		if n := k.stepDoneEvents(w.Matter, doc.ID); n != 0 {
			t.Fatalf("%d workflow.step_done events for an unlinked step", n)
		}
		// Pressing the button while still unlinked changes nothing.
		k.retryForm(coretest.Attorney, w.Matter, app.ID, doc.ID, nil)
		if again := k.docStep(coretest.Attorney, w.Matter, app.ID); again.Status != "skipped" || again.DocumentFileID != "" || again.ErrorMessage != hintUnlinked {
			t.Fatalf("unlinked step after Generate: %+v", again)
		}
		return app, doc, before
	}
	finish := func(app applicationRec, doc stepRec) string {
		t.Helper()
		k.retryForm(coretest.Attorney, w.Matter, app.ID, doc.ID, nil)
		got := k.docStep(coretest.Attorney, w.Matter, app.ID)
		if got.Status != "done" || got.DocumentFileID == "" || got.ErrorMessage != "" || got.InstallHint != "" {
			t.Fatalf("step after Documents was linked: %+v", got)
		}
		return got.DocumentFileID
	}

	// Never linked.
	app, doc, before := unlinked("Letter before the link")
	if n := d.generates.Load(); n != 0 {
		t.Fatalf("%d generate calls reached an unlinked Documents", n)
	}
	d.link()
	first := finish(app, doc)
	d.wantOneDocument(before, first, w.Matter, doc.ID)

	// The link is removed: the made document stays, and a new step waits.
	d.unlink()
	if kept := k.docStep(coretest.Attorney, w.Matter, app.ID); kept.Status != "done" || kept.DocumentFileID != first {
		t.Fatalf("a finished step changed when the link was removed: %+v", kept)
	}
	app2, doc2, before2 := unlinked("Letter after the link was removed")
	if n := d.generates.Load(); n != 1 {
		t.Fatalf("%d generate calls reached Documents, want 1", n)
	}
	d.link()
	second := finish(app2, doc2)
	if second == first {
		t.Fatal("two steps point to one file")
	}
	if got := d.coreFiles(); got != before2+1 {
		t.Fatalf("the core holds %d more files than before the second step, want 1", got-before2)
	}
	if n := d.count(`SELECT count(*) FROM generated_files`); n != 2 {
		t.Fatalf("Documents holds %d generated files for two steps", n)
	}
}
