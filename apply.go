package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	documentsContract  = "documents.generate.v1"
	milestoneOpenedKey = "matter_opened"
)

// applyWorkflow snapshots the template's current version onto a matter and
// materializes each step (MOD-WFL-01, 05, 06).
func (s *Server) applyWorkflow(ctx context.Context, v viewer, matterID, templateID string, milestoneOverrides map[string]string) (Application, error) {
	return s.applyWorkflowCore(ctx, v.Token, v.UserID, matterID, templateID, "", "", milestoneOverrides)
}

// applyWorkflowCore is used by viewer apply and by matter.created triggers
// (empty tok = service principal).
func (s *Server) applyWorkflowCore(ctx context.Context, tok, appliedBy, matterID, templateID, triggerID, sourceEventID string, milestoneOverrides map[string]string) (Application, error) {
	if matterID == "" || templateID == "" {
		return Application{}, unprocessable("matter_id and template_id are required", nil)
	}
	matter, err := s.getMatter(ctx, tok, matterID)
	if err != nil {
		return Application{}, err
	}
	cal, err := s.dayCal(ctx)
	if err != nil {
		return Application{}, err
	}
	view, err := s.templateView(ctx, templateID)
	if err != nil {
		return Application{}, err
	}
	if view.Template.CurrentVersionID == nil || *view.Template.CurrentVersionID == "" {
		return Application{}, unprocessable("template has no current version", nil)
	}
	versionID := *view.Template.CurrentVersionID
	milestones := view.Milestones
	steps := view.Steps
	if len(milestones) == zero {
		milestones, err = s.versionMilestones(ctx, versionID)
		if err != nil {
			return Application{}, err
		}
	}
	if len(steps) == zero {
		steps, err = s.versionSteps(ctx, versionID)
		if err != nil {
			return Application{}, err
		}
	}

	occurs := map[string]time.Time{}
	if matter.OpenedOn != "" {
		if d, err := parseDateOnly(matter.OpenedOn); err == nil {
			for _, m := range milestones {
				if m.Key == milestoneOpenedKey || strings.EqualFold(m.Name, "Matter opened") {
					occurs[m.Key] = d
				}
			}
			if _, ok := occurs[milestoneOpenedKey]; !ok {
				occurs[milestoneOpenedKey] = d
			}
		}
	}
	for key, raw := range milestoneOverrides {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		d, err := parseDateOnly(raw)
		if err != nil {
			return Application{}, err
		}
		occurs[key] = d
	}

	now := s.now()
	appID := newID()
	tx, err := s.c.DB.BeginTx(ctx, nil)
	if err != nil {
		return Application{}, err
	}
	defer tx.Rollback()

	var by, trig, src any
	if appliedBy != "" {
		by = appliedBy
	}
	if triggerID != "" {
		trig = triggerID
	}
	if sourceEventID != "" {
		src = sourceEventID
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO applications (
  id, matter_id, template_id, version_id, applied_at, applied_by, trigger_id, source_event_id
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, appID, matterID, templateID, versionID, now, by, trig, src); err != nil {
		if isUniqueViolation(err) {
			return Application{}, conflict("this trigger already applied for that event")
		}
		return Application{}, err
	}
	for _, m := range milestones {
		var on any
		if d, ok := occurs[m.Key]; ok {
			on = d.Format(time.DateOnly)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO matter_milestones (id, application_id, milestone_key, name, occurs_on)
VALUES ($1,$2,$3,$4,$5)`, newID(), appID, m.Key, m.Name, on); err != nil {
			return Application{}, err
		}
	}

	type pending struct {
		appliedID string
		step      Step
		due       *time.Time
	}
	var pendingSteps []pending
	for _, st := range steps {
		asID := newID()
		var due any
		var dueT *time.Time
		if base, ok := occurs[st.MilestoneKey]; ok {
			d := dueOn(base, st.OffsetDays, st.OffsetUnit, cal)
			due = d.Format(time.DateOnly)
			dueT = &d
		}
		toRole := st.MessageToRole
		if toRole == "" {
			toRole = "client"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO applied_steps (
  id, application_id, template_step_id, kind, title, milestone_key, offset_days, offset_unit,
  assignee_rule, assignee_user_id, calendar_kind, document_template_id, message_subject, message_body,
  message_auto_send, message_to_role, status, due_on, position, updated_at, sets_milestone_key
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,'open',$17,$18,$19,$20)`,
			asID, appID, st.ID, st.Kind, st.Title, st.MilestoneKey, st.OffsetDays, st.OffsetUnit,
			st.AssigneeRule, nullStr(st.AssigneeUserID), nullStr(st.CalendarKind), nullStr(st.DocumentTemplateID),
			st.MessageSubject, st.MessageBody, st.MessageAutoSend, toRole, due, st.Position, now, st.SetsMilestoneKey); err != nil {
			return Application{}, err
		}
		pendingSteps = append(pendingSteps, pending{appliedID: asID, step: st, due: dueT})
	}
	if err := tx.Commit(); err != nil {
		return Application{}, err
	}

	var unresolved error
	for _, p := range pendingSteps {
		if err := s.materializeStep(ctx, tok, matter, appID, p.appliedID, p.step, p.due, appliedBy, nil); err != nil {
			if isWaiting(err) {
				// The step waits on what the firm must still supply (a missing
				// assignee or a milestone date): it stays open with the
				// explanation as its note, and Retry re-evaluates it.
				if _, uerr := s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET error_message = $2, updated_at = $3 WHERE id = $1`,
					p.appliedID, truncateErr(err), s.now()); uerr != nil {
					s.c.Log.Printf("workflows: mark step waiting: %v", uerr)
				}
				continue
			}
			if tok == "" && (isStatus(err, http.StatusForbidden) || isStatus(err, http.StatusNotFound)) {
				unresolved = errors.Join(unresolved, err)
			}
			s.c.Log.Printf("workflows: step %s: %v", p.appliedID, err)
			if _, uerr := s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET status = 'failed', error_message = $2, updated_at = $3 WHERE id = $1`,
				p.appliedID, truncateErr(err), s.now()); uerr != nil {
				s.c.Log.Printf("workflows: mark step failed: %v", uerr)
			}
		}
	}

	if err := s.setApplicationMilestones(ctx, tok, appID); err != nil {
		s.c.Log.Printf("workflows: set milestones of %s: %v", appID, err)
		if tok == "" {
			unresolved = errors.Join(unresolved, err)
		}
	}
	if err := s.emit(ctx, tok, "workflow.applied", "workflow_application", appID, matterID, "Workflow applied"); err != nil {
		s.c.Log.Printf("workflows: emit workflow.applied: %v", err)
	}
	var byPtr *string
	if appliedBy != "" {
		byPtr = &appliedBy
	}
	var trigPtr, srcPtr *string
	if triggerID != "" {
		trigPtr = &triggerID
	}
	if sourceEventID != "" {
		srcPtr = &sourceEventID
	}
	return Application{
		ID: appID, MatterID: matterID, TemplateID: templateID, VersionID: versionID,
		AppliedAt: now.Format(time.RFC3339), AppliedBy: byPtr, TriggerID: trigPtr, SourceEventID: srcPtr,
		TemplateName: view.Template.Name,
	}, unresolved
}

// resolveAssignee names the user a step is assigned to. A missing assignee the firm
// can still supply (no responsible attorney, no assigned staff, no named user) is a
// waiting refusal; so is an assignee the directory says may not hold the assignment.
// A directory that cannot answer does not hold the step: the core's own rules still
// guard the record the step creates.
func (s *Server) resolveAssignee(ctx context.Context, tok string, matter coreMatter, st Step) (string, error) {
	var id string
	switch st.AssigneeRule {
	case "responsible_attorney":
		if matter.ResponsibleAttorneyUserID == nil || *matter.ResponsibleAttorneyUserID == "" {
			return "", waiting("matter has no responsible attorney")
		}
		id = *matter.ResponsibleAttorneyUserID
	case "paralegal":
		if len(matter.AssignedStaffUserIDs) == zero {
			return "", waiting("matter has no assigned staff for paralegal")
		}
		id = matter.AssignedStaffUserIDs[zero]
	case "named_user":
		if st.AssigneeUserID == nil || *st.AssigneeUserID == "" {
			return "", waiting("named_user step has no assignee")
		}
		id = *st.AssigneeUserID
	default:
		return "", unprocessable("unknown assignee_rule", nil)
	}
	eligible, name, err := s.assigneeEligible(ctx, tok, id)
	if err != nil {
		s.c.Log.Printf("workflows: assignee directory check for %s: %v", id, err)
		return id, nil
	}
	if !eligible {
		return "", waiting(assigneeRefusal(name))
	}
	return id, nil
}

// materializeStep makes what the step stands for. inputs are the values a person typed
// for a document step; every other kind ignores them. A task, deadline or calendar
// step whose milestone has no date yet waits with an explanation instead of making an
// undated record.
func (s *Server) materializeStep(ctx context.Context, tok string, matter coreMatter, appID, appliedID string, st Step, due *time.Time, actor string, inputs map[string]string) error {
	assignee, err := s.resolveAssignee(ctx, tok, matter, st)
	if err != nil {
		return err
	}
	now := s.now()
	switch st.Kind {
	case "task":
		if due == nil {
			return undatedMilestoneWait(st.MilestoneKey)
		}
		taskID := newID()
		dueOn := due.Format(time.DateOnly)
		var createdBy any
		if actor != "" {
			createdBy = actor
		}
		tx, err := s.c.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `INSERT INTO firm_tasks (
  id, matter_id, title, assignee_user_id, due_on, status, source_step_id, application_id, created_at, updated_at, created_by
) VALUES ($1,$2,$3,$4,$5,'open',$6,$7,$8,$8,$9)`,
			taskID, matter.ID, st.Title, assignee, dueOn, appliedID, appID, now, createdBy); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE applied_steps SET task_id = $2, assignee_user_id = $3, updated_at = $4 WHERE id = $1`,
			appliedID, taskID, assignee, now); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if err := s.emit(ctx, tok, "task.created", "task", taskID, matter.ID, "Task created: "+st.Title); err != nil {
			s.c.Log.Printf("workflows: emit task.created: %v", err)
		}
		return nil

	case "deadline":
		if due == nil {
			return undatedMilestoneWait(st.MilestoneKey)
		}
		var out struct {
			ID string `json:"id"`
		}
		body := map[string]any{
			"matter_id": matter.ID, "title": st.Title,
			"due_on": due.Format(time.DateOnly), "responsible_user_id": assignee,
		}
		if err := s.createStepRecord(ctx, tok, appliedID, "deadline_id", "/api/v1/deadlines", body, &out.ID); err != nil {
			return err
		}
		_, err := s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET deadline_id = $2, assignee_user_id = $3, updated_at = $4 WHERE id = $1`,
			appliedID, out.ID, assignee, now)
		return err

	case "calendar_event":
		if due == nil {
			return undatedMilestoneWait(st.MilestoneKey)
		}
		kind := "other"
		if st.CalendarKind != nil && *st.CalendarKind != "" {
			kind = *st.CalendarKind
		}
		start := time.Date(due.Year(), due.Month(), due.Day(), zero, zero, zero, zero, time.UTC)
		end := start.AddDate(zero, zero, one)
		var out struct {
			ID string `json:"id"`
		}
		body := map[string]any{
			"title": st.Title, "kind": kind,
			"starts_at": start.Format(time.RFC3339), "ends_at": end.Format(time.RFC3339),
			"all_day": true, "matter_id": matter.ID,
			"attendee_user_ids": []string{assignee},
		}
		if err := s.createStepRecord(ctx, tok, appliedID, "calendar_event_id", "/api/v1/calendar-events", body, &out.ID); err != nil {
			return err
		}
		_, err := s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET calendar_event_id = $2, assignee_user_id = $3, updated_at = $4 WHERE id = $1`,
			appliedID, out.ID, assignee, now)
		return err

	case "document":
		return s.documentStep(ctx, tok, matter, appliedID, st, assignee, actor, inputs)

	case "message":
		toRole := st.MessageToRole
		if toRole == "" {
			toRole = "client"
		}
		contactID, err := s.matterPartyContactID(ctx, tok, matter.ID, toRole)

		if err != nil {
			return err
		}
		draftID := newID()
		status := "draft"
		errMsg := ""
		if st.MessageAutoSend {
			mailBody := map[string]any{"subject": st.MessageSubject, "text": st.MessageBody, "matter_id": matter.ID, "to_contact_ids": []string{contactID}}
			if err := s.callWithKey(ctx, http.MethodPost, "/api/v1/mail/messages", tok, appliedID, mailBody, nil); err != nil {
				status = "failed"
				errMsg = truncateErr(err)
			} else {
				status = "sent"
			}
		}

		var sentAt any
		if status == "sent" {
			sentAt = now
		}
		if _, err := s.c.DB.ExecContext(ctx, `INSERT INTO message_drafts (
  id, matter_id, application_id, source_step_id, assignee_user_id, to_contact_id, subject, body, status, error_message, created_at, updated_at, sent_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11,$12)`,
			draftID, matter.ID, appID, appliedID, assignee, contactID, st.MessageSubject, st.MessageBody, status, errMsg, now, sentAt); err != nil {
			return err
		}
		stepStatus := "open"
		if status == "sent" {
			stepStatus = "done"
		} else if status == "failed" {
			stepStatus = "failed"
		}
		if _, err := s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET message_draft_id = $2, assignee_user_id = $3, status = $4, error_message = $5, updated_at = $6 WHERE id = $1`,
			appliedID, draftID, assignee, stepStatus, errMsg, now); err != nil {
			return err
		}
		if stepStatus == "done" {
			if err := s.emit(ctx, tok, "workflow.step_done", "applied_step", appliedID, matter.ID, "Message step sent"); err != nil {
				s.c.Log.Printf("workflows: emit workflow.step_done: %v", err)
			}
		}
		return nil
	}
	return unprocessable("unknown step kind", nil)
}

