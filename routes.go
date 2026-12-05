package workflows

import (
	"net/http"
	"regexp"
	"sort"
	"strings"
)

// route is one page or JSON endpoint. Every JSON endpoint is listed in
// /api/openapi.json so an agent reaches what a person reaches (MOD-WFL-08).
type route struct {
	Method  string
	Path    string
	Summary string
	Admin   bool
	Page    bool
	h       func(http.ResponseWriter, *http.Request, viewer)
	handler http.HandlerFunc
}

func (s *Server) routes() []route {
	rs := []route{
		// Pages.
		{Method: "GET", Path: "/tasks", Summary: "Tasks tab", Page: true, h: s.tasksPage},
		{Method: "GET", Path: "/widget/my-tasks", Summary: "My tasks widget", Page: true, h: s.widgetPage},
		{Method: "GET", Path: "/matter", Summary: "Matter workflow tab", Page: true, h: s.matterPage},
		{Method: "GET", Path: "/matter/add-task", Summary: "Add task on a matter", Page: true, h: s.addTaskPage},
		{Method: "GET", Path: "/templates", Summary: "Workflow templates", Admin: true, Page: true, h: s.templatesPage},
		{Method: "GET", Path: "/templates/new", Summary: "New workflow template", Admin: true, Page: true, h: s.newTemplatePage},
		{Method: "GET", Path: "/templates/{id}", Summary: "Workflow template detail", Admin: true, Page: true, h: s.templatePage},
		{Method: "GET", Path: "/quick/task", Summary: "Quick-create task", Page: true, h: s.quickTaskPage},
		{Method: "GET", Path: "/search", Summary: "Search tasks", Page: true, h: s.searchPage},

		// Templates.
		{Method: "GET", Path: "/api/templates", Summary: "List workflow templates (status)", Admin: true, h: s.listTemplatesAPI},
		{Method: "POST", Path: "/api/templates", Summary: "Create a workflow template", Admin: true, h: s.createTemplateAPI},
		{Method: "GET", Path: "/api/templates/{id}", Summary: "Get a workflow template with versions, milestones, steps and triggers", Admin: true, h: s.getTemplateAPI},
		{Method: "PATCH", Path: "/api/templates/{id}", Summary: "Edit workflow template metadata", Admin: true, h: s.updateTemplateAPI},
		{Method: "POST", Path: "/api/templates/{id}", Summary: "Edit workflow template metadata (form post)", Admin: true, h: s.updateTemplateAPI},
		{Method: "POST", Path: "/api/templates/{id}/versions", Summary: "Add a new template version; applied matters stay on their snapshot", Admin: true, h: s.createVersionAPI},
		{Method: "POST", Path: "/api/templates/{id}/steps", Summary: "Add a step to the current template version", Admin: true, h: s.createStepAPI},
		{Method: "PATCH", Path: "/api/templates/{id}/steps/{step_id}", Summary: "Edit a step on the current template version", Admin: true, h: s.updateStepAPI},
		{Method: "POST", Path: "/api/templates/{id}/milestones", Summary: "Add a milestone to the current template version", Admin: true, h: s.createMilestoneAPI},
		{Method: "POST", Path: "/api/templates/{id}/triggers", Summary: "Add a trigger on the template", Admin: true, h: s.createTriggerAPI},

		// Apply and matter workflow.
		{Method: "POST", Path: "/api/matters/{matter_id}/apply", Summary: "Apply a workflow template to a matter (template_id)", h: s.applyWorkflowAPI},
		{Method: "GET", Path: "/api/matters/{matter_id}/applications", Summary: "List workflows applied to a matter", h: s.listApplicationsAPI},
		{Method: "GET", Path: "/api/applications/{id}/steps", Summary: "List applied steps for an application", h: s.listStepsAPI},
		{Method: "GET", Path: "/api/applications/{id}/milestones", Summary: "List matter milestones for an application", h: s.listMilestonesAPI},
		{Method: "POST", Path: "/api/applications/{id}/milestones/{key}", Summary: "Move a matter milestone (occurs_on); open steps follow", h: s.moveMilestoneAPI},
		{Method: "POST", Path: "/api/applications/{id}/milestones/{key}/move", Summary: "Move a matter milestone date (occurs_on); open steps follow", h: s.moveMilestoneAPI},
		{Method: "POST", Path: "/api/steps/{id}/retry", Summary: "Retry a failed applied step", h: s.retryStepAPI},

		// Tasks.
		{Method: "GET", Path: "/api/tasks", Summary: "List tasks (scope mine|team, status, matter_id, assignee_user_id, q); omits walled matters", h: s.listTasksAPI},
		{Method: "GET", Path: "/api/widget/my-tasks", Summary: "My open tasks for the widget", h: s.widgetTasksAPI},
		{Method: "POST", Path: "/api/tasks", Summary: "Create a firm task (title, matter_id, assignee_user_id, due_on)", h: s.createTaskAPI},
		{Method: "GET", Path: "/api/tasks/{id}", Summary: "Get a task", h: s.getTaskAPI},
		{Method: "PATCH", Path: "/api/tasks/{id}", Summary: "Update a task status (open, done, waived)", h: s.patchTaskAPI},
		{Method: "POST", Path: "/api/tasks/{id}", Summary: "Update a task status (form post)", h: s.patchTaskAPI},
		{Method: "POST", Path: "/api/tasks/{id}/status", Summary: "Set task status", h: s.patchTaskStatusAPI},
		{Method: "POST", Path: "/api/tasks/{id}/comments", Summary: "Add a comment on a task", h: s.createTaskCommentAPI},

		// Message drafts.
		{Method: "GET", Path: "/api/message-drafts", Summary: "List message drafts (matter_id)", h: s.listMessageDraftsAPI},
		{Method: "POST", Path: "/api/message-drafts/{id}/send", Summary: "Send a message draft through core mail", h: s.sendMessageDraftAPI},

		// Runs and search.
		{Method: "GET", Path: "/api/runs", Summary: "List workflow runs (matter_id, limit, offset); runs_page_limit caps pages; walls filter before pagination", h: s.listRunsAPI},
		{Method: "GET", Path: "/api/search", Summary: "Search tasks by title (q); omits walled matters", h: s.searchTasksAPI},
		{Method: "GET", Path: "/api/search/tasks", Summary: "Search tasks by title (q); omits walled matters", h: s.searchTasksAPI},
	}
	for i := range rs {
		rs[i].handler = s.guard(rs[i].Admin, rs[i].h)
	}
	rs = append(rs, route{Method: "GET", Path: "/api/openapi.json", Summary: "This document", handler: s.openapi},
		route{Method: "GET", Path: "/api/{$}", Summary: "API index", handler: s.openapi})
	return rs
}

