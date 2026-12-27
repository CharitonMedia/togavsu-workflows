package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Task listing, message drafts and runs. applyWorkflow / moveMilestone /
// retryStep live in apply.go.

func (s *Server) listApplications(ctx context.Context, matterID string) ([]Application, error) {
	if s.c.DB == nil {
		return nil, nil
	}
	rows, err := s.c.DB.QueryContext(ctx, `SELECT a.id, a.matter_id, a.template_id, a.version_id, a.applied_at, a.applied_by, a.trigger_id, a.source_event_id, t.name
		FROM applications a JOIN templates t ON t.id = a.template_id WHERE a.matter_id = $1 ORDER BY a.applied_at DESC`, matterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Application
	for rows.Next() {
		var a Application
		var by, trig, sev sql.NullString
		var at time.Time
		if err := rows.Scan(&a.ID, &a.MatterID, &a.TemplateID, &a.VersionID, &at, &by, &trig, &sev, &a.TemplateName); err != nil {
			return nil, err
		}
		a.AppliedAt = at.UTC().Format(time.RFC3339)
		a.AppliedBy = strPtr(by)
		a.TriggerID = strPtr(trig)
		a.SourceEventID = strPtr(sev)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Server) listAppliedSteps(ctx context.Context, applicationID string) ([]AppliedStep, error) {
	if s.c.DB == nil {
		return nil, nil
	}
	rows, err := s.c.DB.QueryContext(ctx, `SELECT id, application_id, template_step_id, kind, title, milestone_key, offset_days, offset_unit, assignee_rule, assignee_user_id, calendar_kind, document_template_id, message_subject, message_body, message_auto_send, COALESCE(message_to_role, 'client'), sets_milestone_key, status, due_on, task_id, deadline_id, calendar_event_id, document_file_id, message_draft_id, error_message, position, updated_at, document_missing
		FROM applied_steps WHERE application_id = $1 ORDER BY position`, applicationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AppliedStep
	for rows.Next() {
		var st AppliedStep
		var auid, ck, dtid sql.NullString
		var task, dl, cal, doc, msg sql.NullString
		var dueT sql.NullTime
		var updated time.Time
		var missing []byte
		if err := rows.Scan(&st.ID, &st.ApplicationID, &st.TemplateStepID, &st.Kind, &st.Title, &st.MilestoneKey, &st.OffsetDays, &st.OffsetUnit, &st.AssigneeRule, &auid, &ck, &dtid, &st.MessageSubject, &st.MessageBody, &st.MessageAutoSend, &st.MessageToRole, &st.SetsMilestoneKey, &st.Status, &dueT, &task, &dl, &cal, &doc, &msg, &st.ErrorMessage, &st.Position, &updated, &missing); err != nil {
			return nil, err
		}
		if len(missing) > zero {
			if err := json.Unmarshal(missing, &st.DocumentMissing); err != nil {
				return nil, err
			}
		}
		st.AssigneeUserID = strPtr(auid)
		st.CalendarKind = strPtr(ck)
		st.DocumentTemplateID = strPtr(dtid)
		st.DueOn = datePtr(dueT)
		st.TaskID = strPtr(task)
		st.DeadlineID = strPtr(dl)
		st.CalendarEventID = strPtr(cal)
		st.DocumentFileID = strPtr(doc)
		st.MessageDraftID = strPtr(msg)
		st.UpdatedAt = updated.UTC().Format(time.RFC3339)
		annotateDocumentHint(&st)
		out = append(out, st)
	}
	return out, rows.Err()
}

func (s *Server) listMatterMilestones(ctx context.Context, applicationID string) ([]MatterMilestone, error) {
	if s.c.DB == nil {
		return nil, nil
	}
	rows, err := s.c.DB.QueryContext(ctx, `SELECT id, application_id, milestone_key, name, occurs_on FROM matter_milestones WHERE application_id = $1 ORDER BY milestone_key`, applicationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MatterMilestone
	for rows.Next() {
		var m MatterMilestone
		var occurs sql.NullTime
		if err := rows.Scan(&m.ID, &m.ApplicationID, &m.MilestoneKey, &m.Name, &occurs); err != nil {
			return nil, err
		}
		m.OccursOn = datePtr(occurs)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Server) getAppliedStep(ctx context.Context, id string) (AppliedStep, error) {
	list, err := s.c.DB.QueryContext(ctx, `SELECT application_id FROM applied_steps WHERE id = $1`, id)
	if err != nil {
		return AppliedStep{}, err
	}
	defer list.Close()
	if !list.Next() {
		return AppliedStep{}, notFound()
	}
	var appID string
	if err := list.Scan(&appID); err != nil {
		return AppliedStep{}, err
	}
	steps, err := s.listAppliedSteps(ctx, appID)
	if err != nil {
		return AppliedStep{}, err
	}
	for _, st := range steps {
		if st.ID == id {
			return st, nil
		}
	}
	return AppliedStep{}, notFound()
}

type taskInput struct {
	Title          string  `json:"title" doc:"Task title"`
	MatterID       string  `json:"matter_id" doc:"Matter the task belongs to"`
	AssigneeUserID string  `json:"assignee_user_id" doc:"User the task is assigned to; an active admin, attorney or staff user"`
	DueOn          *string `json:"due_on" doc:"Due date (YYYY-MM-DD)"`
	Status         string  `json:"status" doc:"Ignored on create; new tasks are open"`
}

func (s *Server) createTask(ctx context.Context, v viewer, in taskInput) (Task, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" || in.MatterID == "" || in.AssigneeUserID == "" {
		return Task{}, unprocessable("title, matter_id and assignee_user_id are required", nil)
	}
	if !s.matterAccessible(ctx, v.Token, in.MatterID) {
		return Task{}, notFound()
	}
	// The picker lists only eligible internal roles; the endpoint holds the same line
	// so a direct call cannot assign a client, an accountant or an inactive user.
	eligible, name, err := s.assigneeEligible(ctx, v.Token, in.AssigneeUserID)
	if err != nil {
		return Task{}, err
	}
	if !eligible {
		return Task{}, unprocessable(assigneeRefusal(name), nil)
	}
	now := s.now()
	t := Task{ID: newID(), MatterID: in.MatterID, Title: title, AssigneeUserID: in.AssigneeUserID, DueOn: in.DueOn, Status: "open", CreatedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339), CreatedBy: &v.UserID}
	var due any
	if in.DueOn != nil && *in.DueOn != "" {
		due = *in.DueOn
	}
	if _, err := s.c.DB.ExecContext(ctx, `INSERT INTO firm_tasks (id, matter_id, title, assignee_user_id, due_on, status, created_at, updated_at, created_by) VALUES ($1,$2,$3,$4,$5,'open',$6,$6,$7)`,
		t.ID, t.MatterID, t.Title, t.AssigneeUserID, due, now, v.UserID); err != nil {
		return Task{}, err
	}
	// A task added by hand is on the matter timeline like one a workflow step adds.
	if err := s.emit(ctx, v.Token, "task.created", "task", t.ID, t.MatterID, "Task created: "+t.Title); err != nil {
		s.c.Log.Printf("workflows: emit task.created: %v", err)
	}
	return t, nil
}

func (s *Server) patchTaskStatus(ctx context.Context, v viewer, id, status string) (Task, error) {
	t, err := s.getTask(ctx, v, id)
	if err != nil {
		return Task{}, err
	}
	switch status {
	case "open", "done", "waived":
	default:
		return Task{}, unprocessable("status must be open, done or waived", nil)
	}
	now := s.now()
	tx, err := s.c.DB.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE firm_tasks SET status = $1, updated_at = $2 WHERE id = $3`, status, now, id); err != nil {
		return Task{}, err
	}
	if t.SourceStepID != nil && *t.SourceStepID != "" && (status == "done" || status == "waived") {
		if _, err := tx.ExecContext(ctx, `UPDATE applied_steps SET status = $1, error_message = '', updated_at = $2 WHERE id = $3`, status, now, *t.SourceStepID); err != nil {
			return Task{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Task{}, err
	}
	t.Status = status
	t.UpdatedAt = now.Format(time.RFC3339)
	if status == "done" {
		if err := s.emit(ctx, v.Token, "task.done", "task", id, t.MatterID, "Task done: "+t.Title); err != nil {
			s.c.Log.Printf("workflows: emit task.done: %v", err)
		}
		if t.SourceStepID != nil && *t.SourceStepID != "" {
			if err := s.emit(ctx, v.Token, "workflow.step_done", "applied_step", *t.SourceStepID, t.MatterID, "Step done via task"); err != nil {
				s.c.Log.Printf("workflows: emit workflow.step_done: %v", err)
			}
		}
	}
	if status == "done" && t.SourceStepID != nil && *t.SourceStepID != "" {
		// The task is saved; a failed milestone move is reported and setting the
		// status again retries it.
		if err := s.setStepMilestone(ctx, v.Token, *t.SourceStepID); err != nil {
			return Task{}, err
		}
	}
	return t, nil
}

func (s *Server) getTask(ctx context.Context, v viewer, id string) (Task, error) {
	if s.c.DB == nil {
		return Task{}, notFound()
	}
	var t Task
	var due sql.NullTime
	var src, app, by sql.NullString
	var created, updated time.Time
	err := s.c.DB.QueryRowContext(ctx, `SELECT id, matter_id, title, assignee_user_id, due_on, status, source_step_id, application_id, created_at, updated_at, created_by FROM firm_tasks WHERE id = $1`, id).
		Scan(&t.ID, &t.MatterID, &t.Title, &t.AssigneeUserID, &due, &t.Status, &src, &app, &created, &updated, &by)
	if err == sql.ErrNoRows {
		return Task{}, notFound()
	}
	if err != nil {
		return Task{}, err
	}
	t.DueOn = datePtr(due)
	t.SourceStepID = strPtr(src)
	t.ApplicationID = strPtr(app)
	t.CreatedBy = strPtr(by)
	t.CreatedAt = created.UTC().Format(time.RFC3339)
	t.UpdatedAt = updated.UTC().Format(time.RFC3339)
	if !s.matterAccessible(ctx, v.Token, t.MatterID) {
		return Task{}, notFound()
	}
	return t, nil
}

func (s *Server) addTaskComment(ctx context.Context, v viewer, taskID, body string) (TaskComment, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return TaskComment{}, unprocessable("body is required", nil)
	}
	if _, err := s.getTask(ctx, v, taskID); err != nil {
		return TaskComment{}, err
	}
	now := s.now()
	c := TaskComment{ID: newID(), TaskID: taskID, AuthorUserID: v.UserID, Body: body, CreatedAt: now.Format(time.RFC3339)}
	_, err := s.c.DB.ExecContext(ctx, `INSERT INTO task_comments (id, task_id, author_user_id, body, created_at) VALUES ($1,$2,$3,$4,$5)`,
		c.ID, c.TaskID, c.AuthorUserID, c.Body, now)
	return c, err
}

// listTasks returns firm tasks the viewer may see. One batched matter lookup filters
// before LIMIT (MOD-WFL-07).
func (s *Server) listTasks(ctx context.Context, v viewer, q taskQuery) ([]Task, error) {
	if s.c.DB == nil {
		return nil, nil
	}
	limit := q.Limit
	if limit < one {
		limit = tasksListRows
	}
	if q.MatterID != "" {
		if !s.matterAccessible(ctx, v.Token, q.MatterID) {
			return nil, notFound()
		}
	}
	allowed, err := s.accessibleMatters(ctx, v.Token, q.MatterID)
	if err != nil {
		return nil, err
	}
	if len(allowed) == zero {
		return nil, nil
	}
	ids := make([]string, zero, len(allowed))
	for id := range allowed {
		ids = append(ids, id)
	}
	sqlQ := `SELECT id, matter_id, title, assignee_user_id, due_on, status, source_step_id, application_id, created_at, updated_at, created_by FROM firm_tasks WHERE matter_id = ANY($1)`
	args := []any{ids}
	n := two
	switch q.Status {
	case "any":
	case "":
		sqlQ += ` AND status = $` + itoa(n)
		args = append(args, "open")
		n++
	default:
		sqlQ += ` AND status = $` + itoa(n)
		args = append(args, q.Status)
		n++
	}
	if q.MatterID != "" {
		sqlQ += ` AND matter_id = $` + itoa(n)
		args = append(args, q.MatterID)
		n++
	}
	if q.Scope == "mine" {
		sqlQ += ` AND assignee_user_id = $` + itoa(n)
		args = append(args, v.UserID)
		n++
	} else if q.AssigneeID != "" {
		sqlQ += ` AND assignee_user_id = $` + itoa(n)
		args = append(args, q.AssigneeID)
		n++
	}
	if q.Q != "" {
		sqlQ += ` AND title ILIKE $` + itoa(n)
		args = append(args, "%"+q.Q+"%")
		n++
	}
	sqlQ += ` ORDER BY due_on NULLS LAST, created_at DESC LIMIT $` + itoa(n)
	args = append(args, limit)
	rows, err := s.c.DB.QueryContext(ctx, sqlQ, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		var t Task
		var due sql.NullTime
		var src, app, by sql.NullString
		var created, updated time.Time
		if err := rows.Scan(&t.ID, &t.MatterID, &t.Title, &t.AssigneeUserID, &due, &t.Status, &src, &app, &created, &updated, &by); err != nil {
			return nil, err
		}
		t.DueOn = datePtr(due)
		t.SourceStepID = strPtr(src)
		t.ApplicationID = strPtr(app)
		t.CreatedBy = strPtr(by)
		t.CreatedAt = created.UTC().Format(time.RFC3339)
		t.UpdatedAt = updated.UTC().Format(time.RFC3339)
		if m, ok := allowed[t.MatterID]; ok {
			t.MatterNumber, t.MatterName = m.Number, m.Name
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Server) searchTasks(ctx context.Context, v viewer, q string) ([]Task, error) {
	return s.listTasks(ctx, v, taskQuery{Q: q, Status: "any", Limit: tasksListRows})
}

func (s *Server) listMessageDrafts(ctx context.Context, v viewer, matterID string) ([]MessageDraft, error) {
	if s.c.DB == nil {
		return nil, nil
	}
	if matterID != "" && !s.matterAccessible(ctx, v.Token, matterID) {
		return nil, notFound()
	}
	allowed, err := s.accessibleMatters(ctx, v.Token, matterID)
	if err != nil {
		return nil, err
	}
	q := `SELECT id, matter_id, application_id, source_step_id, assignee_user_id, to_contact_id, subject, body, status, error_message, created_at, updated_at, sent_at FROM message_drafts WHERE 1=1`
	args := []any{}
	if matterID != "" {
		q += ` AND matter_id = $1`
		args = append(args, matterID)
	}
	q += ` ORDER BY created_at DESC`
	rows, err := s.c.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MessageDraft
	for rows.Next() {
		var d MessageDraft
		var app, src, toContact sql.NullString
		var created, updated time.Time
		var sentT sql.NullTime
		if err := rows.Scan(&d.ID, &d.MatterID, &app, &src, &d.AssigneeUserID, &toContact, &d.Subject, &d.Body, &d.Status, &d.ErrorMessage, &created, &updated, &sentT); err != nil {
			return nil, err
		}
		d.ApplicationID = strPtr(app)
		d.SourceStepID = strPtr(src)
		d.ToContactID = strPtr(toContact)
		d.CreatedAt = created.UTC().Format(time.RFC3339)
		d.UpdatedAt = updated.UTC().Format(time.RFC3339)
		if sentT.Valid {
			s := sentT.Time.UTC().Format(time.RFC3339)
			d.SentAt = &s
		}
		if _, ok := allowed[d.MatterID]; !ok {
			continue
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Server) sendMessageDraft(ctx context.Context, v viewer, id string) (MessageDraft, error) {
	if s.c.DB == nil {
		return MessageDraft{}, unprocessable("database is not configured", nil)
	}
	tx, err := s.c.DB.BeginTx(ctx, nil)
	if err != nil {
		return MessageDraft{}, err
	}
	defer tx.Rollback()
	var d MessageDraft
	var app, src, toContact sql.NullString
	var created, updated time.Time
	err = tx.QueryRowContext(ctx, `SELECT id, matter_id, application_id, source_step_id, assignee_user_id, to_contact_id, subject, body, status, error_message, created_at, updated_at
FROM message_drafts WHERE id = $1 FOR UPDATE`, id).
		Scan(&d.ID, &d.MatterID, &app, &src, &d.AssigneeUserID, &toContact, &d.Subject, &d.Body, &d.Status, &d.ErrorMessage, &created, &updated)
	if err == sql.ErrNoRows {
		return MessageDraft{}, notFound()
	}
	if err != nil {
		return MessageDraft{}, err
	}
	d.ApplicationID = strPtr(app)
	d.SourceStepID = strPtr(src)
	d.ToContactID = strPtr(toContact)
	d.CreatedAt = created.UTC().Format(time.RFC3339)
	d.UpdatedAt = updated.UTC().Format(time.RFC3339)
	if !s.matterAccessible(ctx, v.Token, d.MatterID) {
		return MessageDraft{}, notFound()
	}
	if d.Status == "sent" {
		return d, nil
	}
	if d.Status != "draft" && d.Status != "failed" {
		return MessageDraft{}, conflict("message draft is not available to send")
	}
	// Any attorney, staff member or admin sends a draft, whoever it is assigned to.
	if d.AssigneeUserID != v.UserID && !v.firm() {
		return MessageDraft{}, notFound()
	}
	contactID := ""
	if d.ToContactID != nil {
		contactID = *d.ToContactID
	}
	if contactID == "" {
		contactID, err = s.matterPartyContactID(ctx, v.Token, d.MatterID, "client")
		if err != nil {
			return MessageDraft{}, err
		}
	}
	// Hold the row lock through mail and commit completion only after success.
	// A stable mail key recovers an accepted send if the final local commit fails.
	now := s.now()
	mailBody := map[string]any{"subject": d.Subject, "text": d.Body, "matter_id": d.MatterID, "to_contact_ids": []string{contactID}}
	if mailErr := s.callWithKey(ctx, http.MethodPost, "/api/v1/mail/messages", v.Token, id, mailBody, nil); mailErr != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE message_drafts SET status='failed',error_message=$2,sent_at=NULL,updated_at=$3 WHERE id=$1`, id, truncateErr(mailErr), now); err != nil {
			return MessageDraft{}, err
		}
		if d.SourceStepID != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE applied_steps SET status='open',error_message=$2,updated_at=$3 WHERE id=$1`, *d.SourceStepID, truncateErr(mailErr), now); err != nil {
				return MessageDraft{}, err
			}
		}
		if err := tx.Commit(); err != nil {
			return MessageDraft{}, err
		}
		return MessageDraft{}, mailErr
	}
	if _, err := tx.ExecContext(ctx, `UPDATE message_drafts SET status='sent',error_message='',sent_at=$2,updated_at=$2,to_contact_id=$3 WHERE id=$1`, id, now, contactID); err != nil {
		return MessageDraft{}, err
	}
	if d.SourceStepID != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE applied_steps SET status='done',error_message='',updated_at=$2 WHERE id=$1`, *d.SourceStepID, now); err != nil {
			return MessageDraft{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return MessageDraft{}, err
	}
	if d.SourceStepID != nil {
		if err := s.emit(ctx, v.Token, "workflow.step_done", "applied_step", *d.SourceStepID, d.MatterID, "Message draft sent"); err != nil {
			s.c.Log.Printf("workflows: emit workflow.step_done: %v", err)
		}
	}
	if d.SourceStepID != nil {
		if err := s.setStepMilestone(ctx, v.Token, *d.SourceStepID); err != nil {
			s.c.Log.Printf("workflows: set milestone of step %s: %v", *d.SourceStepID, err)
		}
	}
	d.Status = "sent"
	d.ErrorMessage = ""
	sent := now.Format(time.RFC3339)
	d.SentAt = &sent
	d.UpdatedAt = sent
	return d, nil
}

func (s *Server) getMessageDraft(ctx context.Context, v viewer, id string) (MessageDraft, error) {
	var d MessageDraft
	var app, src, toContact sql.NullString
	var created, updated time.Time
	var sentT sql.NullTime
	err := s.c.DB.QueryRowContext(ctx, `SELECT id, matter_id, application_id, source_step_id, assignee_user_id, to_contact_id, subject, body, status, error_message, created_at, updated_at, sent_at FROM message_drafts WHERE id = $1`, id).
		Scan(&d.ID, &d.MatterID, &app, &src, &d.AssigneeUserID, &toContact, &d.Subject, &d.Body, &d.Status, &d.ErrorMessage, &created, &updated, &sentT)
	if err == sql.ErrNoRows {
		return MessageDraft{}, notFound()
	}
	if err != nil {
		return MessageDraft{}, err
	}
	d.ApplicationID = strPtr(app)
	d.SourceStepID = strPtr(src)
	d.ToContactID = strPtr(toContact)
	d.CreatedAt = created.UTC().Format(time.RFC3339)
	d.UpdatedAt = updated.UTC().Format(time.RFC3339)
	if sentT.Valid {
		s := sentT.Time.UTC().Format(time.RFC3339)
		d.SentAt = &s
	}
	if !s.matterAccessible(ctx, v.Token, d.MatterID) {
		return MessageDraft{}, notFound()
	}
	return d, nil
}

func (s *Server) listRuns(ctx context.Context, v viewer, matterID string, page ...int) ([]Run, error) {
	if s.c.DB == nil {
		return nil, nil
	}
	limit, err := s.intSetting(ctx, "runs_page_limit")
	if err != nil {
		return nil, err
	}
	if limit < one {
		return nil, unprocessable("runs_page_limit must be positive", nil)
	}
	offset := zero
	if len(page) > zero && page[zero] > zero && page[zero] < limit {
		limit = page[zero]
	}
	if len(page) > one && page[one] > zero {
		offset = page[one]
	}
	if matterID != "" {
		if !s.matterAccessible(ctx, v.Token, matterID) {
			return nil, notFound()
		}
	}
	allowed, err := s.accessibleMatters(ctx, v.Token, matterID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, zero, len(allowed))
	for id := range allowed {
		ids = append(ids, id)
	}
	q := `SELECT id, trigger_id, event_id, event_action, matter_id, application_id, result, error_message, started_at, finished_at FROM runs WHERE (matter_id IS NULL OR matter_id=ANY($1))`
	args := []any{ids}
	if matterID != "" {
		q += ` AND matter_id=$2`
		args = append(args, matterID)
	}
	q += ` ORDER BY started_at DESC,id DESC LIMIT $` + itoa(len(args)+one) + ` OFFSET $` + itoa(len(args)+two)
	args = append(args, limit, offset)
	rows, err := s.c.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		var r Run
		var trig, ev, mid, app sql.NullString
		var started, finished time.Time
		if err := rows.Scan(&r.ID, &trig, &ev, &r.EventAction, &mid, &app, &r.Result, &r.ErrorMessage, &started, &finished); err != nil {
			return nil, err
		}
		r.TriggerID = strPtr(trig)
		r.EventID = strPtr(ev)
		r.MatterID = strPtr(mid)
		r.ApplicationID = strPtr(app)
		r.StartedAt = started.UTC().Format(time.RFC3339)
		r.FinishedAt = finished.UTC().Format(time.RFC3339)

		out = append(out, r)
	}
	return out, rows.Err()
}

func itoa(n int) string {
	if n == zero {
		return "0"
	}
	var b [16]byte
	i := len(b)
	for n > zero {
		i--
		b[i] = byte('0' + n%ten)
		n /= ten
	}
	return string(b[i:])
}

// taskDetail reads comments only after the ordinary task and matter checks.
type taskDetail struct {
	Task
	Comments []TaskComment `json:"comments"`
}

func (s *Server) taskWithComments(ctx context.Context, v viewer, id string) (taskDetail, error) {
	t, err := s.getTask(ctx, v, id)
	if err != nil {
		return taskDetail{}, err
	}
	rows, err := s.c.DB.QueryContext(ctx, `SELECT id,author_user_id,body,created_at FROM task_comments WHERE task_id=$1 ORDER BY created_at,id`, t.ID)
	if err != nil {
		return taskDetail{}, err
	}
	defer rows.Close()
	result := taskDetail{Task: t, Comments: []TaskComment{}}
	for rows.Next() {
		c := TaskComment{TaskID: t.ID}
		var created time.Time
		if err := rows.Scan(&c.ID, &c.AuthorUserID, &c.Body, &created); err != nil {
			return taskDetail{}, err
		}
		c.CreatedAt = created.UTC().Format(time.RFC3339)
		result.Comments = append(result.Comments, c)
	}
	return result, rows.Err()
}
