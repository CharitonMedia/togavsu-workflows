package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	workflows "github.com/CharitonMedia/togavsu-workflows"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	host := r.URL.Hostname()
	if host != "localhost" {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return nil, fmt.Errorf("test refuses nonlocal host")
		}
	}
	return f(r)
}

func eventPayload(id, action, record, matter string) string {
	b, _ := json.Marshal(map[string]string{"id": id, "action": action, "record_id": record, "matter_id": matter})
	return string(b)
}

func TestFailedEventRedeliveryAndAttemptCap(t *testing.T) {
	k := installed(t)
	w := k.world()
	k.Wall(w.Matter, k.Attorney)
	payload := eventPayload("unreadable-matter", "matter.updated", w.Matter, w.Matter)
	for attempt := 1; attempt <= workflows.EventAttemptLimit; attempt++ {
		status := k.postEvent(payload)
		if attempt < workflows.EventAttemptLimit && status < 500 {
			t.Fatalf("attempt %d: status %d, want retry", attempt, status)
		}
		if attempt == workflows.EventAttemptLimit && status != http.StatusOK {
			t.Fatalf("cap status %d", status)
		}
		var attempts int
		var state string
		if err := k.ModuleDB("workflows").QueryRow(`SELECT attempts, status FROM received_events WHERE event_id = $1`, "unreadable-matter").Scan(&attempts, &state); err != nil {
			t.Fatal(err)
		}
		if attempts != attempt {
			t.Fatalf("attempts=%d want %d", attempts, attempt)
		}
		if attempt == workflows.EventAttemptLimit && state != "failed" {
			t.Fatalf("state %q", state)
		}
	}
	k.want(k.do(coretest.Attorney, "GET", "/api/runs", "", nil), http.StatusOK)
	runs := k.want(k.do(coretest.Attorney, "GET", "/api/runs?matter_id="+w.Matter, "", nil), http.StatusOK)
	if !strings.Contains(runs.Body, `"result":"failed"`) {
		t.Fatalf("failed event not shown: %s", runs.Body)
	}
	page := k.want(k.do(coretest.Attorney, "GET", "/tasks", "", nil), http.StatusOK)
	if !strings.Contains(page.Body, "Failed workflow runs") {
		t.Fatal("staff screen has no failed runs")
	}
	if status := k.postEvent(payload); status != http.StatusOK {
		t.Fatalf("terminal event redelivery=%d", status)
	}
	if n := k.moduleCount(`SELECT attempts FROM received_events WHERE event_id=$1`, "unreadable-matter"); n != workflows.EventAttemptLimit {
		t.Fatalf("terminal event attempted again: %d", n)
	}
	if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id=$1`, w.Matter); n != 0 {
		t.Fatalf("unreadable event applied %d workflows", n)
	}
}

func TestWalledMilestoneMoveRefusesStaffAndNeverCompletesDeadline(t *testing.T) {
	k := installed(t)
	w := k.worldOpened("2026-03-02")
	tm := k.createTemplate(coretest.Admin, "Walled deadlines")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{"kind": "deadline", "title": "Sample deadline", "milestone_key": "matter_opened", "offset_days": 1, "offset_unit": "calendar", "assignee_rule": "responsible_attorney", "position": 0})
	k.Wall(w.Matter, k.Attorney)
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	step := stepByKind(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "deadline")
	path := "/api/applications/" + app.ID + "/milestones/matter_opened/move"
	k.want(k.do(coretest.Staff, "POST", path, "", map[string]string{"occurs_on": "2026-03-05"}), http.StatusNotFound)
	k.want(k.do(coretest.Attorney, "POST", path, w.Matter, map[string]string{"occurs_on": "2026-03-05"}), http.StatusOK)
	payload := eventPayload("walled-deadline-update", "deadline.updated", step.DeadlineID, w.Matter)
	if status := k.postEvent(payload); status < 500 {
		t.Fatalf("unreadable deadline acknowledged: %d", status)
	}
	after := stepByKind(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "deadline")
	if after.Status != "open" || after.DueOn != "2026-03-06" {
		t.Fatalf("deadline after move/update: %+v", after)
	}
}

func TestRunsWallFilterBeforePageLimit(t *testing.T) {
	k := installed(t)
	db := k.ModuleDB("workflows")
	for i := 0; i < 60; i++ {
		for _, mid := range []string{k.Open, k.Walled} {
			if _, err := db.Exec(`INSERT INTO runs(id,matter_id,result,started_at,finished_at) VALUES ($1,$2,'failed',$3,$3)`, fmt.Sprintf("run-%s-%d", mid, i), mid, time.Now().Add(time.Duration(i)*time.Second)); err != nil {
				t.Fatal(err)
			}
		}
	}
	r := k.want(k.do(coretest.Staff, "GET", "/api/runs?limit=7&offset=4", "", nil), http.StatusOK)
	var out listResp[map[string]any]
	k.decode(r, &out)
	if len(out.Data) != 7 {
		t.Fatalf("runs page size=%d want 7", len(out.Data))
	}
	for _, run := range out.Data {
		if run["matter_id"] != k.Open {
			t.Fatalf("wall leak: %+v", run)
		}
	}
}

func TestFailedDraftSendKeepsStepOpenAndCanSendAgain(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	k := installedWithTransport(t, transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/mail/messages" && fail.Load() {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"code":"unavailable"}`))}, nil
		}
		return http.DefaultTransport.RoundTrip(r)
	}))
	w := k.world()
	tm := k.createTemplate(coretest.Admin, "Draft retry")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{"kind": "message", "title": "Draft intro", "milestone_key": "matter_opened", "offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney", "message_subject": "Hello Avery", "message_body": "Sample matter update", "position": 0})
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	step := stepByKind(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "message")
	path := "/api/message-drafts/" + step.MessageDraftID + "/send"
	if r := k.do(coretest.Attorney, "POST", path, w.Matter, nil); r.Code < 500 {
		t.Fatalf("send failure status %d", r.Code)
	}
	after := stepByKind(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "message")
	if after.Status != "open" {
		t.Fatalf("failed send completed step: %+v", after)
	}
	drafts := k.messageDrafts(coretest.Attorney, w.Matter)
	if len(drafts) != 1 || drafts[0].Status != "failed" {
		t.Fatalf("failed draft: %+v", drafts)
	}
	page := k.want(k.do(coretest.Attorney, "GET", "/matter?matter_id="+w.Matter, w.Matter, nil), http.StatusOK)
	if !strings.Contains(page.Body, path) || !strings.Contains(page.Body, ">Send</button>") {
		t.Fatal("failed draft has no Send action")
	}
	fail.Store(false)
	k.want(k.do(coretest.Attorney, "POST", path, w.Matter, nil), http.StatusOK)
	after = stepByKind(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "message")
	if after.Status != "done" {
		t.Fatalf("successful send did not complete step: %+v", after)
	}
	k.DeliverMail()
	if len(k.Mail.Messages()) != 1 {
		t.Fatalf("mail count=%d", len(k.Mail.Messages()))
	}
}