var pathParam = regexp.MustCompile(`\{([a-z_]+)\}`)

func (s *Server) openapi(w http.ResponseWriter, r *http.Request) {
	paths := map[string]map[string]any{}
	for _, rt := range s.routes() {
		if rt.Page || !strings.HasPrefix(rt.Path, "/api/") || rt.Path == "/api/{$}" || rt.Path == "/api/openapi.json" {
			continue
		}
		p := Prefix + rt.Path
		if paths[p] == nil {
			paths[p] = map[string]any{}
		}
		var params []map[string]any
		for _, m := range pathParam.FindAllStringSubmatch(rt.Path, -1) {
			params = append(params, map[string]any{"name": m[firstGroup], "in": "path", "required": true, "schema": map[string]string{"type": "string"}})
		}
		op := map[string]any{"summary": rt.Summary, "responses": map[string]any{"200": map[string]string{"description": "JSON"}}}
		if params != nil {
			op["parameters"] = params
		}
		if rt.Admin {
			op["x-roles"] = []string{"admin"}
		} else {
			op["x-roles"] = []string{"admin", "attorney", "staff"}
		}
		paths[p][strings.ToLower(rt.Method)] = op
	}
	keys := make([]string, 0, len(paths))
	for k := range paths {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	ordered := map[string]map[string]any{}
	for _, k := range keys {
		ordered[k] = paths[k]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"openapi": "3.1.0",
		"info":    map[string]string{"title": "Togavsu Workflows", "version": Version},
		"components": map[string]any{"securitySchemes": map[string]any{"context": map[string]string{
			"type": "apiKey", "in": "header", "name": ContextHeader}}},
		"security": []map[string][]string{{"context": {}}},
		"paths":    ordered,
	})
}