func (s *Server) emit(ctx context.Context, tok, action, recordType, recordID, matterID, summary string) error {
	body := map[string]any{
		"action": action, "record_type": recordType, "record_id": recordID, "summary": summary,
	}
	if matterID != "" {
		body["matter_id"] = matterID
	}
	return s.call(ctx, http.MethodPost, "/api/v1/events", tok, body, nil)
}

// moveMilestone moves open steps on a milestone; done steps stay (MOD-WFL-02).
func (s *Server) moveMilestone(ctx context.Context, v viewer, applicationID, key, occursOn string) error {
	day, err := parseDateOnly(occursOn)
	if err != nil {
		return err
	}
	return s.moveMilestoneAs(ctx, v.Token, applicationID, key, day)
}

// setStepMilestone sets the milestone a done step names (sets_milestone_key) to the
// firm's today and moves the open steps on it, as a person moving it would (spec 12.4:
// a milestone's date is set by hand or by a step completing). tok is the viewer's
// context token, or empty for a background run. It runs once per step: a retried
// delivery after a failed core write sets it then, and a milestone the applied
// version does not have is nothing to set.
func (s *Server) setStepMilestone(ctx context.Context, tok, stepID string) error {
	var appID, key string
	err := s.c.DB.QueryRowContext(ctx, `SELECT application_id, sets_milestone_key FROM applied_steps
WHERE id=$1 AND status='done' AND sets_milestone_key<>'' AND milestone_set_on IS NULL`, stepID).Scan(&appID, &key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	loc, err := s.firmLocation(ctx)
	if err != nil {
		return err
	}
	now := s.now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), zero, zero, zero, zero, time.UTC)
	var exists bool
	if err := s.c.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM matter_milestones WHERE application_id=$1 AND milestone_key=$2)`, appID, key).Scan(&exists); err != nil {
		return err
	}
	if exists {
		if err := s.moveMilestoneAs(ctx, tok, appID, key, today); err != nil {
			return err
		}
	}
	_, err = s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET milestone_set_on=$2 WHERE id=$1`, stepID, today.Format(time.DateOnly))
	return err
}

