package workflows

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"
)

// Store and template CRUD. apply.go (parallel agent) owns applyWorkflow / moveMilestone /
// retryStep / document+message execution; stubs below compile until that file lands.

func nullStr(p *string) any {
	if p == nil || *p == "" {
		return nil
	}
	return *p
}

func strPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	s := ns.String
	return &s
}

func datePtr(ns sql.NullTime) *string {
	if !ns.Valid {
		return nil
	}
	s := ns.Time.Format(time.DateOnly)
	return &s
}

func (s *Server) listTemplates(ctx context.Context, status string) ([]Template, error) {
	if s.c.DB == nil {
		return nil, nil
	}
	q := `SELECT id, name, practice_area_id, status, current_version_id, created_by, created_at, updated_at FROM templates`
	args := []any{}
	if status == "" || status == "active" {
		q += ` WHERE status = $1`
		args = append(args, "active")
	} else if status != "any" {
		q += ` WHERE status = $1`
		args = append(args, status)
	}
	q += ` ORDER BY name`
	rows, err := s.c.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Template
	for rows.Next() {
		var t Template
		var pa, cv sql.NullString
		var created, updated time.Time
		if err := rows.Scan(&t.ID, &t.Name, &pa, &t.Status, &cv, &t.CreatedBy, &created, &updated); err != nil {
			return nil, err
		}
		t.PracticeAreaID = strPtr(pa)
		t.CurrentVersionID = strPtr(cv)
		t.CreatedAt = created.UTC().Format(time.RFC3339)
		t.UpdatedAt = updated.UTC().Format(time.RFC3339)
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Server) templateView(ctx context.Context, id string) (TemplateView, error) {
	if s.c.DB == nil {
		return TemplateView{}, notFound()
	}
	var t Template
	var pa, cv sql.NullString
	var created, updated time.Time
	err := s.c.DB.QueryRowContext(ctx, `SELECT id, name, practice_area_id, status, current_version_id, created_by, created_at, updated_at FROM templates WHERE id = $1`, id).
		Scan(&t.ID, &t.Name, &pa, &t.Status, &cv, &t.CreatedBy, &created, &updated)
	if err == sql.ErrNoRows {
		return TemplateView{}, notFound()
	}
	if err != nil {
		return TemplateView{}, err
	}
	t.PracticeAreaID = strPtr(pa)
	t.CurrentVersionID = strPtr(cv)
	t.CreatedAt = created.UTC().Format(time.RFC3339)
	t.UpdatedAt = updated.UTC().Format(time.RFC3339)
	view := TemplateView{Template: t}
	view.Versions, err = s.templateVersions(ctx, id)
	if err != nil {
		return TemplateView{}, err
	}
	vid := ""
	if t.CurrentVersionID != nil {
		vid = *t.CurrentVersionID
	}
	if vid != "" {
		view.Milestones, err = s.versionMilestones(ctx, vid)
		if err != nil {
			return TemplateView{}, err
		}
		view.Steps, err = s.versionSteps(ctx, vid)
		if err != nil {
			return TemplateView{}, err
		}
	}
	view.Triggers, err = s.templateTriggers(ctx, id)
	return view, err
}

func (s *Server) templateVersions(ctx context.Context, templateID string) ([]TemplateVersion, error) {
	rows, err := s.c.DB.QueryContext(ctx, `SELECT id, template_id, version_number, created_by, created_at FROM template_versions WHERE template_id = $1 ORDER BY version_number DESC`, templateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TemplateVersion
	for rows.Next() {
		var v TemplateVersion
		var at time.Time
		if err := rows.Scan(&v.ID, &v.TemplateID, &v.VersionNumber, &v.CreatedBy, &at); err != nil {
			return nil, err
		}
		v.CreatedAt = at.UTC().Format(time.RFC3339)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Server) versionMilestones(ctx context.Context, versionID string) ([]Milestone, error) {
	rows, err := s.c.DB.QueryContext(ctx, `SELECT id, version_id, key, name, position FROM milestones WHERE version_id = $1 ORDER BY position`, versionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Milestone
	for rows.Next() {
		var m Milestone
		if err := rows.Scan(&m.ID, &m.VersionID, &m.Key, &m.Name, &m.Position); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Server) versionSteps(ctx context.Context, versionID string) ([]Step, error) {
	rows, err := s.c.DB.QueryContext(ctx, `SELECT id, version_id, kind, title, milestone_key, offset_days, offset_unit, assignee_rule, assignee_user_id, calendar_kind, document_template_id, message_subject, message_body, message_auto_send, COALESCE(message_to_role, 'client'), sets_milestone_key, position FROM steps WHERE version_id = $1 ORDER BY position`, versionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Step
	for rows.Next() {
		var st Step
		var auid, ck, dtid sql.NullString
		if err := rows.Scan(&st.ID, &st.VersionID, &st.Kind, &st.Title, &st.MilestoneKey, &st.OffsetDays, &st.OffsetUnit, &st.AssigneeRule, &auid, &ck, &dtid, &st.MessageSubject, &st.MessageBody, &st.MessageAutoSend, &st.MessageToRole, &st.SetsMilestoneKey, &st.Position); err != nil {
			return nil, err
		}
		st.AssigneeUserID = strPtr(auid)
		st.CalendarKind = strPtr(ck)
		st.DocumentTemplateID = strPtr(dtid)
		out = append(out, st)
	}
	return out, rows.Err()
}

func (s *Server) templateTriggers(ctx context.Context, templateID string) ([]Trigger, error) {
	rows, err := s.c.DB.QueryContext(ctx, `SELECT id, template_id, event_action, practice_area_id, field_path, field_value, mode, step_id, active, created_at FROM triggers WHERE template_id = $1 ORDER BY created_at`, templateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Trigger
	for rows.Next() {
		var tr Trigger
		var pa, sid sql.NullString
		var at time.Time
		if err := rows.Scan(&tr.ID, &tr.TemplateID, &tr.EventAction, &pa, &tr.FieldPath, &tr.FieldValue, &tr.Mode, &sid, &tr.Active, &at); err != nil {
			return nil, err
		}
		tr.PracticeAreaID = strPtr(pa)
		tr.StepID = strPtr(sid)
		tr.CreatedAt = at.UTC().Format(time.RFC3339)
		out = append(out, tr)
	}
	return out, rows.Err()
}

type templateInput struct {
	Name           string  `json:"name" doc:"Template name"`
	PracticeAreaID *string `json:"practice_area_id" doc:"Practice area id; empty means any"`
	Status         string  `json:"status" doc:"active or archived (edit only)"`
}

func (s *Server) createTemplate(ctx context.Context, v viewer, in templateInput) (Template, error) {
	if s.c.DB == nil {
		return Template{}, unprocessable("database is not configured", nil)
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return Template{}, unprocessable("name is required", nil)
	}
	now := s.now()
	tid, vid := newID(), newID()
	tx, err := s.c.DB.BeginTx(ctx, nil)
	if err != nil {
		return Template{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO templates (id, name, practice_area_id, status, created_by, created_at, updated_at) VALUES ($1,$2,$3,'active',$4,$5,$5)`,
		tid, name, nullStr(in.PracticeAreaID), v.UserID, now); err != nil {
		return Template{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO template_versions (id, template_id, version_number, created_by, created_at) VALUES ($1,$2,1,$3,$4)`,
		vid, tid, v.UserID, now); err != nil {
		return Template{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE templates SET current_version_id = $1, updated_at = $2 WHERE id = $3`, vid, now, tid); err != nil {
		return Template{}, err
	}
	if err := tx.Commit(); err != nil {
		return Template{}, err
	}
	return Template{ID: tid, Name: name, PracticeAreaID: in.PracticeAreaID, Status: "active", CurrentVersionID: &vid, CreatedBy: v.UserID, CreatedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339)}, nil
}

func (s *Server) updateTemplate(ctx context.Context, id string, in templateInput) (Template, error) {
	view, err := s.templateView(ctx, id)
	if err != nil {
		return Template{}, err
	}
	t := view.Template
	if n := strings.TrimSpace(in.Name); n != "" {
		t.Name = n
	}
	if in.PracticeAreaID != nil {
		t.PracticeAreaID = in.PracticeAreaID
	}
	if in.Status == "active" || in.Status == "archived" {
		t.Status = in.Status
	}
	now := s.now()
	_, err = s.c.DB.ExecContext(ctx, `UPDATE templates SET name = $1, practice_area_id = $2, status = $3, updated_at = $4 WHERE id = $5`,
		t.Name, nullStr(t.PracticeAreaID), t.Status, now, id)
	if err != nil {
		return Template{}, err
	}
	t.UpdatedAt = now.Format(time.RFC3339)
	return t, nil
}

// createTemplateVersion clones the current version's milestones and steps into a
// new version and points current at it. Applied matters keep their old version_id
// (MOD-WFL-03).
func (s *Server) createTemplateVersion(ctx context.Context, v viewer, templateID string) (TemplateVersion, error) {
	view, err := s.templateView(ctx, templateID)
	if err != nil {
		return TemplateVersion{}, err
	}
	tx, err := s.c.DB.BeginTx(ctx, nil)
	if err != nil {
		return TemplateVersion{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT id FROM templates WHERE id=$1 FOR UPDATE`, templateID); err != nil {
		return TemplateVersion{}, err
	}
	ver, err := s.cloneTemplateVersion(ctx, tx, v, templateID, view)
	if err != nil {
		return TemplateVersion{}, err
	}
	if err := tx.Commit(); err != nil {
		return TemplateVersion{}, err
	}
	return ver, nil
}

func (s *Server) cloneTemplateVersion(ctx context.Context, tx *sql.Tx, v viewer, templateID string, view TemplateView) (TemplateVersion, error) {
	now := s.now()
	vid := newID()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version_number), 0) + 1 FROM template_versions WHERE template_id = $1`, templateID).Scan(&n); err != nil {
		return TemplateVersion{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO template_versions (id, template_id, version_number, created_by, created_at) VALUES ($1,$2,$3,$4,$5)`,
		vid, templateID, n, v.UserID, now); err != nil {
		return TemplateVersion{}, err
	}
	for _, m := range view.Milestones {
		if _, err := tx.ExecContext(ctx, `INSERT INTO milestones (id, version_id, key, name, position) VALUES ($1,$2,$3,$4,$5)`,
			newID(), vid, m.Key, m.Name, m.Position); err != nil {
			return TemplateVersion{}, err
		}
	}
	for _, st := range view.Steps {
		toRole := st.MessageToRole
		if toRole == "" {
			toRole = "client"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO steps (id, version_id, kind, title, milestone_key, offset_days, offset_unit, assignee_rule, assignee_user_id, calendar_kind, document_template_id, message_subject, message_body, message_auto_send, message_to_role, position, sets_milestone_key)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)`,
			newID(), vid, st.Kind, st.Title, st.MilestoneKey, st.OffsetDays, st.OffsetUnit, st.AssigneeRule,
			nullStr(st.AssigneeUserID), nullStr(st.CalendarKind), nullStr(st.DocumentTemplateID), st.MessageSubject, st.MessageBody, st.MessageAutoSend, toRole, st.Position, st.SetsMilestoneKey); err != nil {
			return TemplateVersion{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE templates SET current_version_id = $1, updated_at = $2 WHERE id = $3`, vid, now, templateID); err != nil {
		return TemplateVersion{}, err
	}
	return TemplateVersion{ID: vid, TemplateID: templateID, VersionNumber: n, CreatedBy: v.UserID, CreatedAt: now.Format(time.RFC3339)}, nil
}

// ensureEditableVersion returns the current version id to edit. When any matter has
// applied that version, it forks a new version first so applied snapshots stay fixed.
func (s *Server) ensureEditableVersion(ctx context.Context, v viewer, templateID string) (string, error) {
	tx, err := s.c.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var current sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT current_version_id FROM templates WHERE id=$1 FOR UPDATE`, templateID).Scan(&current); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", notFound()
		}
		return "", err
	}
	if !current.Valid {
		return "", unprocessable("template has no current version", nil)
	}
	vid := current.String
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM applications WHERE version_id=$1`, vid).Scan(&n); err != nil {
		return "", err
	}
	if n > zero {
		view, err := s.templateView(ctx, templateID)
		if err != nil {
			return "", err
		}
		ver, err := s.cloneTemplateVersion(ctx, tx, v, templateID, view)
		if err != nil {
			return "", err
		}
		vid = ver.ID
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return vid, nil
}

type milestoneInput struct {
	Key      string `json:"key" doc:"Lowercase key, letters, digits and underscores"`
	Name     string `json:"name" doc:"Milestone name"`
	Position int    `json:"position" doc:"Sort order"`
}

func (s *Server) addMilestone(ctx context.Context, v viewer, templateID string, in milestoneInput) (Milestone, error) {
	vid, err := s.ensureEditableVersion(ctx, v, templateID)
	if err != nil {
		return Milestone{}, err
	}
	key := strings.TrimSpace(in.Key)
	name := strings.TrimSpace(in.Name)
	if key == "" || name == "" {
		return Milestone{}, unprocessable("key and name are required", nil)
	}
	m := Milestone{ID: newID(), VersionID: vid, Key: key, Name: name, Position: in.Position}
	_, err = s.c.DB.ExecContext(ctx, `INSERT INTO milestones (id, version_id, key, name, position) VALUES ($1,$2,$3,$4,$5)`,
		m.ID, m.VersionID, m.Key, m.Name, m.Position)
	return m, err
}

type stepInput struct {
	Kind               *string `json:"kind" doc:"task, deadline, calendar_event, document or message"`
	Title              *string `json:"title" doc:"Step title"`
	MilestoneKey       *string `json:"milestone_key" doc:"Milestone the step is timed from"`
	OffsetDays         *int    `json:"offset_days" doc:"Days after the milestone (negative for before)"`
	OffsetUnit         *string `json:"offset_unit" doc:"business or calendar"`
	AssigneeRule       *string `json:"assignee_rule" doc:"responsible_attorney, paralegal or named_user"`
	AssigneeUserID     *string `json:"assignee_user_id" doc:"User id when assignee_rule is named_user; an active admin, attorney or staff user"`
	CalendarKind       *string `json:"calendar_kind" doc:"Calendar event kind for calendar_event steps"`
	DocumentTemplateID *string `json:"document_template_id" doc:"Document template id for document steps"`
	MessageSubject     *string `json:"message_subject" doc:"Subject for message steps"`
	MessageBody        *string `json:"message_body" doc:"Body for message steps"`
	MessageAutoSend    *bool   `json:"message_auto_send" doc:"Send the message without a person confirming"`
	MessageToRole      *string `json:"message_to_role" doc:"Party role the message goes to (default client)"`
	SetsMilestoneKey   *string `json:"sets_milestone_key" doc:"Milestone this step sets to the day it is done"`
	Position           *int    `json:"position" doc:"Sort order"`
}

// pickDocumentTemplate refuses a document step that names no template.
const pickDocumentTemplate = "Pick a document template."

func hasDocumentTemplate(id *string) bool {
	return id != nil && strings.TrimSpace(*id) != ""
}

func (s *Server) updateStep(ctx context.Context, v viewer, templateID, stepID string, in stepInput) (Step, error) {
	view, err := s.templateView(ctx, templateID)
	if err != nil {
		return Step{}, err
	}
	if view.Template.CurrentVersionID == nil {
		return Step{}, unprocessable("template has no current version", nil)
	}
	var prior Step
	for _, st := range view.Steps {
		if st.ID == stepID {
			prior = st
			break
		}
	}
	if prior.ID == "" {
		return Step{}, notFound()
	}
	vid, err := s.ensureEditableVersion(ctx, v, templateID)
	if err != nil {
		return Step{}, err
	}
	found := prior
	if vid != prior.VersionID {
		steps, err := s.versionSteps(ctx, vid)
		if err != nil {
			return Step{}, err
		}
		found = Step{}
		for _, st := range steps {
			if st.Title == prior.Title && st.Kind == prior.Kind && st.Position == prior.Position {
				found = st
				break
			}
		}
		if found.ID == "" {
			return Step{}, notFound()
		}
	}
	if in.Title != nil && strings.TrimSpace(*in.Title) != "" {
		found.Title = strings.TrimSpace(*in.Title)
	}
	if in.MilestoneKey != nil && strings.TrimSpace(*in.MilestoneKey) != "" {
		found.MilestoneKey = strings.TrimSpace(*in.MilestoneKey)
	}
	if in.Kind != nil && *in.Kind != "" {
		found.Kind = *in.Kind
	}
	if in.OffsetUnit != nil && *in.OffsetUnit != "" {
		found.OffsetUnit = *in.OffsetUnit
	}
	if in.AssigneeRule != nil && *in.AssigneeRule != "" {
		found.AssigneeRule = *in.AssigneeRule
	}
	if in.OffsetDays != nil {
		found.OffsetDays = *in.OffsetDays
	}
	if in.AssigneeUserID != nil {
		found.AssigneeUserID = in.AssigneeUserID
	}
	if in.CalendarKind != nil {
		found.CalendarKind = in.CalendarKind
	}
	if in.DocumentTemplateID != nil {
		found.DocumentTemplateID = in.DocumentTemplateID
	}
	if in.MessageSubject != nil {
		found.MessageSubject = *in.MessageSubject
	}
	if in.MessageBody != nil {
		found.MessageBody = *in.MessageBody
	}
	if in.MessageAutoSend != nil {
		found.MessageAutoSend = *in.MessageAutoSend
	}
	if in.MessageToRole != nil {
		found.MessageToRole = *in.MessageToRole
	}
	if in.Position != nil {
		found.Position = *in.Position
	}
	if in.SetsMilestoneKey != nil {
		found.SetsMilestoneKey = strings.TrimSpace(*in.SetsMilestoneKey)
	}
	if !validSetsMilestone(found.SetsMilestoneKey) {
		return Step{}, unprocessable(setsMilestoneRule, nil)
	}
	if found.Kind == "document" && !hasDocumentTemplate(found.DocumentTemplateID) {
		return Step{}, unprocessable(pickDocumentTemplate, nil)
	}
	toRole := found.MessageToRole
	if toRole == "" {
		toRole = "client"
	}
	if !validMessageRole(toRole) {
		return Step{}, unprocessable("message_to_role must be client, opposing party or other", nil)
	}
	rule, assignee, err := s.normalizeAssignee(ctx, v.Token, found.AssigneeRule, found.AssigneeUserID)
	if err != nil {
		return Step{}, err
	}
	found.AssigneeRule = rule
	found.AssigneeUserID = assignee
	_, err = s.c.DB.ExecContext(ctx, `UPDATE steps SET kind = $2, title = $3, milestone_key = $4, offset_days = $5, offset_unit = $6,
assignee_rule = $7, assignee_user_id = $8, calendar_kind = $9, document_template_id = $10, message_subject = $11,
message_body = $12, message_auto_send = $13, message_to_role = $14, position = $15, sets_milestone_key = $17 WHERE id = $1 AND version_id = $16`,
		found.ID, found.Kind, found.Title, found.MilestoneKey, found.OffsetDays, found.OffsetUnit, found.AssigneeRule,
		nullStr(found.AssigneeUserID), nullStr(found.CalendarKind), nullStr(found.DocumentTemplateID), found.MessageSubject,
		found.MessageBody, found.MessageAutoSend, toRole, found.Position, vid, found.SetsMilestoneKey)
	return found, err
}

func (s *Server) addStep(ctx context.Context, v viewer, templateID string, in stepInput) (Step, error) {
	vid, err := s.ensureEditableVersion(ctx, v, templateID)
	if err != nil {
		return Step{}, err
	}
	title, milestone := "", ""
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	if in.MilestoneKey != nil {
		milestone = strings.TrimSpace(*in.MilestoneKey)
	}
	if title == "" || milestone == "" {
		return Step{}, unprocessable("title and milestone_key are required", nil)
	}
	unit := "business"
	if in.OffsetUnit != nil && *in.OffsetUnit != "" {
		unit = *in.OffsetUnit
	} else if def, err := s.stringSetting(ctx, "default_offset_unit"); err == nil && def != "" {
		unit = def
	}
	rule := "responsible_attorney"
	if in.AssigneeRule != nil && *in.AssigneeRule != "" {
		rule = *in.AssigneeRule
	}
	kind := ""
	if in.Kind != nil {
		kind = *in.Kind
	}
	offset := zero
	if in.OffsetDays != nil {
		offset = *in.OffsetDays
	}
	pos := zero
	if in.Position != nil {
		pos = *in.Position
	}
	subj, body := "", ""
	if in.MessageSubject != nil {
		subj = *in.MessageSubject
	}
	if in.MessageBody != nil {
		body = *in.MessageBody
	}
	auto := false
	if in.MessageAutoSend != nil {
		auto = *in.MessageAutoSend
	}
	toRole := "client"
	if in.MessageToRole != nil && *in.MessageToRole != "" {
		toRole = *in.MessageToRole
	}
	if !validMessageRole(toRole) {
		return Step{}, unprocessable("message_to_role must be client, opposing party or other", nil)
	}
	sets := ""
	if in.SetsMilestoneKey != nil {
		sets = strings.TrimSpace(*in.SetsMilestoneKey)
	}
	if !validSetsMilestone(sets) {
		return Step{}, unprocessable(setsMilestoneRule, nil)
	}
	if kind == "document" && !hasDocumentTemplate(in.DocumentTemplateID) {
		return Step{}, unprocessable(pickDocumentTemplate, nil)
	}
	rule, assignee, err := s.normalizeAssignee(ctx, v.Token, rule, in.AssigneeUserID)
	if err != nil {
		return Step{}, err
	}
	st := Step{
		ID: newID(), VersionID: vid, Kind: kind, Title: title,
		MilestoneKey: milestone, OffsetDays: offset, OffsetUnit: unit,
		AssigneeRule: rule, AssigneeUserID: assignee, CalendarKind: in.CalendarKind,
		DocumentTemplateID: in.DocumentTemplateID, MessageSubject: subj, MessageBody: body,
		MessageAutoSend: auto, MessageToRole: toRole, SetsMilestoneKey: sets, Position: pos,
	}
	_, err = s.c.DB.ExecContext(ctx, `INSERT INTO steps (id, version_id, kind, title, milestone_key, offset_days, offset_unit, assignee_rule, assignee_user_id, calendar_kind, document_template_id, message_subject, message_body, message_auto_send, message_to_role, position, sets_milestone_key)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)`,
		st.ID, st.VersionID, st.Kind, st.Title, st.MilestoneKey, st.OffsetDays, st.OffsetUnit, st.AssigneeRule,
		nullStr(st.AssigneeUserID), nullStr(st.CalendarKind), nullStr(st.DocumentTemplateID), st.MessageSubject, st.MessageBody, st.MessageAutoSend, st.MessageToRole, st.Position, st.SetsMilestoneKey)
	return st, err
}

type triggerInput struct {
	EventAction    string  `json:"event_action" doc:"Event that fires the trigger"`
	PracticeAreaID *string `json:"practice_area_id" doc:"Only matters in this practice area; empty means any"`
	FieldPath      string  `json:"field_path" doc:"Field to match (status, stage, court, case_number, county_id, billing_type, custom.key; deadline: status; calendar: kind)"`
	FieldValue     string  `json:"field_value" doc:"Value the field must have"`
	Mode           string  `json:"mode" doc:"apply_workflow or run_step"`
	StepID         *string `json:"step_id" doc:"Step to run when mode is run_step"`
	Active         *bool   `json:"active" doc:"Whether the trigger fires"`
}

func (s *Server) addTrigger(ctx context.Context, templateID string, in triggerInput) (Trigger, error) {
	view, err := s.templateView(ctx, templateID)
	if err != nil {
		return Trigger{}, err
	}
	in.EventAction = strings.TrimSpace(in.EventAction)
	if in.EventAction == "" {
		return Trigger{}, unprocessable("event_action is required", nil)
	}
	if !knownTriggerEvent(in.EventAction) {
		// A trigger on an event the module never hears would never fire.
		var names []string
		for _, e := range triggerEvents {
			names = append(names, e.Action)
		}
		return Trigger{}, unprocessable("event_action must be one of "+strings.Join(names, ", "), nil)
	}
	if in.Mode == "" {
		in.Mode = "apply_workflow"
	}
	switch in.Mode {
	case "apply_workflow":
		in.StepID = nil
	case "run_step":
		// The step must be on the current version, which is what the trigger runs.
		found := false
		for _, st := range view.Steps {
			found = found || (in.StepID != nil && st.ID == *in.StepID)
		}
		if !found {
			return Trigger{}, unprocessable("a run_step trigger needs step_id, a step on the current template version", nil)
		}
	default:
		return Trigger{}, unprocessable("mode must be apply_workflow or run_step", nil)
	}
	now := s.now()
	tr := Trigger{ID: newID(), TemplateID: templateID, EventAction: in.EventAction, PracticeAreaID: in.PracticeAreaID,
		FieldPath: in.FieldPath, FieldValue: in.FieldValue, Mode: in.Mode, StepID: in.StepID, Active: true, CreatedAt: now.Format(time.RFC3339)}
	if in.Active != nil {
		tr.Active = *in.Active
	}
	_, err = s.c.DB.ExecContext(ctx, `INSERT INTO triggers (id, template_id, event_action, practice_area_id, field_path, field_value, mode, step_id, active, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		tr.ID, tr.TemplateID, tr.EventAction, nullStr(tr.PracticeAreaID), tr.FieldPath, tr.FieldValue, tr.Mode, nullStr(tr.StepID), tr.Active, now)
	return tr, err
}

// milestoneKeyPattern is the milestones.key rule from the schema.
var milestoneKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

const setsMilestoneRule = "sets_milestone_key must be empty or a milestone key (lowercase letters, digits and underscores)"

// validSetsMilestone reports whether key may name the milestone a step sets when it
// completes. Empty means none.
func validSetsMilestone(key string) bool {
	return key == "" || milestoneKeyPattern.MatchString(key)
}

func validMessageRole(role string) bool {
	return role == "client" || role == "opposing party" || role == "other"
}
