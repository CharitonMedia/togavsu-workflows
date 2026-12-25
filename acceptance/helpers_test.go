package acceptance

import (
	"net/http"
	"strings"
	"time"

	workflows "github.com/CharitonMedia/togavsu-workflows"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// JSON shapes the suite reads from /m/workflows/api/. Pointer fields from the
// module decode into plain strings (null → "").

type templateRec struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	PracticeAreaID   string `json:"practice_area_id"`
	Status           string `json:"status"`
	CurrentVersionID string `json:"current_version_id"`
}

type applicationRec struct {
	ID         string `json:"id"`
	MatterID   string `json:"matter_id"`
	TemplateID string `json:"template_id"`
	VersionID  string `json:"version_id"`
}

type stepRec struct {
	ID              string        `json:"id"`
	Kind            string        `json:"kind"`
	Title           string        `json:"title"`
	MilestoneKey    string        `json:"milestone_key"`
	Status          string        `json:"status"`
	DueOn           string        `json:"due_on"`
	TaskID          string        `json:"task_id"`
	DeadlineID      string        `json:"deadline_id"`
	CalendarEventID string        `json:"calendar_event_id"`
	DocumentFileID  string        `json:"document_file_id"`
	MessageDraftID  string        `json:"message_draft_id"`
	ErrorMessage    string        `json:"error_message"`
	InstallHint     string        `json:"install_hint"`
	DocumentMissing []docsMissing `json:"document_missing"`
	OffsetDays      int           `json:"offset_days"`
	OffsetUnit      string        `json:"offset_unit"`
}

type milestoneRec struct {
	Key      string `json:"milestone_key"`
	Name     string `json:"name"`
	OccursOn string `json:"occurs_on"`
}

type taskRec struct {
	ID             string `json:"id"`
	MatterID       string `json:"matter_id"`
	Title          string `json:"title"`
	AssigneeUserID string `json:"assignee_user_id"`
	DueOn          string `json:"due_on"`
	Status         string `json:"status"`
}

type draftRec struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

type listResp[T any] struct {
	Data []T `json:"data"`
}

func (k *kit) createTemplate(who, name string) templateRec {
	k.t.Helper()
	var tm templateRec
	k.decode(k.want(k.do(who, "POST", "/api/templates", "", map[string]any{
		"name": name, "practice_area_id": k.PracticeArea,
	}), http.StatusCreated), &tm)
	if tm.ID == "" {
		k.t.Fatalf("empty template id: %+v", tm)
	}
	return tm
}

func (k *kit) addMilestone(who, templateID, key, name string, position int) {
	k.t.Helper()
	k.want(k.do(who, "POST", "/api/templates/"+templateID+"/milestones", "", map[string]any{
		"key": key, "name": name, "position": position,
	}), http.StatusCreated)
}

func (k *kit) addStep(who, templateID string, step map[string]any) {
	k.t.Helper()
	k.want(k.do(who, "POST", "/api/templates/"+templateID+"/steps", "", step), http.StatusCreated)
}

func (k *kit) addTrigger(who, templateID string, trig map[string]any) string {
	k.t.Helper()
	r := k.want(k.do(who, "POST", "/api/templates/"+templateID+"/triggers", "", trig), http.StatusCreated)
	id, _ := r.JSON["id"].(string)
	return id
}

// applyWorkflow applies the template's current version. Optional milestone date
// overrides (key → YYYY-MM-DD) merge over matter opened_on defaults.
func (k *kit) applyWorkflow(who, matter, templateID string, milestones ...map[string]string) applicationRec {
	k.t.Helper()
	body := map[string]any{"template_id": templateID}
	if len(milestones) > 0 && milestones[0] != nil {
		body["milestones"] = milestones[0]
	}
	var app applicationRec
	k.decode(k.want(k.do(who, "POST", "/api/matters/"+matter+"/apply", matter, body), http.StatusCreated), &app)
	return app
}

func (k *kit) applicationSteps(who, matter, applicationID string) []stepRec {
	k.t.Helper()
	var out listResp[stepRec]
	k.decode(k.want(k.do(who, "GET", "/api/applications/"+applicationID+"/steps", matter, nil), http.StatusOK), &out)
	return out.Data
}

func (k *kit) applicationMilestones(who, matter, applicationID string) []milestoneRec {
	k.t.Helper()
	var out listResp[milestoneRec]
	k.decode(k.want(k.do(who, "GET", "/api/applications/"+applicationID+"/milestones", matter, nil), http.StatusOK), &out)
	return out.Data
}

// moveMilestone is POST /api/applications/{id}/milestones/{key} with occurs_on.
func (k *kit) moveMilestone(who, matter, applicationID, key, occursOn string) {
	k.t.Helper()
	k.want(k.do(who, "POST", "/api/applications/"+applicationID+"/milestones/"+key, matter, map[string]any{
		"occurs_on": occursOn,
	}), http.StatusOK)
}

// markAppliedStepDone marks the step done through the real task PATCH so
// applied_steps.status follows in the same transaction (MOD-WFL-02).
func (k *kit) markAppliedStepDone(who, matter string, step stepRec) {
	k.t.Helper()
	if step.TaskID == "" {
		k.t.Fatalf("step %q has no task_id", step.Title)
	}
	k.patchTask(who, matter, step.TaskID, map[string]any{"status": "done"})
}

func (k *kit) listTasks(who, query string) []taskRec {
	k.t.Helper()
	path := "/api/tasks"
	if query != "" {
		path += "?" + query
	}
	var out listResp[taskRec]
	k.decode(k.want(k.do(who, "GET", path, "", nil), http.StatusOK), &out)
	return out.Data
}

