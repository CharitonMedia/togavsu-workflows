package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
)

// Document steps and the documents.generate.v1 contract
// (docs/contracts/documents.generate.v1.md).

const (
	// documentsInstallHint is shown when no Documents provider is linked.
	documentsInstallHint = "Documents isn't connected. An admin installs Documents and links it to Workflows on the Modules page."
	// oldDocumentsHint is the text steps saved before 1.0.3 carry.
	oldDocumentsHint = "Install the documents module"
	// documentsScopeHint is shown when a contract permission is not approved.
	documentsScopeHint = "Approve the contract permissions for Workflows and Documents on the Modules page."
	// documentsDownHint is shown when the core or Documents did not answer.
	documentsDownHint = "Documents can't be reached right now. Try again."
	// documentReadyHint is on a step a trigger made, which waits for a person.
	documentReadyHint = "Ready. Press Generate to make this document."
	// documentMadeRefusal refuses a second run of a step that has its file.
	documentMadeRefusal = "This document is already made."
	documentNoFile      = "Documents returned no file"
	documentRefused     = "Documents refused this request."
	// maxProviderMessageRunes caps the provider's refusal text kept on a step.
	maxProviderMessageRunes = maxErrorMessageRunes * ten
)

// missingValue is one value Documents asks for (the contract's "missing" list).
type missingValue struct {
	Token    string          `json:"token"`
	Label    string          `json:"label"`
	Type     string          `json:"type"`
	Required bool            `json:"required"`
	Choices  []missingChoice `json:"choices"`
}

type missingChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Options is what the field's select offers: the choices, or yes and no.
func (m missingValue) Options() []missingChoice {
	if m.Type == "yes_no" {
		return []missingChoice{{Value: "yes", Label: "Yes"}, {Value: "no", Label: "No"}}
	}
	if m.Type == "choice" {
		return m.Choices
	}
	return nil
}

// Name is the form field that carries the value.
func (m missingValue) Name() string { return "input." + m.Token }

// HasFile reports whether a document step has made its file.
func (st AppliedStep) HasFile() bool {
	return st.DocumentFileID != nil && *st.DocumentFileID != ""
}

// FileID is the made document's core file id, or empty.
func (st AppliedStep) FileID() string {
	if st.DocumentFileID == nil {
		return ""
	}
	return *st.DocumentFileID
}

// Runnable is the button a person can press on the step: "Retry" for a failed step
// or a step that waits on what the firm must still supply (a missing assignee, an
// undated milestone), "Generate" for a document step that was skipped or waits, or
// empty.
func (st AppliedStep) Runnable() string {
	if st.HasFile() {
		return ""
	}
	if st.Status == "failed" {
		return "Retry"
	}
	if st.Kind == "document" && (st.Status == "skipped" || st.Status == "open") {
		return "Generate"
	}
	if st.Status == "open" && st.ErrorMessage != "" && st.Kind != "document" && !st.materialized() {
		return "Retry"
	}
	return ""
}

// materialized reports whether the step already made the core record it stands for.
func (st AppliedStep) materialized() bool {
	return (st.TaskID != nil && *st.TaskID != "") ||
		(st.DeadlineID != nil && *st.DeadlineID != "") ||
		(st.CalendarEventID != nil && *st.CalendarEventID != "") ||
		(st.MessageDraftID != nil && *st.MessageDraftID != "")
}

// Waiting reports whether the step's message is a note, not a failure.
func (st AppliedStep) Waiting() bool { return st.Status == "open" }

func annotateDocumentHint(st *AppliedStep) {
	if st.Kind != "document" || (st.Status != "failed" && st.Status != "skipped") {
		return
	}
	if st.ErrorMessage == documentsInstallHint || strings.Contains(st.ErrorMessage, oldDocumentsHint) || st.ErrorMessage == "contract_unlinked" {
		st.InstallHint = documentsInstallHint
		st.ErrorMessage = documentsInstallHint
	}
}

// contractProblem is the text for a contract call the core refused or could not make.
func contractProblem(err error) (status, msg string) {
	switch {
	case isCode(err, "contract_unlinked"):
		return "skipped", documentsInstallHint
	case isCode(err, "scope_denied"):
		return "failed", documentsScopeHint
	}
	return "failed", documentsDownHint
}

func providerMessage(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return documentRefused
	}
	r := []rune(msg)
	if len(r) > maxProviderMessageRunes {
		r = r[:maxProviderMessageRunes]
	}
	return string(r)
}

