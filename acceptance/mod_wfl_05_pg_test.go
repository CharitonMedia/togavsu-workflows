package acceptance

import (
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// MOD-WFL-05 A message step makes a draft by default; an auto-send step sends through
// fake core mail.
func TestMODWFL05MessageDraftAndAutoSend(t *testing.T) {
	k := installed(t)
	k.needs("CORE-30")
	k.needs("CORE-04") // POST /api/v1/mail/messages
	w := k.world()

	tm := k.createTemplate(coretest.Admin, "Message steps")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "message", "title": "Draft intro", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"message_subject": "Hello Avery", "message_body": "We opened Sample v. Placeholder.",
		"message_auto_send": false, "position": 0,
	})
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "message", "title": "Auto welcome", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"message_subject": "Auto welcome Avery", "message_body": "Sent without a person.",
		"message_auto_send": true, "position": 1,
	})

	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	steps := k.applicationSteps(coretest.Attorney, w.Matter, app.ID)
	draftStep := stepByTitle(steps, "Draft intro")
	autoStep := stepByTitle(steps, "Auto welcome")
	if draftStep.MessageDraftID == "" {
		t.Fatalf("draft step has no message_draft_id: %+v", draftStep)
	}
	if autoStep.Status == "failed" {
		t.Fatalf("auto-send failed: %s", autoStep.ErrorMessage)
	}

	drafts := k.messageDrafts(coretest.Attorney, w.Matter)
	var draft *draftRec
	for i := range drafts {
		d := &drafts[i]
		if d.ID == draftStep.MessageDraftID {
			draft = d
		}
	}
	if draft == nil || draft.Status != "draft" {
		t.Fatalf("default message not a draft: %+v", drafts)
	}
	if !strings.Contains(draft.Body, "Sample v. Placeholder") {
		t.Fatalf("draft body: %+v", draft)
	}

	k.DeliverMail()
	drafts = k.messageDrafts(coretest.Attorney, w.Matter)
	autoSent := false
	for _, d := range drafts {
		if strings.Contains(d.Subject, "Auto welcome") && d.Status == "sent" {
			autoSent = true
		}
	}
	foundAuto := false
	for _, msg := range k.Mail.Messages() {
		if strings.Contains(msg.Data, "Auto welcome Avery") || strings.Contains(msg.Data, "Sent without a person") {
			foundAuto = true
		}
	}
	if !foundAuto {
		t.Fatalf("auto-send must land in fake core mail; autoSent=%v status=%q drafts=%+v mail=%+v",
			autoSent, autoStep.Status, drafts, k.Mail.Messages())
	}
	if !autoSent && autoStep.Status != "done" {
		t.Fatalf("auto-send step not marked sent/done: %+v", autoStep)
	}

	k.sendDraft(coretest.Attorney, w.Matter, draft.ID)
	k.DeliverMail()
	got := false
	for _, msg := range k.Mail.Messages() {
		if strings.Contains(msg.Data, "Hello Avery") || strings.Contains(msg.Data, "We opened Sample v. Placeholder") {
			got = true
		}
	}
	if !got {
		t.Fatalf("sent draft not in mail stand-in: %+v", k.Mail.Messages())
	}
	after := k.messageDrafts(coretest.Attorney, w.Matter)
	for _, d := range after {
		if d.ID == draft.ID && d.Status != "sent" {
			t.Fatalf("draft status after send: %+v", d)
		}
	}
}

// Failure: sending an unknown draft is refused.
func TestMODWFL05SendUnknownDraftFails(t *testing.T) {
	k := installed(t)
	w := k.world()
	r := k.do(coretest.Attorney, "POST", "/api/message-drafts/00000000-0000-7000-8000-000000000066/send", w.Matter, nil)
	if r.Code < 400 {
		t.Fatalf("unknown draft send accepted: %d %s", r.Code, r.Body)
	}
}
