package workflows

import (
	"encoding/json"
	"time"
)

// Domain rows mirror mod_workflows. Handlers and pages share these shapes.

type Template struct {
	ID               string  `json:"id"`
	Name             string  `json:"name"`
	PracticeAreaID   *string `json:"practice_area_id,omitempty"`
	Status           string  `json:"status"`
	CurrentVersionID *string `json:"current_version_id,omitempty"`
	CreatedBy        string  `json:"created_by"`
	CreatedAt        string  `json:"created_at"`
	UpdatedAt        string  `json:"updated_at"`
}

type TemplateVersion struct {
	ID            string `json:"id"`
	TemplateID    string `json:"template_id"`
	VersionNumber int    `json:"version_number"`
	CreatedBy     string `json:"created_by"`
	CreatedAt     string `json:"created_at"`
}

type Milestone struct {
	ID        string `json:"id"`
	VersionID string `json:"version_id"`
	Key       string `json:"key"`
	Name      string `json:"name"`
	Position  int    `json:"position"`
}

type Step struct {
	ID                 string  `json:"id"`
	VersionID          string  `json:"version_id"`
	Kind               string  `json:"kind"`
	Title              string  `json:"title"`
	MilestoneKey       string  `json:"milestone_key"`
	OffsetDays         int     `json:"offset_days"`
	OffsetUnit         string  `json:"offset_unit"`
	AssigneeRule       string  `json:"assignee_rule"`
	AssigneeUserID     *string `json:"assignee_user_id,omitempty"`
	CalendarKind       *string `json:"calendar_kind,omitempty"`
	DocumentTemplateID *string `json:"document_template_id,omitempty"`
	MessageSubject     string  `json:"message_subject"`
	MessageBody        string  `json:"message_body"`
	MessageAutoSend    bool    `json:"message_auto_send"`
	MessageToRole      string  `json:"message_to_role,omitempty"`
	SetsMilestoneKey   string  `json:"sets_milestone_key"`
	Position           int     `json:"position"`
}

type Trigger struct {
	ID             string  `json:"id"`
	TemplateID     string  `json:"template_id"`
	EventAction    string  `json:"event_action"`
	PracticeAreaID *string `json:"practice_area_id,omitempty"`
	FieldPath      string  `json:"field_path"`
	FieldValue     string  `json:"field_value"`
	Mode           string  `json:"mode"`
	StepID         *string `json:"step_id,omitempty"`
	Active         bool    `json:"active"`
	CreatedAt      string  `json:"created_at"`
}

type TemplateView struct {
	Template   Template          `json:"template"`
	Versions   []TemplateVersion `json:"versions"`
	Milestones []Milestone       `json:"milestones"`
	Steps      []Step            `json:"steps"`
	Triggers   []Trigger         `json:"triggers"`
}

type Application struct {
	ID            string  `json:"id"`
	MatterID      string  `json:"matter_id"`
	TemplateID    string  `json:"template_id"`
	VersionID     string  `json:"version_id"`
	AppliedAt     string  `json:"applied_at"`
	AppliedBy     *string `json:"applied_by,omitempty"`
	TriggerID     *string `json:"trigger_id,omitempty"`
	SourceEventID *string `json:"source_event_id,omitempty"`
	TemplateName  string  `json:"template_name,omitempty"`
}

type MatterMilestone struct {
	ID            string  `json:"id"`
	ApplicationID string  `json:"application_id"`
	MilestoneKey  string  `json:"milestone_key"`
	Name          string  `json:"name"`
	OccursOn      *string `json:"occurs_on,omitempty"`
}