func TestMessageWithoutClientFailsOnlyStepAndOffersRetry(t *testing.T) {
	k := installed(t)
	w := k.world()
	// A fresh synthetic matter deliberately has no party until Retry.
	w.Matter = k.id(k.Admin.Must(http.StatusCreated, "POST", "/api/v1/matters", map[string]any{"name": "Sample v. Placeholder without client", "practice_area_id": k.PracticeArea, "billing_type": "hourly", "opened_on": "2026-03-02", "responsible_attorney_user_id": k.Attorney.ID}))
	tm := k.createTemplate(coretest.Admin, "Missing client")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{"kind": "message", "title": "Intro", "milestone_key": "matter_opened", "offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney", "message_subject": "Hello Avery", "message_body": "Sample", "position": 0})
	k.addStep(coretest.Admin, tm.ID, map[string]any{"kind": "task", "title": "Proceed with review", "milestone_key": "matter_opened", "offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney", "position": 1})
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	steps := k.applicationSteps(coretest.Attorney, w.Matter, app.ID)
	msg, task := stepByKind(steps, "message"), stepByKind(steps, "task")
	if msg.Status != "failed" || !strings.Contains(msg.ErrorMessage, "no client party contact") || task.TaskID == "" {
		t.Fatalf("steps=%+v", steps)
	}
	page := k.want(k.do(coretest.Attorney, "GET", "/matter?matter_id="+w.Matter+"&application_id="+app.ID, w.Matter, nil), http.StatusOK)
	if !strings.Contains(page.Body, "Retry") || !strings.Contains(page.Body, "no client party contact") {
		t.Fatal("staff missing reason or Retry")
	}
	k.Admin.Must(http.StatusCreated, "POST", "/api/v1/matter-parties", map[string]any{"matter_id": w.Matter, "contact_id": w.Avery, "role": "client", "primary": true})
	k.want(k.do(coretest.Attorney, "POST", "/api/steps/"+msg.ID+"/retry", w.Matter, nil), http.StatusOK)
	if after := stepByKind(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "message"); after.MessageDraftID == "" || after.Status != "open" {
		t.Fatalf("retry=%+v", after)
	}
}

