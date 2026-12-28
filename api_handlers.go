package workflows

import (
	"net/http"
	"strconv"
)

// JSON handlers. Forms post here with _return so screens and agents share one path (MOD-WFL-08).

// Request bodies of the handlers below; routes.go reads their tags for openapi.json.
type applyInput struct {
	TemplateID string            `json:"template_id" doc:"The workflow template to apply; its current version is used"`
	Milestones map[string]string `json:"milestones" doc:"Milestone dates by key (YYYY-MM-DD)"`
}

type moveMilestoneInput struct {
	OccursOn string `json:"occurs_on" doc:"New milestone date (YYYY-MM-DD)"`
}

type taskStatusInput struct {
	Status string `json:"status" doc:"open, done or waived"`
}

type taskCommentInput struct {
	Body string `json:"body" doc:"Comment text"`
}

func (s *Server) listTemplatesAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	list, err := s.listTemplates(r.Context(), r.URL.Query().Get("status"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": list})
}

func (s *Server) createTemplateAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	var in templateInput
	if err := bind(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	t, err := s.createTemplate(r.Context(), v, in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusCreated, t)
}

func (s *Server) getTemplateAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	view, err := s.templateView(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) updateTemplateAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	var in templateInput
	if err := bind(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	t, err := s.updateTemplate(r.Context(), r.PathValue("id"), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusOK, t)
}

func (s *Server) createVersionAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	ver, err := s.createTemplateVersion(r.Context(), v, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusCreated, ver)
}

func (s *Server) createStepAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	var in stepInput
	if err := bind(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	st, err := s.addStep(r.Context(), v, r.PathValue("id"), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusCreated, st)
}

func (s *Server) updateStepAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	var in stepInput
	if err := bind(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	st, err := s.updateStep(r.Context(), v, r.PathValue("id"), r.PathValue("step_id"), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusOK, st)
}

func (s *Server) createMilestoneAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	var in milestoneInput
	if err := bind(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	m, err := s.addMilestone(r.Context(), v, r.PathValue("id"), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusCreated, m)
}

func (s *Server) createTriggerAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	var in triggerInput
	if err := bind(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	tr, err := s.addTrigger(r.Context(), r.PathValue("id"), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusCreated, tr)
}

func (s *Server) applyWorkflowAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	var in applyInput
	if err := bind(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	matterID := r.PathValue("matter_id")
	if !s.matterAccessible(r.Context(), v.Token, matterID) {
		s.fail(w, r, notFound())
		return
	}
	app, err := s.applyWorkflow(r.Context(), v, matterID, in.TemplateID, in.Milestones)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusCreated, app)
}

func (s *Server) listApplicationsAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	matterID := r.PathValue("matter_id")
	if !s.matterAccessible(r.Context(), v.Token, matterID) {
		s.fail(w, r, notFound())
		return
	}
	list, err := s.listApplications(r.Context(), matterID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": list})
}

func (s *Server) listStepsAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	appID := r.PathValue("id")
	matterID, err := s.applicationMatterID(r.Context(), appID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.matterAccessible(r.Context(), v.Token, matterID) {
		s.fail(w, r, notFound())
		return
	}
	list, err := s.listAppliedSteps(r.Context(), appID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": list})
}

func (s *Server) listMilestonesAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	appID := r.PathValue("id")
	matterID, err := s.applicationMatterID(r.Context(), appID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.matterAccessible(r.Context(), v.Token, matterID) {
		s.fail(w, r, notFound())
		return
	}
	list, err := s.listMatterMilestones(r.Context(), appID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": list})
}

func (s *Server) moveMilestoneAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	var in moveMilestoneInput
	if err := bind(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.moveMilestone(r.Context(), v, r.PathValue("id"), r.PathValue("key"), in.OccursOn); err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) retryStepAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	inputs, err := retryInputs(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	st, err := s.retryStep(r.Context(), v, r.PathValue("id"), inputs)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusOK, st)
}

func (s *Server) listTasksAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	q := r.URL.Query()
	list, err := s.listTasks(r.Context(), v, taskQuery{
		Scope: q.Get("scope"), Status: q.Get("status"), MatterID: q.Get("matter_id"),
		AssigneeID: q.Get("assignee_user_id"), Q: q.Get("q"), Limit: tasksListRows,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": list})
}

func (s *Server) widgetTasksAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	list, err := s.listTasks(r.Context(), v, taskQuery{Scope: "mine", Status: "open", Limit: widgetTaskRows})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": list})
}

func (s *Server) getTaskAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	t, err := s.taskWithComments(r.Context(), v, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) patchTaskStatusAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	s.patchTaskAPI(w, r, v)
}

func (s *Server) createTaskAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	var in taskInput
	if err := bind(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	t, err := s.createTask(r.Context(), v, in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The matter workflow page and the creator's own queue can both
	// omit a task assigned to someone else. Show the saved task itself.
	if wantsPage(r) != "" && s.back(w, r, "/tasks?task_id="+t.ID, "message", "Task saved.") {
		return
	}
	s.done(w, r, http.StatusCreated, t)
}

func (s *Server) patchTaskAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	var in taskStatusInput
	if err := bind(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	t, err := s.patchTaskStatus(r.Context(), v, r.PathValue("id"), in.Status)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusOK, t)
}

func (s *Server) createTaskCommentAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	var in taskCommentInput
	if err := bind(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	c, err := s.addTaskComment(r.Context(), v, r.PathValue("id"), in.Body)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusCreated, c)
}

func (s *Server) listMessageDraftsAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	list, err := s.listMessageDrafts(r.Context(), v, r.URL.Query().Get("matter_id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": list})
}

func (s *Server) sendMessageDraftAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	d, err := s.sendMessageDraft(r.Context(), v, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusOK, d)
}

func (s *Server) listRunsAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	matterID := r.URL.Query().Get("matter_id")
	limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil {
		limit = zero
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	list, err := s.listRuns(r.Context(), v, matterID, limit, offset)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": list})
}

func (s *Server) searchTasksAPI(w http.ResponseWriter, r *http.Request, v viewer) {
	list, err := s.searchTasks(r.Context(), v, r.URL.Query().Get("q"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": list})
}
