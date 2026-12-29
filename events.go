package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/jackc/pgx/v5/pgconn"
)

// events receives signed core webhooks via modulekit.VerifyWebhookHeaders,
// dedupes on received_events, and runs triggers idempotently (MOD-WFL-04).
// A failed delivery stays unresolved and returns non-2xx until its attempt cap.
// Handled is recorded only after processing succeeds; capped failures stay visible.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(maxEventBytes)))
	if err != nil {
		http.Error(w, "unreadable", http.StatusBadRequest)
		return
	}
	skew := s.c.SkewSeconds
	if skew < one || skew > webhookSkewSeconds {
		skew = webhookSkewSeconds
	}
	if err := modulekit.VerifyWebhookHeaders(s.c.WebhookSecret, r.Header, body, s.c.Now(), time.Duration(skew)*time.Duration(billion)); err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"code": "bad_signature", "message": "the event signature does not verify"})
		return
	}
	var ev struct {
		ID       string `json:"id"`
		Action   string `json:"action"`
		RecordID string `json:"record_id"`
		MatterID string `json:"matter_id"`
	}
	if err := json.Unmarshal(body, &ev); err != nil || ev.ID == "" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"code": "validation_failed", "message": "the event is not readable"})
		return
	}
	handled, err := s.handleEvent(r.Context(), ev.ID, ev.Action, ev.RecordID, ev.MatterID)
	if err != nil {
		s.c.Log.Printf("workflows: event %s: %v", ev.ID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"code": "internal", "message": "the event could not be handled"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"handled": handled})
}

// triggerEvent is one core or module event a trigger may listen for.
type triggerEvent struct {
	Action, Label string
}

// triggerEvents are the events a trigger may name (spec 12.4). Each one is in the
// manifest's events list. A file categorized by Doc Tender is doc_tender.published:
// the core emits it on the file, with the file's matter, when Doc Tender publishes the
// file's category. doc_tender.category_updated is an admin edit of a category
// definition with no matter, so no workflow can apply from it.
var triggerEvents = []triggerEvent{
	{"matter.created", "Matter created"},
	{"matter.updated", "Matter updated"},
	{"matter.closed", "Matter closed"},
	{"deadline.updated", "Deadline marked done"},
	{"calendar_event.created", "Calendar event created"},
	{"doc_tender.published", "File categorized by Doc Tender"},
	{"intake.questionnaire_submitted", "Intake questionnaire submitted"},
}

func knownTriggerEvent(action string) bool {
	for _, e := range triggerEvents {
		if e.Action == action {
			return true
		}
	}
	return false
}

// EventAttemptLimit bounds redelivery of unresolved events. After this many failures
// staff can see the failed run; no trigger or completion is inferred from missing data.
const EventAttemptLimit = three