func TestTasksOnClosedMattersRemainVisible(t *testing.T) {
	k := installed(t)
	w := k.world()
	k.createTask(coretest.Attorney, w.Matter, "Review closed Sample matter", k.Attorney.ID, "2026-03-02")
	k.Admin.Must(http.StatusOK, "POST", "/api/v1/matters/"+w.Matter+"/close", map[string]string{"closed_on": "2026-11-19"})
	if !tasksMention(k.listTasks(coretest.Attorney, ""), w.Matter, "Review closed Sample matter") {
		t.Fatal("closed matter task disappeared")
	}
}

// Local transport fixtures exercise field combinations independently of the
// composed-core background-read coverage in triggers_pg_test.go.
func TestReadableDeadlineAndCalendarTriggerFields(t *testing.T) {
	for _, kind := range []string{"deadline", "calendar"} {
		t.Run(kind, func(t *testing.T) {
			var match atomic.Bool
			var matter string
			k := installedWithTransport(t, transportFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method == "GET" && (r.URL.Path == "/api/v1/deadlines/read-fixture" || r.URL.Path == "/api/v1/calendar-events/read-fixture") {
					status, calKind := "open", "other"
					if match.Load() {
						status, calKind = "done", "client_meeting"
					}
					b, _ := json.Marshal(map[string]string{"id": "read-fixture", "matter_id": matter, "status": status, "kind": calKind})
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(b)))}, nil
				}
				return http.DefaultTransport.RoundTrip(r)
			}))
			w := k.world()
			matter = w.Matter
			tm := k.createTemplate(coretest.Admin, "Read fixture "+kind)
			k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
			k.addStep(coretest.Admin, tm.ID, map[string]any{"kind": "task", "title": "After matching field", "milestone_key": "matter_opened", "offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney", "position": 0})
			action, field, value := "deadline.updated", "status", "done"
			if kind == "calendar" {
				action, field, value = "calendar_event.created", "kind", "client_meeting"
			}
			k.addTrigger(coretest.Admin, tm.ID, map[string]any{"event_action": action, "field_path": field, "field_value": value, "mode": "apply_workflow", "active": true})
			if status := k.postEvent(eventPayload("nonmatching", action, "read-fixture", w.Matter)); status != http.StatusOK {
				t.Fatalf("nonmatching status=%d", status)
			}
			if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id=$1`, w.Matter); n != 0 {
				t.Fatalf("nonmatching field fired %d workflows", n)
			}
			match.Store(true)
			if status := k.postEvent(eventPayload("matching", action, "read-fixture", w.Matter)); status != http.StatusOK {
				t.Fatalf("matching status=%d", status)
			}
			if n := k.moduleCount(`SELECT count(*) FROM applications WHERE matter_id=$1`, w.Matter); n != 1 {
				t.Fatalf("matching field applied %d", n)
			}
		})
	}
}

func TestDeadlineAndCalendarRetryReuseCoreCreate(t *testing.T) {
	for _, kind := range []string{"deadline", "calendar_event"} {
		t.Run(kind, func(t *testing.T) {
			var fail atomic.Bool
			fail.Store(true)
			var calls atomic.Int32
			var recordID string
			var firstKey, firstBody string
			endpoint := "/api/v1/deadlines"
			if kind == "calendar_event" {
				endpoint = "/api/v1/calendar-events"
			}
			k := installedWithTransport(t, transportFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method == "POST" && r.URL.Path == endpoint {
					raw, err := io.ReadAll(r.Body)
					if err != nil {
						return nil, err
					}
					r.Body = io.NopCloser(strings.NewReader(string(raw)))
					calls.Add(1)
					if firstKey == "" {
						firstKey, firstBody = r.Header.Get("Idempotency-Key"), string(raw)
					} else if r.Header.Get("Idempotency-Key") != firstKey || string(raw) != firstBody {
						return nil, fmt.Errorf("retry changed create request")
					}
					resp, err := http.DefaultTransport.RoundTrip(r)
					if err != nil {
						return nil, err
					}
					if fail.Swap(false) {
						bytes, err := io.ReadAll(resp.Body)
						resp.Body.Close()
						if err != nil {
							return nil, err
						}
						var created struct{ ID string }
						if err := json.Unmarshal(bytes, &created); err != nil {
							return nil, err
						}
						recordID = created.ID
						resp.Body = io.NopCloser(strings.NewReader("lost create response"))
					}
					return resp, nil
				}
				return http.DefaultTransport.RoundTrip(r)
			}))
			w := k.worldOpened("2026-03-02")
			tm := k.createTemplate(coretest.Admin, "Create retry "+kind)
			k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
			input := map[string]any{"kind": kind, "title": "Sample create retry", "milestone_key": "matter_opened", "offset_days": 1, "offset_unit": "calendar", "assignee_rule": "responsible_attorney", "position": 0}
			if kind == "calendar_event" {
				input["calendar_kind"] = "client_meeting"
			}
			k.addStep(coretest.Admin, tm.ID, input)
			app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
			st := stepByKind(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), kind)
			if st.Status != "failed" || recordID == "" {
				t.Fatalf("did not simulate lost response: %+v id=%s", st, recordID)
			}
			k.want(k.do(coretest.Attorney, "POST", "/api/steps/"+st.ID+"/retry", w.Matter, nil), http.StatusOK)
			after := stepByKind(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), kind)
			got := after.DeadlineID
			if kind == "calendar_event" {
				got = after.CalendarEventID
			}
			if got != recordID || calls.Load() != 2 || after.Status != "open" {
				t.Fatalf("retry duplicated or failed: got=%s want=%s calls=%d step=%+v", got, recordID, calls.Load(), after)
			}
		})
	}
}

func TestTriggeredAutoSendUsesMailAndUnreadablePartiesStayUnresolved(t *testing.T) {
	for _, mode := range []string{"apply_workflow", "run_step", "unreadable"} {
		t.Run(mode, func(t *testing.T) {
			var matter, client string
			var sent atomic.Int32
			k := installedWithTransport(t, transportFunc(func(r *http.Request) (*http.Response, error) {
				if mode == "unreadable" && r.Method == "GET" && r.URL.Path == "/api/v1/matter-parties" && r.Header.Get("X-Togavsu-Context-Token") == "" {
					return &http.Response{StatusCode: http.StatusForbidden, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"code":"forbidden"}`))}, nil
				}
				if r.Method == "POST" && r.URL.Path == "/api/v1/mail/messages" {
					raw, err := io.ReadAll(r.Body)
					if err != nil {
						return nil, err
					}
					var msg struct {
						MatterID string   `json:"matter_id"`
						To       []string `json:"to_contact_ids"`
					}
					if err := json.Unmarshal(raw, &msg); err != nil {
						return nil, err
					}
					if r.Header.Get("X-Togavsu-Context-Token") != "" || msg.MatterID != matter || len(msg.To) != 1 || msg.To[0] != client {
						return nil, fmt.Errorf("wrong service mail envelope")
					}
					sent.Add(1)
					r.Body = io.NopCloser(strings.NewReader(string(raw)))
				}
				return http.DefaultTransport.RoundTrip(r)
			}))
			w := k.world()
			matter, client = w.Matter, w.Avery
			tm := k.createTemplate(coretest.Admin, "Triggered message")
			k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
			k.addStep(coretest.Admin, tm.ID, map[string]any{"kind": "message", "title": "Auto intro", "milestone_key": "matter_opened", "offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney", "message_subject": "Hello Avery", "message_body": "Sample matter update", "message_auto_send": true, "position": 0})
			stepID := k.currentVersionStepID(coretest.Admin, tm.ID)
			k.addStep(coretest.Admin, tm.ID, map[string]any{"kind": "task", "title": "Other work proceeds", "milestone_key": "matter_opened", "offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney", "position": 1})
			triggerMode := mode
			if mode == "unreadable" {
				triggerMode = "apply_workflow"
			}
			input := map[string]any{"event_action": "matter.updated", "field_path": "status", "field_value": "open", "mode": triggerMode, "active": true}
			if mode == "run_step" {
				input["step_id"] = stepID
			}
			k.addTrigger(coretest.Admin, tm.ID, input)
			status := k.postEvent(eventPayload("triggered-auto-send", "matter.updated", matter, matter))
			if mode == "unreadable" {
				if status != http.StatusInternalServerError || sent.Load() != 0 {
					t.Fatalf("unreadable parties: status=%d sent=%d", status, sent.Load())
				}
				if n := k.moduleCount(`SELECT count(*) FROM applied_steps WHERE kind='message' AND status='failed'`); n != 1 {
					t.Fatalf("unreadable message not failed: %d", n)
				}
				if n := k.moduleCount(`SELECT count(*) FROM firm_tasks WHERE matter_id=$1`, matter); n != 1 {
					t.Fatalf("other apply steps did not proceed: %d", n)
				}
				if n := k.moduleCount(`SELECT count(*) FROM received_events WHERE event_id='triggered-auto-send' AND status='unresolved'`); n != 1 {
					t.Fatal("event not unresolved")
				}
				return
			}
			if status != http.StatusOK || sent.Load() != 1 {
				t.Fatalf("triggered auto-send: status=%d sent=%d", status, sent.Load())
			}
			if n := k.moduleCount(`SELECT count(*) FROM applied_steps WHERE kind='message' AND status='done'`); n != 1 {
				t.Fatalf("auto-send message not done: %d", n)
			}
			k.DeliverMail()
			found := false
			for _, msg := range k.Mail.Messages() {
				if strings.Contains(msg.Data, "Hello Avery") && strings.Contains(msg.Data, "Sample matter update") {
					found = true
				}
			}
			if !found {
				t.Fatal("triggered service mail did not reach fake core mail")
			}
			if status := k.postEvent(eventPayload("triggered-auto-send", "matter.updated", matter, matter)); status != http.StatusOK || sent.Load() != 1 {
				t.Fatalf("duplicate event: status=%d mail calls=%d", status, sent.Load())
			}
		})
	}
}

