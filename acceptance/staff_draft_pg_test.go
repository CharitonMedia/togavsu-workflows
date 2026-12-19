package acceptance

import (
	"net/http"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// Staff see and send a message draft assigned to the responsible attorney, the same way
// the attorney does. Someone outside the firm's side can't send it.
func TestStaffSendDraftAssignedToSomeoneElse(t *testing.T) {
	k := installed(t)
	w := k.world()
	tm := k.createTemplate(coretest.Admin, "Staff send")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{"kind": "message", "title": "Draft intro", "milestone_key": "matter_opened", "offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney", "message_subject": "Hello Avery", "message_body": "Sample matter update", "position": 0})
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	step := stepByKind(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "message")
	if step.MessageDraftID == "" {
		t.Fatalf("no draft made: %+v", step)
	}
	path := "/api/message-drafts/" + step.MessageDraftID + "/send"

	drafts := k.messageDrafts(coretest.Staff, w.Matter)
	if len(drafts) != 1 || drafts[0].ID != step.MessageDraftID || drafts[0].Status != "draft" {
		t.Fatalf("staff drafts: %+v", drafts)
	}
	page := k.want(k.do(coretest.Staff, "GET", "/matter?matter_id="+w.Matter, w.Matter, nil), http.StatusOK)
	if !strings.Contains(page.Body, path) || !strings.Contains(page.Body, ">Send</button>") {
		t.Fatal("staff Workflow tab has no Send for the attorney's draft")
	}

	// An accountant is refused and the draft stays unsent.
	if r := k.do(coretest.Accountant, "POST", path, w.Matter, nil); r.Code == http.StatusOK {
		t.Fatalf("accountant sent the draft: %d %s", r.Code, r.Body)
	}
	if d := k.messageDrafts(coretest.Attorney, w.Matter); len(d) != 1 || d[0].Status != "draft" {
		t.Fatalf("draft after a refused send: %+v", d)
	}

	k.want(k.do(coretest.Staff, "POST", path, w.Matter, nil), http.StatusOK)
	after := stepByKind(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "message")
	if after.Status != "done" {
		t.Fatalf("staff send did not complete the step: %+v", after)
	}
	k.DeliverMail()
	if n := len(k.Mail.Messages()); n != 1 {
		t.Fatalf("mail count=%d", n)
	}
}