func (s *Server) handleEvent(ctx context.Context, eventID, action, recordID, matterID string) (bool, error) {
	if s.c.DB == nil {
		return false, errors.New("event database is not configured")
	}
	if matterID == "" && (action == "matter.created" || action == "matter.updated" || action == "matter.closed") {
		matterID = recordID
	}
	// Store the envelope before attempting a core read or any side effect.
	if _, err := s.c.DB.ExecContext(ctx, `INSERT INTO received_events
 (event_id,action,record_id,matter_id,status,attempts,error_message,received_at)
 VALUES ($1,$2,$3,$4,'unresolved',0,'',$5) ON CONFLICT (event_id) DO NOTHING`, eventID, action, recordID, matterID, s.now()); err != nil {
		return false, err
	}
	// Serialize deliveries of one event across processes, without holding a database
	// transaction around core requests. Attempts are durable before processing begins.
	conn, err := s.c.DB.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock(hashtext($1))`, eventID); err != nil {
		return false, err
	}
	defer func() {
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, eventID); err != nil {
			s.c.Log.Printf("workflows: release event lock: %v", err)
		}
	}()
	var status string
	var attempts int
	if err := conn.QueryRowContext(ctx, `SELECT status,attempts,action,record_id,matter_id FROM received_events WHERE event_id=$1`, eventID).
		Scan(&status, &attempts, &action, &recordID, &matterID); err != nil {
		return false, err
	}
	if status == "handled" || (status == "failed" && attempts >= EventAttemptLimit) {
		return false, nil
	}
	attempts++
	if _, err := conn.ExecContext(ctx, `UPDATE received_events SET attempts=$2 WHERE event_id=$1`, eventID, attempts); err != nil {
		return false, err
	}
	if runErr := s.runEventTriggers(ctx, eventID, action, recordID, matterID); runErr != nil {
		status = "unresolved"
		if attempts >= EventAttemptLimit {
			status = "failed"
		}
		logErr := s.insertRun(ctx, nil, eventID, action, strPtrOrNil(matterID), nil, status, runErr)
		if isForeignKeyViolation(logErr) {
			// An event may name a core record that no longer exists. Keep its raw
			// identity in the inbox, but do not invent a matter link or expose that
			// identity in an unscoped staff run. This failure must still reach the cap.
			logErr = s.insertRun(ctx, nil, eventID, action, nil, nil, status, errors.New("The event's core record could not be read; staff review is required"))
		}
		if logErr != nil {
			return false, errors.Join(runErr, logErr)
		}
		if err := s.markEvent(ctx, eventID, status, runErr); err != nil {
			return false, errors.Join(runErr, err)
		}
		if status == "failed" {
			_, err := s.c.DB.ExecContext(ctx, `UPDATE runs SET result='failed' WHERE event_id=$1 AND result='unresolved'`, eventID)
			s.c.Log.Printf("workflows: event %s failed after %d attempts: %v", eventID, attempts, runErr)
			return false, err
		}
		return false, runErr
	}
	if err := s.markEvent(ctx, eventID, "handled", nil); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Server) markEvent(ctx context.Context, eventID, status string, runErr error) error {
	msg := ""
	if runErr != nil {
		msg = truncateErr(runErr)
	}
	_, err := s.c.DB.ExecContext(ctx, `UPDATE received_events SET status=$2,error_message=$3 WHERE event_id=$1`, eventID, status, msg)
	return err
}

func (s *Server) runEventTriggers(ctx context.Context, eventID, action, recordID, matterID string) error {
	switch action {
	case "matter.created":
		return s.runMatterCreatedTriggers(ctx, eventID, recordID, matterID)
	case "matter.updated":
		return s.runFieldTriggers(ctx, eventID, action, recordID, matterID)
	case "matter.closed":
		return s.runFieldTriggers(ctx, eventID, action, recordID, matterID)
	case "deadline.updated":
		if err := s.syncDeadlineDone(ctx, recordID, matterID); err != nil {
			return err
		}
		return s.runDeadlineUpdatedTriggers(ctx, eventID, recordID, matterID)
	case "calendar_event.created":
		return s.runCalendarCreatedTriggers(ctx, eventID, recordID, matterID)
	case "doc_tender.category_updated", "doc_tender.published":
		return s.runSimpleTriggers(ctx, eventID, action, recordID, matterID)
	case "intake.questionnaire_submitted":
		return s.runSimpleTriggers(ctx, eventID, action, recordID, matterID)
	default:
		return nil
	}
}

func (s *Server) runMatterCreatedTriggers(ctx context.Context, eventID, recordID, matterID string) error {
	if matterID == "" {
		matterID = recordID
	}
	if matterID == "" {
		return nil
	}
	matter, err := s.getMatter(ctx, "", matterID)
	if err != nil {
		return err
	}
	return s.dispatchTriggers(ctx, eventID, "matter.created", matterID, matter, nil, matterFieldMap(matter))
}

func (s *Server) runFieldTriggers(ctx context.Context, eventID, action, recordID, matterID string) error {
	if matterID == "" {
		matterID = recordID
	}
	if matterID == "" {
		return nil
	}
	matter, err := s.getMatter(ctx, "", matterID)
	if err != nil {
		return err
	}
	// A matter closes once each time it is closed, but it is updated on every save.
	var subject *triggerSubject
	if action == "matter.updated" {
		subject = s.subjectOf(matterID, matter.UpdatedAt)
	}
	return s.dispatchTriggers(ctx, eventID, action, matterID, matter, subject, matterFieldMap(matter))
}

func (s *Server) runDeadlineUpdatedTriggers(ctx context.Context, eventID, recordID, matterID string) error {
	needed, err := s.hasActiveTrigger(ctx, "deadline.updated")
	if err != nil || !needed {
		return err
	}
	d, err := s.getDeadline(ctx, "", recordID)
	if err != nil {
		return err
	}
	matterID = d.MatterID
	matter, err := s.getMatter(ctx, "", matterID)
	if err != nil {
		return err
	}
	fields := matterFieldMap(matter)
	// Record fields must win over the matter's status and title.
	fields["status"], fields["due_on"], fields["title"] = d.Status, d.DueOn, d.Title
	return s.dispatchTriggers(ctx, eventID, "deadline.updated", matterID, matter, s.subjectOf(recordID, d.UpdatedAt), fields)
}

func (s *Server) runCalendarCreatedTriggers(ctx context.Context, eventID, recordID, matterID string) error {
	needed, err := s.hasActiveTrigger(ctx, "calendar_event.created")
	if err != nil || !needed {
		return err
	}
	ev, err := s.getCalendarEvent(ctx, "", recordID)
	if err != nil {
		return err
	}
	matterID = ev.MatterID
	var matter coreMatter
	if matterID != "" {
		matter, err = s.getMatter(ctx, "", matterID)
		if err != nil {
			return err
		}
	}
	fields := map[string]string{"kind": ev.Kind, "calendar_kind": ev.Kind}
	return s.dispatchTriggers(ctx, eventID, "calendar_event.created", matterID, matter, nil, fields)
}

func (s *Server) hasActiveTrigger(ctx context.Context, action string) (bool, error) {
	var needed bool
	err := s.c.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM triggers t JOIN templates p ON p.id=t.template_id AND p.status='active' WHERE t.active=true AND t.event_action=$1)`, action).Scan(&needed)
	return needed, err
}