func TestScheduledRemindersUseFirmDateAndRetryFailures(t *testing.T) {
	var clock atomic.Int64
	clock.Store(time.Date(2026, 11, 19, 1, 30, 0, 0, time.UTC).UnixNano()) // Nov 18, 19:30 Chicago
	var settingsCalls atomic.Int32
	var notifications atomic.Int32
	var fail atomic.Bool
	fail.Store(true)
	cycles := make(chan struct{}, 10)
	k := newKitWithTransport(t, transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == "POST" && r.URL.Path == "/api/v1/notifications" {
			notifications.Add(1)
			if fail.Swap(false) {
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"code":"unavailable"}`))}, nil
			}
			return &http.Response{StatusCode: http.StatusCreated, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}
		resp, err := http.DefaultTransport.RoundTrip(r)
		if r.Method == "GET" && r.URL.Path == "/api/v1/modules/workflows/settings" && settingsCalls.Add(1)%2 == 0 {
			cycles <- struct{}{}
		}
		return resp, err
	}), func() time.Time { return time.Unix(0, clock.Load()) })
	k.Install(k.signed)
	k.ApproveAll("workflows")
	w := k.world()
	k.setModuleSetting("task_due_reminder_hours", "1")
	k.setModuleSetting("task_reminder_poll_seconds", "1")
	task := k.createTask(coretest.Attorney, w.Matter, "Review Sample matter", k.Attorney.ID, "2026-11-18")
	future := k.createTask(coretest.Attorney, w.Matter, "Review tomorrow", k.Attorney.ID, "2026-11-19")
	walled := k.createTask(coretest.Attorney, k.Walled, "Walled Sample reminder", k.Attorney.ID, "2026-11-18")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); k.server.RunReminders(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	<-cycles
	if n := notifications.Load(); n != 0 {
		t.Fatalf("UTC sent too early at 19:30 Chicago: %d", n)
	}
	clock.Store(time.Date(2026, 11, 19, 5, 30, 0, 0, time.UTC).UnixNano()) // Nov 18, 23:30 Chicago
	<-cycles
	if n := notifications.Load(); n != 1 {
		t.Fatalf("first reminder attempts=%d", n)
	}
	if n := k.moduleCount(`SELECT count(*) FROM firm_tasks WHERE id=$1 AND reminded_at IS NOT NULL`, task.ID); n != 0 {
		t.Fatal("failed notification marked reminded")
	}
	<-cycles
	if n := notifications.Load(); n != 2 {
		t.Fatalf("retry attempts=%d", n)
	}
	if n := k.moduleCount(`SELECT count(*) FROM firm_tasks WHERE id=$1 AND reminded_at IS NOT NULL`, task.ID); n != 1 {
		t.Fatal("successful notification not marked")
	}
	if n := k.moduleCount(`SELECT count(*) FROM firm_tasks WHERE id=$1 AND reminded_at IS NOT NULL`, future.ID); n != 0 {
		t.Fatal("next firm date sent too early")
	}
	if n := k.moduleCount(`SELECT count(*) FROM firm_tasks WHERE id=$1 AND reminded_at IS NOT NULL`, walled.ID); n != 0 {
		t.Fatal("unreadable walled matter was reminded")
	}
	if !strings.Contains(k.logs.String(), "task reminders unresolved; retrying") {
		t.Fatal("reminder failure not logged")
	}
}

func TestScheduledRemindersDeliverInFirmTimeZone(t *testing.T) {
	now := time.Date(2026, 11, 19, 1, 30, 0, 0, time.UTC) // Nov 18, 19:30 Chicago
	var settingsCalls, profileReads, notifications int
	var cancel context.CancelFunc
	k := newKitWithTransport(t, transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == "GET" && r.URL.Path == "/api/v1/firm-profile" {
			profileReads++
			if r.Header.Get("X-Togavsu-Context-Token") != "" {
				return nil, fmt.Errorf("reminder must read firm profile as a service principal")
			}
		}
		if r.Method == "POST" && r.URL.Path == "/api/v1/notifications" {
			notifications++
		}
		resp, err := http.DefaultTransport.RoundTrip(r)
		if cancel != nil && r.Method == "GET" && r.URL.Path == "/api/v1/modules/workflows/settings" {
			settingsCalls++
			if settingsCalls == 2 { // window setting, then cadence setting after the poll
				cancel()
			}
		}
		return resp, err
	}), func() time.Time { return now })
	k.Install(k.signed)
	k.ApproveAll(workflows.ID)
	w := k.world()
	k.setModuleSetting("task_due_reminder_hours", "1")
	task := k.createTask(coretest.Attorney, w.Matter, "Review Sample matter", k.Attorney.ID, "2026-11-18")
	future := k.createTask(coretest.Attorney, w.Matter, "Review tomorrow", k.Attorney.ID, "2026-11-19")
	poll := func() {
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		cancel, settingsCalls = stop, 0
		k.server.RunReminders(ctx)
		cancel = nil
	}
	poll()
	if notifications != 0 {
		t.Fatal("reminder sent too early at 19:30 Chicago")
	}
	now = time.Date(2026, 11, 19, 5, 30, 0, 0, time.UTC) // Nov 18, 23:30 Chicago
	poll()
	if notifications != 1 {
		t.Fatalf("reminder delivery attempts=%d, want 1", notifications)
	}
	var remindedAt time.Time
	if err := k.ModuleDB(workflows.ID).QueryRow(`SELECT reminded_at FROM firm_tasks WHERE id=$1`, task.ID).Scan(&remindedAt); err != nil {
		t.Fatal(err)
	}
	if !remindedAt.Equal(now) {
		t.Fatalf("reminded_at=%s, want %s", remindedAt, now)
	}
	if n := k.moduleCount(`SELECT count(*) FROM firm_tasks WHERE id=$1 AND reminded_at IS NOT NULL`, future.ID); n != 0 {
		t.Fatal("next firm date sent too early")
	}
	poll()
	if notifications != 1 || profileReads != 3 {
		t.Fatalf("repeat poll: notifications=%d profile reads=%d", notifications, profileReads)
	}
	var notices listResp[struct {
		Kind   string `json:"kind"`
		Title  string `json:"title"`
		UserID string `json:"user_id"`
		Link   string `json:"link"`
	}]
	response := k.want(k.coreJSON(coretest.Attorney, "/api/v1/notifications", &notices), http.StatusOK)
	var delivered int
	for _, n := range notices.Data {
		if n.Kind == "workflows.task_due" && n.Title == "Task due soon: Review Sample matter" && n.UserID == k.Attorney.ID && n.Link == "/modules/workflows/tasks" {
			delivered++
		}
	}
	if delivered != 1 {
		t.Fatalf("assignee received %d matching core notifications, want 1: %s", delivered, response.Body)
	}
	if logs := k.logs.String(); strings.Contains(logs, "task reminders unresolved") {
		t.Fatalf("reminder failed against composed core: %s", logs)
	}
}

func TestScheduledRemindersRefuseMissingOrInvalidFirmTimeZone(t *testing.T) {
	for _, tc := range []struct {
		name, profile string
	}{
		{"missing", `{}`},
		{"empty", `{"time_zone":""}`},
		{"invalid", `{"time_zone":"invalid/time_zone"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var settingsCalls, notifications int
			var cancel context.CancelFunc
			k := installedWithTransport(t, transportFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method == "GET" && r.URL.Path == "/api/v1/firm-profile" {
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.profile))}, nil
				}
				if r.Method == "POST" && r.URL.Path == "/api/v1/notifications" {
					notifications++
				}
				resp, err := http.DefaultTransport.RoundTrip(r)
				if cancel != nil && r.Method == "GET" && r.URL.Path == "/api/v1/modules/workflows/settings" {
					settingsCalls++
					if settingsCalls == 2 {
						cancel()
					}
				}
				return resp, err
			}))
			task := k.createTask(coretest.Attorney, k.Open, "Unresolved Sample reminder", k.Attorney.ID, "2026-03-02")
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			cancel = stop
			k.server.RunReminders(ctx)
			cancel = nil
			if notifications != 0 {
				t.Fatal("unusable firm time zone sent a notification")
			}
			if !strings.Contains(k.logs.String(), "task reminders unresolved; retrying") {
				t.Fatal("missing core time-zone failure log")
			}
			if n := k.moduleCount(`SELECT count(*) FROM firm_tasks WHERE id=$1 AND reminded_at IS NULL AND reminder_failed_version IS NULL AND reminder_error=''`, task.ID); n != 1 {
				t.Fatal("unusable time zone changed reminder state")
			}
		})
	}
}