func (k *kit) widgetTasks(who string) []taskRec {
	k.t.Helper()
	var out listResp[taskRec]
	k.decode(k.want(k.do(who, "GET", "/api/widget/my-tasks", "", nil), http.StatusOK), &out)
	return out.Data
}

func (k *kit) searchTasks(who, q string) []taskRec {
	k.t.Helper()
	var out listResp[taskRec]
	k.decode(k.want(k.do(who, "GET", "/api/search?q="+q, "", nil), http.StatusOK), &out)
	return out.Data
}

func (k *kit) createTask(who, matter, title, assignee, dueOn string) taskRec {
	k.t.Helper()
	body := map[string]any{"matter_id": matter, "title": title, "assignee_user_id": assignee}
	if dueOn != "" {
		body["due_on"] = dueOn
	}
	var t taskRec
	k.decode(k.want(k.do(who, "POST", "/api/tasks", matter, body), http.StatusCreated), &t)
	return t
}

func (k *kit) patchTask(who, matter, taskID string, body map[string]any) {
	k.t.Helper()
	k.want(k.do(who, "PATCH", "/api/tasks/"+taskID, matter, body), http.StatusOK)
}

func (k *kit) messageDrafts(who, matter string) []draftRec {
	k.t.Helper()
	path := "/api/message-drafts"
	if matter != "" {
		path += "?matter_id=" + matter
	}
	var out listResp[draftRec]
	k.decode(k.want(k.do(who, "GET", path, matter, nil), http.StatusOK), &out)
	return out.Data
}

func (k *kit) sendDraft(who, matter, draftID string) {
	k.t.Helper()
	k.want(k.do(who, "POST", "/api/message-drafts/"+draftID+"/send", matter, nil), http.StatusOK)
}

func (k *kit) getTemplate(who, id string) templateRec {
	k.t.Helper()
	var view struct {
		Template templateRec `json:"template"`
	}
	k.decode(k.want(k.do(who, "GET", "/api/templates/"+id, "", nil), http.StatusOK), &view)
	return view.Template
}

func (k *kit) currentVersionStepID(who, templateID string) string {
	k.t.Helper()
	var view struct {
		Steps []struct {
			ID string `json:"id"`
		} `json:"steps"`
	}
	k.decode(k.want(k.do(who, "GET", "/api/templates/"+templateID, "", nil), http.StatusOK), &view)
	if len(view.Steps) == 0 || view.Steps[0].ID == "" {
		k.t.Fatalf("no steps on current version: %+v", view)
	}
	return view.Steps[0].ID
}

func (k *kit) patchTemplate(who, id string, body map[string]any) {
	k.t.Helper()
	k.want(k.do(who, "PATCH", "/api/templates/"+id, "", body), http.StatusOK)
}

func (k *kit) newTemplateVersion(who, id string) {
	k.t.Helper()
	k.want(k.do(who, "POST", "/api/templates/"+id+"/versions", "", map[string]any{}), http.StatusCreated)
}

func stepByKind(steps []stepRec, kind string) stepRec {
	for _, s := range steps {
		if s.Kind == kind {
			return s
		}
	}
	return stepRec{}
}

func stepByTitle(steps []stepRec, title string) stepRec {
	for _, s := range steps {
		if s.Title == title {
			return s
		}
	}
	return stepRec{}
}

func tasksMention(tasks []taskRec, matterID, titleFrag string) bool {
	for _, t := range tasks {
		if t.MatterID == matterID && (titleFrag == "" || strings.Contains(t.Title, titleFrag)) {
			return true
		}
	}
	return false
}

func (k *kit) postEvent(body string) int {
	k.t.Helper()
	secret := k.Last(workflows.ID).Secrets["togavsu_webhook_secret"]
	headers := modulekit.SignWebhookHeaders(secret, time.Now().UTC(), []byte(body))
	req, err := http.NewRequest("POST", strings.TrimRight(k.Runtime.BaseURL(workflows.ID), "/")+"/events", strings.NewReader(body))
	if err != nil {
		k.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for name, values := range headers {
		req.Header[name] = values
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		k.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func (k *kit) fourKindTemplate(who, name string, offsetDays int) templateRec {
	k.t.Helper()
	tm := k.createTemplate(who, name)
	k.addMilestone(who, tm.ID, "matter_opened", "Matter opened", 0)
	base := map[string]any{
		"milestone_key": "matter_opened", "offset_days": offsetDays, "offset_unit": "business",
		"assignee_rule": "responsible_attorney",
	}
	task := copyMap(base)
	task["kind"] = "task"
	task["title"] = "Open file checklist"
	task["position"] = 0
	k.addStep(who, tm.ID, task)

	dl := copyMap(base)
	dl["kind"] = "deadline"
	dl["title"] = "Petition deadline"
	dl["position"] = 1
	k.addStep(who, tm.ID, dl)

	cal := copyMap(base)
	cal["kind"] = "calendar_event"
	cal["title"] = "Client kickoff"
	cal["calendar_kind"] = "client_meeting"
	cal["position"] = 2
	k.addStep(who, tm.ID, cal)

	doc := copyMap(base)
	doc["kind"] = "document"
	doc["title"] = "Engagement letter"
	doc["document_template_id"] = "tmpl-fixture"
	doc["position"] = 3
	k.addStep(who, tm.ID, doc)
	return tm
}

func copyMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in)+4)
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (k *kit) coreDeadlineDue(who, deadlineID string) string {
	k.t.Helper()
	var d struct {
		DueOn string `json:"due_on"`
	}
	r := k.coreJSON(who, "/api/v1/deadlines/"+deadlineID, &d)
	if r.Code != http.StatusOK {
		k.t.Fatalf("deadline %s: %d %s", deadlineID, r.Code, r.Body)
	}
	return d.DueOn
}