// setApplicationMilestones sets the milestones of every done step of an application
// that has not set its own yet (a message step auto-sent while applying).
func (s *Server) setApplicationMilestones(ctx context.Context, tok, appID string) error {
	rows, err := s.c.DB.QueryContext(ctx, `SELECT id FROM applied_steps WHERE application_id=$1 AND status='done'
AND sets_milestone_key<>'' AND milestone_set_on IS NULL ORDER BY position, id`, appID)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var all error
	for _, id := range ids {
		all = errors.Join(all, s.setStepMilestone(ctx, tok, id))
	}
	return all
}

// moveMilestoneAs sets a matter milestone's date and moves the open steps on it, with
// the viewer's context token or, when tok is empty, as the module's service principal.
func (s *Server) moveMilestoneAs(ctx context.Context, tok, applicationID, key string, day time.Time) error {
	var matterID string
	err := s.c.DB.QueryRowContext(ctx, `SELECT matter_id FROM applications WHERE id = $1`, applicationID).Scan(&matterID)
	if errors.Is(err, sql.ErrNoRows) {
		return notFound()
	}
	if err != nil {
		return err
	}
	// Core access check first, before any local write; refuse with the core's refusal.
	if _, err := s.getMatter(ctx, tok, matterID); err != nil {
		return err
	}
	cal, err := s.dayCal(ctx)
	if err != nil {
		return err
	}
	res, err := s.c.DB.ExecContext(ctx, `UPDATE matter_milestones SET occurs_on = $3 WHERE application_id = $1 AND milestone_key = $2`,
		applicationID, key, day.Format(time.DateOnly))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == int64(zero) {
		return notFound()
	}

	rows, err := s.c.DB.QueryContext(ctx, `SELECT id, kind, offset_days, offset_unit, status, deadline_id, calendar_event_id
FROM applied_steps WHERE application_id = $1 AND milestone_key = $2`, applicationID, key)
	if err != nil {
		return err
	}
	defer rows.Close()
	type row struct {
		ID, Kind, Unit, Status string
		Offset                 int
		DeadlineID, CalID      sql.NullString
	}
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.ID, &r.Kind, &r.Offset, &r.Unit, &r.Status, &r.DeadlineID, &r.CalID); err != nil {
			return err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	now := s.now()
	for _, r := range list {
		if r.Status != "open" {
			continue
		}
		due := dueOn(day, r.Offset, r.Unit, cal)
		dueStr := due.Format(time.DateOnly)
		if _, err := s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET due_on = $2, updated_at = $3 WHERE id = $1`, r.ID, dueStr, now); err != nil {
			return err
		}
		if r.DeadlineID.Valid && r.DeadlineID.String != "" {
			if err := s.call(ctx, http.MethodPatch, "/api/v1/deadlines/"+url.PathEscape(r.DeadlineID.String), tok,
				map[string]any{"due_on": dueStr}, nil); err != nil {
				return err
			}
		}
		if r.CalID.Valid && r.CalID.String != "" {
			start := time.Date(due.Year(), due.Month(), due.Day(), zero, zero, zero, zero, time.UTC)
			end := start.AddDate(zero, zero, one)
			if err := s.call(ctx, http.MethodPatch, "/api/v1/calendar-events/"+url.PathEscape(r.CalID.String), tok, map[string]any{
				"starts_at": start.Format(time.RFC3339), "ends_at": end.Format(time.RFC3339), "all_day": true,
			}, nil); err != nil {
				return err
			}
		}
		if r.Kind == "task" {
			if _, err := s.c.DB.ExecContext(ctx, `UPDATE firm_tasks SET due_on = $2, updated_at = $3 WHERE source_step_id = $1`, r.ID, dueStr, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// retryStep runs a step again: a failed step of any kind, or a document step that was
// skipped or waits for a person. inputs are the values typed for a document step.
func (s *Server) retryStep(ctx context.Context, v viewer, stepID string, inputs map[string]string) (AppliedStep, error) {
	st, err := s.getAppliedStep(ctx, stepID)
	if err != nil {
		return AppliedStep{}, err
	}
	if st.HasFile() {
		return AppliedStep{}, unprocessable(documentMadeRefusal, nil)
	}
	if st.Runnable() == "" {
		return AppliedStep{}, unprocessable("only a failed or waiting step can be retried", nil)
	}
	var appliedAt time.Time
	var app Application
	err = s.c.DB.QueryRowContext(ctx, `SELECT id, matter_id, template_id, version_id, applied_at FROM applications WHERE id = $1`, st.ApplicationID).
		Scan(&app.ID, &app.MatterID, &app.TemplateID, &app.VersionID, &appliedAt)
	if err != nil {
		return AppliedStep{}, err
	}
	matter, err := s.getMatter(ctx, v.Token, app.MatterID)
	if err != nil {
		return AppliedStep{}, err
	}
	var due *time.Time
	if st.DueOn != nil {
		d, err := parseDateOnly(*st.DueOn)
		if err == nil {
			due = &d
		}
	}
	step := Step{
		ID: st.TemplateStepID, Kind: st.Kind, Title: st.Title, MilestoneKey: st.MilestoneKey,
		OffsetDays: st.OffsetDays, OffsetUnit: st.OffsetUnit, AssigneeRule: st.AssigneeRule,
		AssigneeUserID: st.AssigneeUserID, CalendarKind: st.CalendarKind, DocumentTemplateID: st.DocumentTemplateID,
		MessageSubject: st.MessageSubject, MessageBody: st.MessageBody, MessageAutoSend: st.MessageAutoSend,
		MessageToRole: st.MessageToRole, SetsMilestoneKey: st.SetsMilestoneKey, Position: st.Position,
	}
	if _, err := s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET status = 'open', error_message = '', updated_at = $2 WHERE id = $1 AND document_file_id IS NULL`, stepID, s.now()); err != nil {
		return AppliedStep{}, err
	}
	if err := s.materializeStep(ctx, v.Token, matter, app.ID, stepID, step, due, v.UserID, inputs); err != nil {
		if isWaiting(err) {
			// The step still waits on what the firm must supply: keep it open
			// with the fresh explanation as its note, as applying it left it.
			if _, uerr := s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET status = 'open', error_message = $2, updated_at = $3 WHERE id = $1 AND document_file_id IS NULL`,
				stepID, truncateErr(err), s.now()); uerr != nil {
				s.c.Log.Printf("workflows: retry mark waiting: %v", uerr)
			}
			return s.getAppliedStep(ctx, stepID)
		}
		if _, uerr := s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET status = 'failed', error_message = $2, updated_at = $3 WHERE id = $1 AND document_file_id IS NULL`,
			stepID, truncateErr(err), s.now()); uerr != nil {
			s.c.Log.Printf("workflows: retry mark failed: %v", uerr)
		}
		return AppliedStep{}, err
	}
	// The step's work exists, so a milestone that can't be set is logged, not a failure.
	if err := s.setStepMilestone(ctx, v.Token, stepID); err != nil {
		s.c.Log.Printf("workflows: set milestone of step %s: %v", stepID, err)
	}
	return s.getAppliedStep(ctx, stepID)
}