func TestDownMigrationsRestoreAndRemoveModuleSchema(t *testing.T) {
	k := installed(t)
	files, err := workflows.Files()
	if err != nil {
		t.Fatal(err)
	}
	db := k.ModuleDB(workflows.ID)
	for _, name := range []string{"0004_reminder_failures.sql", "0003_reliability.sql", "0002_views.sql", "0001_schema.sql"} {
		if name == "0001_schema.sql" {
			// Pending CORE-01: 0002's DROP VIEW must remain commented while the
			// manifest checker tokenizes Down. Verify the view was preserved, then
			// perform the documented manual rollback step before dropping its table.
			if n := k.moduleCount(`SELECT count(*) FROM information_schema.views WHERE table_schema=current_schema() AND table_name='tasks'`); n != 1 {
				t.Fatal("0002 Down unexpectedly removed the published view")
			}
			if _, err := db.Exec(`DROP VIEW IF EXISTS tasks`); err != nil {
				t.Fatal(err)
			}
		}
		parts := strings.Split(string(files["migrations/"+name]), "-- +goose Down")
		if len(parts) != 2 {
			t.Fatalf("missing Down: %s", name)
		}
		if _, err := db.Exec(parts[1]); err != nil {
			t.Fatalf("Down %s: %v", name, err)
		}
	}
	if n := k.moduleCount(`SELECT count(*) FROM information_schema.tables WHERE table_schema=current_schema() AND table_name IN ('templates','template_versions','milestones','steps','triggers','applications','matter_milestones','applied_steps','firm_tasks','task_comments','message_drafts','runs','received_events','tasks')`); n != 0 {
		t.Fatalf("Down left %d module relations", n)
	}
}