func (s *Server) runSimpleTriggers(ctx context.Context, eventID, action, recordID, matterID string) error {
	var matter coreMatter
	if matterID != "" {
		m, err := s.getMatter(ctx, "", matterID)
		if err != nil {
			return err
		}
		matter = m
	}
	fields := map[string]string{"record_id": recordID}
	return s.dispatchTriggers(ctx, eventID, action, matterID, matter, nil, fields)
}

// matterFieldMap is what a matter trigger's field_path may name: the matter's own
// fields, and custom.<key> for each custom field value (a string as written, any other
// JSON value as its JSON text, such as true or 3).
func matterFieldMap(m coreMatter) map[string]string {
	out := map[string]string{
		"status": m.Status, "practice_area_id": m.PracticeAreaID, "name": m.Name, "number": m.Number,
		"opened_on": m.OpenedOn, "stage": m.Stage, "court": m.Court, "case_number": m.CaseNumber,
		"client_position": m.ClientPosition, "billing_type": m.BillingType,
	}
	if m.ResponsibleAttorneyUserID != nil {
		out["responsible_attorney_user_id"] = *m.ResponsibleAttorneyUserID
	}
	if m.CountyID != nil {
		out["county_id"] = *m.CountyID
	}
	if m.ClosedOn != nil {
		out["closed_on"] = *m.ClosedOn
	}
	for _, f := range m.CustomFields {
		var text string
		if err := json.Unmarshal(f.Value, &text); err != nil {
			text = string(f.Value)
		}
		out["custom."+f.Key] = text
	}
	return out
}

// triggerSubject is the record a trigger on a repeating event watches: the matter for
// Matter updated, the deadline for Deadline marked done. Such an event comes on every save,
// so the trigger fires when the record starts to match, not while it goes on matching.
type triggerSubject struct {
	ID      string
	Version time.Time
}

func (s *Server) subjectOf(id, updatedAt string) *triggerSubject {
	at, err := time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		at = s.now()
	}
	return &triggerSubject{ID: id, Version: at}
}

// startsMatching records that the subject matches the trigger and reports whether this
// event is the one that made it match. The one statement decides it, so two saves handled
// at once start one workflow. A redelivery of the same event may start it again after a
// failure. A subject that goes on matching keeps the event that started it and takes the
// newer version, so an answer read before that version is ignored when it comes late. A
// subject seen for the first time that the trigger already ran on, before the module kept
// this, goes on matching.
func (s *Server) startsMatching(ctx context.Context, triggerID, eventID string, sub *triggerSubject) (bool, error) {
	var by string
	err := s.c.DB.QueryRowContext(ctx, `INSERT INTO trigger_matches AS m (trigger_id, subject_id, matching, event_id, record_version)
SELECT $1, $2, true, CASE WHEN EXISTS (SELECT 1 FROM applications a LEFT JOIN received_events r ON r.event_id = a.source_event_id
  WHERE a.trigger_id = $1 AND a.source_event_id <> $3 AND (a.matter_id = $2 OR r.record_id = $2)) THEN '' ELSE $3 END, $4
ON CONFLICT (trigger_id, subject_id) DO UPDATE SET matching = true, record_version = EXCLUDED.record_version,
  event_id = CASE WHEN m.matching THEN m.event_id ELSE $3 END
WHERE m.record_version <= EXCLUDED.record_version
RETURNING event_id`, triggerID, sub.ID, eventID, sub.Version).Scan(&by)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && by == eventID, err
}