// documentStep asks Documents for the step's document and records the outcome on the
// step. A refusal is saved there and is not an error, so the matter page redraws with
// the reason. inputs are the values a person typed: they go to Documents and are never
// stored or logged. A step that already has its file is never changed.
func (s *Server) documentStep(ctx context.Context, tok string, matter coreMatter, appliedID string, st Step, assignee, actor string, inputs map[string]string) error {
	now := s.now()
	note := func(status, msg string, missing []missingValue) error {
		var list any
		if len(missing) > zero {
			raw, err := json.Marshal(missing)
			if err != nil {
				return err
			}
			list = string(raw)
		}
		_, err := s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET status = $2, error_message = $3, document_missing = $4::jsonb, assignee_user_id = $5, updated_at = $6
WHERE id = $1 AND document_file_id IS NULL`, appliedID, status, msg, list, assignee, now)
		return err
	}
	if tok == "" {
		// The core publishes a generated file only for a person, so a triggered run waits.
		return note("open", documentReadyHint, nil)
	}
	tpl := ""
	if st.DocumentTemplateID != nil {
		tpl = *st.DocumentTemplateID
	}
	sent := map[string]string{}
	for k, v := range inputs {
		if k != "" && strings.TrimSpace(v) != "" {
			sent[k] = v
		}
	}
	body := map[string]any{"template_id": tpl, "matter_id": matter.ID, "inputs": sent}
	if actor != "" {
		body["on_behalf_of_user_id"] = actor
	}
	var out struct {
		OK     bool `json:"ok"`
		Result struct {
			Files []struct {
				FileID string `json:"file_id"`
			} `json:"files"`
		} `json:"result"`
		Error *struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Missing []missingValue `json:"missing"`
		} `json:"error"`
	}
	// No Idempotency-Key: the core would replay a stored refusal for it. request_id is
	// what stops a second document.
	envelope := map[string]any{"request_id": appliedID, "input": body}
	if err := s.call(ctx, http.MethodPost, "/api/v1/modules/contracts/"+documentsContract+"/generate", tok, envelope, &out); err != nil {
		status, msg := contractProblem(err)
		if status == "failed" {
			s.c.Log.Printf("workflows: document step %s: %s", appliedID, callFailure(err))
		}
		return note(status, msg, nil)
	}
	if !out.OK {
		if out.Error == nil {
			return note("failed", documentRefused, nil)
		}
		if out.Error.Code == "missing_input" {
			return note("failed", providerMessage(out.Error.Message), out.Error.Missing)
		}
		return note("failed", providerMessage(out.Error.Message), nil)
	}
	if len(out.Result.Files) == zero || out.Result.Files[zero].FileID == "" {
		return note("failed", documentNoFile, nil)
	}
	res, err := s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET document_file_id = $2, status = 'done', error_message = '', document_missing = NULL, assignee_user_id = $3, updated_at = $4
WHERE id = $1 AND document_file_id IS NULL`, appliedID, out.Result.Files[zero].FileID, assignee, now)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == int64(zero) {
		return nil
	}
	if err := s.emit(ctx, tok, "workflow.step_done", "applied_step", appliedID, matter.ID, "Document step generated"); err != nil {
		s.c.Log.Printf("workflows: emit workflow.step_done: %v", err)
	}
	return nil
}

// callFailure describes a failed contract call for the log without the request body.
func callFailure(err error) string {
	var ce *coreError
	if errors.As(err, &ce) {
		return "core answered " + itoa(ce.Status) + " " + ce.Code
	}
	return "the call did not complete"
}

// docTemplate is one template Documents offers (list_templates).
type docTemplate struct {
	TemplateID string `json:"template_id"`
	Name       string `json:"name"`
}

// documentTemplates lists the firm's document templates by name. When the list can't
// be read it returns the text to show in its place.
func (s *Server) documentTemplates(ctx context.Context, tok string) ([]docTemplate, string) {
	var out struct {
		OK     bool `json:"ok"`
		Result struct {
			Templates []docTemplate `json:"templates"`
		} `json:"result"`
	}
	envelope := map[string]any{"request_id": newID(), "input": map[string]any{}}
	if err := s.call(ctx, http.MethodPost, "/api/v1/modules/contracts/"+documentsContract+"/list_templates", tok, envelope, &out); err != nil {
		_, msg := contractProblem(err)
		return nil, msg
	}
	if !out.OK {
		return nil, documentsDownHint
	}
	list := out.Result.Templates
	sort.SliceStable(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
	return list, ""
}

// retryInput is the body of POST /api/steps/{id}/retry.
type retryInput struct {
	Inputs map[string]string `json:"inputs" doc:"Values Documents asked for (document_missing), by token; a form sends fields named input.<token>"`
}

// retryInputs reads the values a person typed for a document step from a JSON body or
// from form fields named input.<token>. Blank values are left out.
func retryInputs(r *http.Request) (map[string]string, error) {
	var in retryInput
	if err := bind(r, &in); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for k, v := range in.Inputs {
		if k != "" && strings.TrimSpace(v) != "" {
			out[k] = v
		}
	}
	for name, vals := range r.Form {
		tok, ok := strings.CutPrefix(name, "input.")
		if !ok || tok == "" || len(vals) == zero || strings.TrimSpace(vals[zero]) == "" {
			continue
		}
		out[tok] = vals[zero]
	}
	return out, nil
}