type AppliedStep struct {
	ID                 string  `json:"id"`
	ApplicationID      string  `json:"application_id"`
	TemplateStepID     string  `json:"template_step_id"`
	Kind               string  `json:"kind"`
	Title              string  `json:"title"`
	MilestoneKey       string  `json:"milestone_key"`
	OffsetDays         int     `json:"offset_days"`
	OffsetUnit         string  `json:"offset_unit"`
	AssigneeRule       string  `json:"assignee_rule"`
	AssigneeUserID     *string `json:"assignee_user_id,omitempty"`
	CalendarKind       *string `json:"calendar_kind,omitempty"`
	DocumentTemplateID *string `json:"document_template_id,omitempty"`
	MessageSubject     string  `json:"message_subject"`
	MessageBody        string  `json:"message_body"`
	MessageAutoSend    bool    `json:"message_auto_send"`
	MessageToRole      string  `json:"message_to_role,omitempty"`
	SetsMilestoneKey   string  `json:"sets_milestone_key"`
	Status             string  `json:"status"`
	DueOn              *string `json:"due_on,omitempty"`
	TaskID             *string `json:"task_id,omitempty"`
	DeadlineID         *string `json:"deadline_id,omitempty"`
	CalendarEventID    *string `json:"calendar_event_id,omitempty"`
	DocumentFileID     *string `json:"document_file_id,omitempty"`
	MessageDraftID     *string `json:"message_draft_id,omitempty"`
	ErrorMessage       string  `json:"error_message"`
	Position           int     `json:"position"`
	UpdatedAt          string  `json:"updated_at"`
	// InstallHint is set when a document step failed because documents is not linked.
	InstallHint string `json:"install_hint,omitempty"`
	// DocumentMissing lists the values Documents asked for on its last refusal.
	DocumentMissing []missingValue `json:"document_missing,omitempty"`
}

type Task struct {
	ID             string  `json:"id"`
	MatterID       string  `json:"matter_id"`
	Title          string  `json:"title"`
	AssigneeUserID string  `json:"assignee_user_id"`
	DueOn          *string `json:"due_on,omitempty"`
	Status         string  `json:"status"`
	SourceStepID   *string `json:"source_step_id,omitempty"`
	ApplicationID  *string `json:"application_id,omitempty"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
	CreatedBy      *string `json:"created_by,omitempty"`
	MatterNumber   string  `json:"matter_number,omitempty"`
	MatterName     string  `json:"matter_name,omitempty"`
}

type TaskComment struct {
	ID           string `json:"id"`
	TaskID       string `json:"task_id"`
	AuthorUserID string `json:"author_user_id"`
	Body         string `json:"body"`
	CreatedAt    string `json:"created_at"`
}

type MessageDraft struct {
	ID             string  `json:"id"`
	MatterID       string  `json:"matter_id"`
	ApplicationID  *string `json:"application_id,omitempty"`
	SourceStepID   *string `json:"source_step_id,omitempty"`
	AssigneeUserID string  `json:"assignee_user_id"`
	ToContactID    *string `json:"to_contact_id,omitempty"`
	Subject        string  `json:"subject"`
	Body           string  `json:"body"`
	Status         string  `json:"status"`
	ErrorMessage   string  `json:"error_message"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
	SentAt         *string `json:"sent_at,omitempty"`
}

type Run struct {
	ID            string  `json:"id"`
	TriggerID     *string `json:"trigger_id,omitempty"`
	EventID       *string `json:"event_id,omitempty"`
	EventAction   string  `json:"event_action"`
	MatterID      *string `json:"matter_id,omitempty"`
	ApplicationID *string `json:"application_id,omitempty"`
	Result        string  `json:"result"`
	ErrorMessage  string  `json:"error_message"`
	StartedAt     string  `json:"started_at"`
	FinishedAt    string  `json:"finished_at"`
}

type coreMatter struct {
	ID                        string   `json:"id"`
	Number                    string   `json:"number"`
	Name                      string   `json:"name"`
	PracticeAreaID            string   `json:"practice_area_id"`
	Status                    string   `json:"status"`
	OpenedOn                  string   `json:"opened_on"`
	ResponsibleAttorneyUserID *string  `json:"responsible_attorney_user_id"`
	AssignedStaffUserIDs      []string `json:"assigned_staff_user_ids"`
	Stage                     string   `json:"stage"`
	Court                     string   `json:"court"`
	CountyID                  *string  `json:"county_id"`
	CaseNumber                string   `json:"case_number"`
	ClientPosition            string   `json:"client_position"`
	BillingType               string   `json:"billing_type"`
	ClosedOn                  *string  `json:"closed_on"`
	UpdatedAt                 string   `json:"updated_at"`
	CustomFields              []struct {
		Key   string          `json:"key"`
		Value json.RawMessage `json:"value"`
	} `json:"custom_fields"`
}

type dirUser struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Roles  []string `json:"roles"`
	Active bool     `json:"active"`
}

type area struct{ ID, Name string }

type taskQuery struct {
	Scope      string // mine, team, or empty (all visible)
	Status     string
	MatterID   string
	AssigneeID string
	Q          string
	Limit      int
}

// now returns the server clock.
func (s *Server) now() time.Time { return s.c.Now().UTC() }