func TestMessageRoleChecksRejectInvalidRole(t *testing.T) {
	k := installed(t)
	tm := k.createTemplate(coretest.Admin, "Validated message roles")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{"kind": "message", "title": "Client draft", "milestone_key": "matter_opened", "offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney", "message_subject": "Hello Avery", "message_body": "Sample", "position": 0})
	stepID := k.currentVersionStepID(coretest.Admin, tm.ID)
	if _, err := k.ModuleDB(workflows.ID).Exec(`UPDATE steps SET message_to_role='unknown-role' WHERE id=$1`, stepID); err == nil {
		t.Fatal("steps message role CHECK missing")
	}
	w := k.world()
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	st := stepByKind(k.applicationSteps(coretest.Attorney, w.Matter, app.ID), "message")
	if _, err := k.ModuleDB(workflows.ID).Exec(`UPDATE applied_steps SET message_to_role='unknown-role' WHERE id=$1`, st.ID); err == nil {
		t.Fatal("applied_steps message role CHECK missing")
	}
}

func TestLegacyFailedEventReentersBoundedRetry(t *testing.T) {
	k := installed(t)
	w := k.world()
	k.Wall(w.Matter, k.Attorney)
	if _, err := k.ModuleDB(workflows.ID).Exec(`INSERT INTO received_events(event_id,action,record_id,matter_id,status,received_at) VALUES ('legacy-failure','matter.updated',$1,$1,'failed',$2)`, w.Matter, time.Now()); err != nil {
		t.Fatal(err)
	}
	if status := k.postEvent(eventPayload("legacy-failure", "matter.updated", w.Matter, w.Matter)); status != http.StatusInternalServerError {
		t.Fatalf("legacy failed event not retried: %d", status)
	}
	if n := k.moduleCount(`SELECT attempts FROM received_events WHERE event_id='legacy-failure' AND status='unresolved'`); n != 1 {
		t.Fatalf("legacy event attempts=%d", n)
	}
}