// stopsMatching records that the subject doesn't match, so the trigger may fire when it
// does.
func (s *Server) stopsMatching(ctx context.Context, triggerID, eventID string, sub *triggerSubject) error {
	_, err := s.c.DB.ExecContext(ctx, `INSERT INTO trigger_matches AS m (trigger_id, subject_id, matching, event_id, record_version)
VALUES ($1, $2, false, $3, $4)
ON CONFLICT (trigger_id, subject_id) DO UPDATE SET matching = false, event_id = EXCLUDED.event_id, record_version = EXCLUDED.record_version
WHERE m.record_version <= EXCLUDED.record_version`, triggerID, sub.ID, eventID, sub.Version)
	return err
}

// forgetMatch takes back what startsMatching recorded for an event that then started no
// workflow, so its redelivery or the next save tries again.
func (s *Server) forgetMatch(ctx context.Context, triggerID, eventID string, sub *triggerSubject) error {
	if sub == nil {
		return nil
	}
	_, err := s.c.DB.ExecContext(ctx, `UPDATE trigger_matches SET matching = false WHERE trigger_id = $1 AND subject_id = $2 AND event_id = $3
AND NOT EXISTS (SELECT 1 FROM applications WHERE trigger_id = $1 AND source_event_id = $3)`, triggerID, sub.ID, eventID)
	return err
}

// triggerMatches reports whether the event's matter and fields meet the trigger's practice
// area, field and value.
func triggerMatches(action string, practice sql.NullString, path, value string, matter coreMatter, fields map[string]string) bool {
	if practice.String != "" && (matter.ID == "" || practice.String != matter.PracticeAreaID) {
		return false
	}
	if path != "" {
		if got, ok := fields[path]; !ok || got != value {
			return false
		}
	}
	// A deadline trigger with no other field fires only on a deadline that is done.
	if action == "deadline.updated" && (path == "" || path == "status") {
		return (value == "" || value == "done") && fields["status"] == "done"
	}
	return true
}