// runSingleStepTrigger materializes one template step onto a matter (trigger mode run_step).
func (s *Server) runSingleStepTrigger(ctx context.Context, matterID, templateID, stepID, triggerID, eventID string) (Application, error) {
	matter, err := s.getMatter(ctx, "", matterID)
	if err != nil {
		return Application{}, err
	}
	view, err := s.templateView(ctx, templateID)
	if err != nil {
		return Application{}, err
	}
	if view.Template.CurrentVersionID == nil {
		return Application{}, unprocessable("template has no current version", nil)
	}
	var st Step
	for _, cand := range view.Steps {
		if cand.ID == stepID {
			st = cand
			break
		}
	}
	if st.ID == "" {
		return Application{}, unprocessable("trigger step_id is not on the current template version", nil)
	}
	cal, err := s.dayCal(ctx)
	if err != nil {
		return Application{}, err
	}
	now := s.now()
	appID := newID()
	versionID := *view.Template.CurrentVersionID
	tx, err := s.c.DB.BeginTx(ctx, nil)
	if err != nil {
		return Application{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO applications (
  id, matter_id, template_id, version_id, applied_at, applied_by, trigger_id, source_event_id
) VALUES ($1,$2,$3,$4,$5,NULL,$6,$7)`, appID, matterID, templateID, versionID, now, triggerID, eventID); err != nil {
		if isUniqueViolation(err) {
			return Application{}, conflict("this trigger already applied for that event")
		}
		return Application{}, err
	}
	occurs := map[string]time.Time{}
	if matter.OpenedOn != "" {
		if d, err := parseDateOnly(matter.OpenedOn); err == nil {
			occurs[milestoneOpenedKey] = d
		}
	}
	for _, m := range view.Milestones {
		var on any
		if d, ok := occurs[m.Key]; ok {
			on = d.Format(time.DateOnly)
		} else if d, ok := occurs[milestoneOpenedKey]; ok && (m.Key == milestoneOpenedKey || strings.EqualFold(m.Name, "Matter opened")) {
			on = d.Format(time.DateOnly)
			occurs[m.Key] = d
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO matter_milestones (id, application_id, milestone_key, name, occurs_on)
VALUES ($1,$2,$3,$4,$5)`, newID(), appID, m.Key, m.Name, on); err != nil {
			return Application{}, err
		}
	}
	asID := newID()
	var due any
	var dueT *time.Time
	if base, ok := occurs[st.MilestoneKey]; ok {
		d := dueOn(base, st.OffsetDays, st.OffsetUnit, cal)
		due = d.Format(time.DateOnly)
		dueT = &d
	}
	toRole := st.MessageToRole
	if toRole == "" {
		toRole = "client"
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO applied_steps (
  id, application_id, template_step_id, kind, title, milestone_key, offset_days, offset_unit,
  assignee_rule, assignee_user_id, calendar_kind, document_template_id, message_subject, message_body,
  message_auto_send, message_to_role, status, due_on, position, updated_at, sets_milestone_key
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,'open',$17,$18,$19,$20)`,
		asID, appID, st.ID, st.Kind, st.Title, st.MilestoneKey, st.OffsetDays, st.OffsetUnit,
		st.AssigneeRule, nullStr(st.AssigneeUserID), nullStr(st.CalendarKind), nullStr(st.DocumentTemplateID),
		st.MessageSubject, st.MessageBody, st.MessageAutoSend, toRole, due, st.Position, now, st.SetsMilestoneKey); err != nil {
		return Application{}, err
	}
	if err := tx.Commit(); err != nil {
		return Application{}, err
	}
	stepWaits := false
	if err := s.materializeStep(ctx, "", matter, appID, asID, st, dueT, "", nil); err != nil {
		if !isWaiting(err) {
			if _, uerr := s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET status = 'failed', error_message = $2, updated_at = $3 WHERE id = $1`,
				asID, truncateErr(err), s.now()); uerr != nil {
				s.c.Log.Printf("workflows: run_step mark failed: %v", uerr)
			}
			return Application{}, err
		}
		// Like a document step a trigger leaves for a person, the step waits
		// open with the explanation as its note; the run reports it done.
		if _, uerr := s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET error_message = $2, updated_at = $3 WHERE id = $1`,
			asID, truncateErr(err), s.now()); uerr != nil {
			s.c.Log.Printf("workflows: run_step mark waiting: %v", uerr)
		}
		stepWaits = true
	}
	if !stepWaits {
		if err := s.setApplicationMilestones(ctx, "", appID); err != nil {
			return Application{}, err
		}
	}
	return Application{
		ID: appID, MatterID: matterID, TemplateID: templateID, VersionID: versionID,
		AppliedAt: now.Format(time.RFC3339), TriggerID: &triggerID, SourceEventID: &eventID,
		TemplateName: view.Template.Name,
	}, nil
}

func truncateErr(err error) string {
	msg := []rune(err.Error())
	if len(msg) > maxErrorMessageRunes {
		msg = msg[:maxErrorMessageRunes]
	}
	return string(msg)
}

func isCode(err error, code string) bool {
	var ce *coreError
	return errors.As(err, &ce) && ce.Code == code
}

// createStepRecord durably saves the exact create payload before the core write.
// The applied step UUID is its stable Idempotency-Key. If recording the returned id
// fails, Retry repeats that same request and recovers the original core record.
func (s *Server) createStepRecord(ctx context.Context, tok, stepID, column, path string, body any, id *string) error {
	if column != "deadline_id" && column != "calendar_event_id" {
		return errors.New("invalid core record column")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	if _, err := s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET core_request_body=COALESCE(core_request_body,$2::jsonb) WHERE id=$1`, stepID, string(raw)); err != nil {
		return err
	}
	var saved []byte
	var existing sql.NullString
	if err := s.c.DB.QueryRowContext(ctx, `SELECT core_request_body,`+column+` FROM applied_steps WHERE id=$1`, stepID).Scan(&saved, &existing); err != nil {
		return err
	}
	if existing.Valid && existing.String != "" {
		*id = existing.String
		return nil
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := s.callWithKey(ctx, http.MethodPost, path, tok, stepID, json.RawMessage(saved), &out); err != nil {
		return err
	}
	if out.ID == "" {
		return errors.New("core create returned no record id")
	}
	if _, err := s.c.DB.ExecContext(ctx, `UPDATE applied_steps SET `+column+`=$2 WHERE id=$1`, stepID, out.ID); err != nil {
		return err
	}
	*id = out.ID
	return nil
}