func TestMissingCoreRecordStillStopsAtAttemptCap(t *testing.T) {
	k := installed(t)
	const missing = "00000000-0000-7000-8000-000000000099"
	const event = "permanently-missing-core-record"
	payload := eventPayload(event, "matter.updated", missing, missing)
	for attempt := 1; attempt <= workflows.EventAttemptLimit; attempt++ {
		status := k.postEvent(payload)
		if attempt < workflows.EventAttemptLimit && status != http.StatusInternalServerError {
			t.Fatalf("missing record attempt %d status=%d", attempt, status)
		}
		if attempt == workflows.EventAttemptLimit && status != http.StatusOK {
			t.Fatalf("missing record never reached cap: %d", status)
		}
	}
	if n := k.moduleCount(`SELECT attempts FROM received_events WHERE event_id=$1 AND status='failed'`, event); n != workflows.EventAttemptLimit {
		t.Fatalf("missing record attempts=%d", n)
	}
	r := k.want(k.do(coretest.Staff, "GET", "/api/runs", "", nil), http.StatusOK)
	if !strings.Contains(r.Body, `"result":"failed"`) || !strings.Contains(r.Body, "staff review is required") {
		t.Fatalf("missing record failure not shown: %s", r.Body)
	}
	if strings.Contains(r.Body, missing) {
		t.Fatal("unscoped failure exposed an unreadable core identity")
	}
}