// dispatchTriggers runs the event's active triggers. An archived template's triggers wait
// until it is active again.
func (s *Server) dispatchTriggers(ctx context.Context, eventID, action, matterID string, matter coreMatter, subject *triggerSubject, fields map[string]string) error {
	rows, err := s.c.DB.QueryContext(ctx, `SELECT t.id, t.template_id, t.practice_area_id, t.field_path, t.field_value, t.mode, t.step_id
FROM triggers t JOIN templates p ON p.id = t.template_id AND p.status = 'active'
WHERE t.active = true AND t.event_action = $1`, action)
	if err != nil {
		return err
	}
	defer rows.Close()
	type trig struct {
		ID, TemplateID, Mode  string
		Practice, Step        sql.NullString
		FieldPath, FieldValue string
	}
	var list []trig
	for rows.Next() {
		var t trig
		if err := rows.Scan(&t.ID, &t.TemplateID, &t.Practice, &t.FieldPath, &t.FieldValue, &t.Mode, &t.Step); err != nil {
			return err
		}
		list = append(list, t)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var firstErr error
	for _, t := range list {
		tid := t.ID
		if matterID == "" {
			// Every trigger mode works on a matter. An event with none (a file outside
			// any matter, a category edit) is logged as skipped, never as a failure.
			if err := s.insertRun(ctx, &tid, eventID, action, nil, nil, "skipped", nil); err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		if !triggerMatches(action, t.Practice, t.FieldPath, t.FieldValue, matter, fields) {
			if subject != nil {
				if err := s.stopsMatching(ctx, tid, eventID, subject); err != nil {
					firstErr = errors.Join(firstErr, err)
					continue
				}
			}
			if err := s.insertRun(ctx, &tid, eventID, action, strPtrOrNil(matterID), nil, "skipped", nil); err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		var existing string
		var failed bool
		err := s.c.DB.QueryRowContext(ctx, `SELECT a.id,EXISTS(SELECT 1 FROM applied_steps st WHERE st.application_id=a.id AND st.status='failed') FROM applications a WHERE trigger_id=$1 AND source_event_id=$2`, t.ID, eventID).Scan(&existing, &failed)
		if err == nil {
			result := "skipped"
			var runErr error
			if failed {
				result = "unresolved"
				runErr = errors.New("Workflow has failed steps; use Retry on the matter Workflow tab")
				firstErr = errors.Join(firstErr, runErr)
			}
			if err := s.insertRun(ctx, &tid, eventID, action, strPtrOrNil(matterID), &existing, result, runErr); err != nil {
				firstErr = errors.Join(firstErr, err)
			}
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			firstErr = errors.Join(firstErr, err)
			continue
		}
		if subject != nil {
			starts, err := s.startsMatching(ctx, tid, eventID, subject)
			if err != nil {
				firstErr = errors.Join(firstErr, err)
				continue
			}
			if !starts {
				if err := s.insertRun(ctx, &tid, eventID, action, strPtrOrNil(matterID), nil, "skipped", nil); err != nil && firstErr == nil {
					firstErr = err
				}
				continue
			}
		}
		mode := t.Mode
		if mode == "" {
			mode = "apply_workflow"
		}
		switch mode {
		case "apply_workflow":
			app, err := s.applyWorkflowCore(ctx, "", "", matterID, t.TemplateID, t.ID, eventID, nil)
			if err != nil {
				firstErr = errors.Join(firstErr, s.forgetMatch(ctx, tid, eventID, subject))
				var ie *inputError
				if errors.As(err, &ie) && ie.Code == "conflict" {
					if err := s.insertRun(ctx, &tid, eventID, action, strPtrOrNil(matterID), nil, "skipped", nil); err != nil && firstErr == nil {
						firstErr = err
					}
					continue
				}
				if err2 := s.insertRun(ctx, &tid, eventID, action, strPtrOrNil(matterID), nil, "failed", err); err2 != nil && firstErr == nil {
					firstErr = err2
				}
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			aid := app.ID
			// Steps that wait on what the firm must still supply (a missing
			// assignee, an undated milestone) keep the run 'applied' and carry
			// the joined explanation in its error_message.
			if err := s.insertRun(ctx, &tid, eventID, action, strPtrOrNil(matterID), &aid, "applied", s.waitingNote(ctx, aid)); err != nil && firstErr == nil {
				firstErr = err
			}
		case "run_step":
			if !t.Step.Valid || t.Step.String == "" {
				firstErr = errors.Join(firstErr, s.forgetMatch(ctx, tid, eventID, subject))
				firstErr = errors.Join(firstErr, unprocessable("run_step trigger needs step_id", nil))
				continue
			}
			app, err := s.runSingleStepTrigger(ctx, matterID, t.TemplateID, t.Step.String, t.ID, eventID)
			if err != nil {
				firstErr = errors.Join(firstErr, s.forgetMatch(ctx, tid, eventID, subject))
				if err2 := s.insertRun(ctx, &tid, eventID, action, strPtrOrNil(matterID), nil, "failed", err); err2 != nil && firstErr == nil {
					firstErr = err2
				}
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			aid := app.ID
			// A step a run_step trigger leaves waiting reports done like a
			// document step left for a person, carrying the explanation.
			if err := s.insertRun(ctx, &tid, eventID, action, strPtrOrNil(matterID), &aid, "step_done", s.waitingNote(ctx, aid)); err != nil && firstErr == nil {
				firstErr = err
			}
		default:
			if err := s.insertRun(ctx, &tid, eventID, action, strPtrOrNil(matterID), nil, "skipped", nil); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func strPtrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// syncDeadlineDone completes steps only after reading a done deadline and its
// matter. A missing record is unresolved.
func (s *Server) syncDeadlineDone(ctx context.Context, deadlineID, matterID string) error {
	var needed bool
	if err := s.c.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM applied_steps WHERE deadline_id=$1 AND (status='open'
OR (status='done' AND sets_milestone_key<>'' AND milestone_set_on IS NULL)))`, deadlineID).Scan(&needed); err != nil || !needed {
		return err
	}
	d, err := s.getDeadline(ctx, "", deadlineID)
	if err != nil {
		return err
	}
	if _, err := s.getMatter(ctx, "", d.MatterID); err != nil {
		return err
	}
	if d.Status != "done" {
		return nil
	}
	matterID = d.MatterID
	now := s.now()
	res, err := s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET status = 'done', error_message = '', updated_at = $2
WHERE deadline_id = $1 AND status = 'open'`, deadlineID, now)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	rows, err := s.c.DB.QueryContext(ctx, `SELECT id FROM applied_steps WHERE deadline_id = $1 AND status = 'done'`, deadlineID)
	if err != nil {
		return err
	}
	var steps []string
	for rows.Next() {
		var stepID string
		if err := rows.Scan(&stepID); err != nil {
			rows.Close()
			return err
		}
		steps = append(steps, stepID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var all error
	for _, stepID := range steps {
		if n > int64(zero) {
			if err := s.emit(ctx, "", "workflow.step_done", "applied_step", stepID, matterID, "Deadline step done"); err != nil {
				s.c.Log.Printf("workflows: emit workflow.step_done: %v", err)
			}
		}
		// A failed milestone move leaves the event unresolved, and the redelivery
		// sets it then.
		all = errors.Join(all, s.setStepMilestone(ctx, "", stepID))
	}
	return all
}

func (s *Server) insertRun(ctx context.Context, triggerID *string, eventID, action string, matterID, applicationID *string, result string, runErr error) error {
	now := s.now()
	var trig, mid, app, eid any
	if triggerID != nil {
		trig = *triggerID
	}
	if matterID != nil {
		mid = *matterID
	}
	if applicationID != nil {
		app = *applicationID
	}
	if eventID != "" {
		eid = eventID
	}
	msg := ""
	if runErr != nil {
		msg = truncateErr(runErr)
	}
	_, err := s.c.DB.ExecContext(ctx, `INSERT INTO runs (
  id, trigger_id, event_id, event_action, matter_id, application_id, result, error_message, started_at, finished_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$9)`,
		newID(), trig, eid, action, mid, app, result, msg, now)
	return err
}

// remindDueTasks sends task_due notifications for open tasks within task_due_reminder_hours.
func (s *Server) remindDueTasks(ctx context.Context) error {
	hours, err := s.intSetting(ctx, "task_due_reminder_hours")
	if err != nil || hours < one {
		return err
	}
	loc, err := s.firmLocation(ctx)
	if err != nil {
		return err
	}
	now := s.now().In(loc)
	window := time.Duration(hours) * time.Duration(secondsPerHour) * time.Duration(billion)
	until := now.Add(window)
	rows, err := s.c.DB.QueryContext(ctx, `SELECT id, matter_id, title, assignee_user_id, due_on, updated_at FROM firm_tasks
WHERE status = 'open' AND due_on IS NOT NULL AND reminded_at IS NULL AND due_on <= $1::date
AND reminder_failed_version IS DISTINCT FROM updated_at`, until.Format(time.DateOnly))
	if err != nil {
		return err
	}
	defer rows.Close()
	type row struct {
		ID, Matter, Title, Assignee string
		Due                         time.Time
		Updated                     time.Time
	}
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.ID, &r.Matter, &r.Title, &r.Assignee, &r.Due, &r.Updated); err != nil {
			return err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var firstErr error
	for _, r := range list {
		dueEnd := time.Date(r.Due.Year(), r.Due.Month(), r.Due.Day()+one, zero, zero, zero, zero, loc).Add(-time.Nanosecond)
		if dueEnd.Sub(now) > window {
			continue
		}
		if _, err := s.getMatter(ctx, "", r.Matter); err != nil {
			if isStatus(err, http.StatusForbidden) || isStatus(err, http.StatusNotFound) {
				// An unreadable or deleted matter waits for a task edit, including across
				// restarts. Other read failures remain eligible for the next poll.
				if _, recordErr := s.c.DB.ExecContext(ctx, `UPDATE firm_tasks SET reminder_failed_version=$2, reminder_error=$3 WHERE id=$1 AND updated_at=$2`, r.ID, r.Updated, truncateErr(err)); recordErr != nil {
					firstErr = errors.Join(firstErr, recordErr)
				}
			}
			firstErr = errors.Join(firstErr, err)
			continue
		}
		if err := s.notifyTaskDue(ctx, "", r.Assignee, r.Matter, r.ID, r.Title); err != nil {
			firstErr = errors.Join(firstErr, err)
			continue
		}
		if _, err := s.c.DB.ExecContext(ctx, `UPDATE firm_tasks SET reminded_at=$2, reminder_failed_version=NULL, reminder_error='' WHERE id=$1 AND updated_at=$3`, r.ID, now, r.Updated); err != nil {
			firstErr = errors.Join(firstErr, err)
		}
	}
	return firstErr
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code == pgUniqueViolation
	}
	return false
}

func isForeignKeyViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == pgForeignKeyViolation
}
