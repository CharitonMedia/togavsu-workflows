package workflows

import (
	"net/http"
	"reflect"
	"regexp"
	"strings"
)

// route is one page or JSON endpoint. Every JSON endpoint is listed in
// /api/openapi.json so an agent reaches what a person reaches (MOD-WFL-08).
type route struct {
	Method  string
	Path    string
	Summary string
	// Op is the operationId in openapi.json; the core names the matching MCP tool after it.
	Op    string
	Admin bool
	Page  bool
	Query []queryParam
	Body  any // a zero input struct; its json fields become the request body schema
	// Required lists the body fields a call must send.
	Required []string
	// Created marks an endpoint that answers 201.
	Created bool
	// Roles, when set, are the roles openapi.json lists for the call in place of the
	// usual ones (a call the core lets only admins make).
	Roles []string
	// Idempotent lists the Idempotency-Key header, which the call passes to the core.
	Idempotent bool
	h          func(http.ResponseWriter, *http.Request, viewer)
	handler    http.HandlerFunc
}

// queryParam is one optional query string parameter of a JSON endpoint.
type queryParam struct {
	Name, Doc string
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
		{Method: "GET", Path: "/api/templates", Op: "listTemplates", Summary: "List workflow templates (status)", Admin: true, h: s.listTemplatesAPI,
			Query: []queryParam{{"status", "active or archived; empty lists both"}}},
		{Method: "POST", Path: "/api/templates", Op: "createTemplate", Summary: "Create a workflow template", Admin: true, h: s.createTemplateAPI,
			Body: templateInput{}, Required: []string{"name"}, Created: true},
		{Method: "GET", Path: "/api/templates/{id}", Op: "getTemplate", Summary: "Get a workflow template with versions, milestones, steps and triggers", Admin: true, h: s.getTemplateAPI},
		{Method: "PATCH", Path: "/api/templates/{id}", Op: "updateTemplate", Summary: "Edit workflow template metadata", Admin: true, h: s.updateTemplateAPI,
			Body: templateInput{}},
		{Method: "POST", Path: "/api/templates/{id}", Op: "updateTemplateByPost", Summary: "Edit workflow template metadata (form post)", Admin: true, h: s.updateTemplateAPI,
			Body: templateInput{}},
		{Method: "POST", Path: "/api/templates/{id}/versions", Op: "createTemplateVersion", Summary: "Add a new template version; applied matters stay on their snapshot", Admin: true, h: s.createVersionAPI,
			Created: true},
		{Method: "POST", Path: "/api/templates/{id}/steps", Op: "createTemplateStep", Summary: "Add a step to the current template version", Admin: true, h: s.createStepAPI,
			Body: stepInput{}, Required: []string{"kind", "title", "milestone_key"}, Created: true},
		{Method: "PATCH", Path: "/api/templates/{id}/steps/{step_id}", Op: "updateTemplateStep", Summary: "Edit a step on the current template version", Admin: true, h: s.updateStepAPI,
			Body: stepInput{}},
		{Method: "POST", Path: "/api/templates/{id}/milestones", Op: "createTemplateMilestone", Summary: "Add a milestone to the current template version", Admin: true, h: s.createMilestoneAPI,
			Body: milestoneInput{}, Required: []string{"key", "name"}, Created: true},
		{Method: "POST", Path: "/api/templates/{id}/triggers", Op: "createTemplateTrigger", Summary: "Add a trigger on the template", Admin: true, h: s.createTriggerAPI,
			Body: triggerInput{}, Required: []string{"event_action"}, Created: true},

		// Apply and matter workflow.
		{Method: "POST", Path: "/api/matters/{matter_id}/apply", Op: "applyWorkflow", Summary: "Apply a workflow template to a matter (template_id)", h: s.applyWorkflowAPI,
			Body: applyInput{}, Required: []string{"template_id"}, Created: true},
		{Method: "GET", Path: "/api/matters/{matter_id}/applications", Op: "listMatterApplications", Summary: "List workflows applied to a matter", h: s.listApplicationsAPI},
		{Method: "GET", Path: "/api/applications/{id}/steps", Op: "listApplicationSteps", Summary: "List applied steps for an application", h: s.listStepsAPI},
		{Method: "GET", Path: "/api/applications/{id}/milestones", Op: "listApplicationMilestones", Summary: "List matter milestones for an application", h: s.listMilestonesAPI},
		{Method: "POST", Path: "/api/applications/{id}/milestones/{key}", Op: "setMilestoneDate", Summary: "Move a matter milestone (occurs_on); open steps follow", h: s.moveMilestoneAPI,
			Body: moveMilestoneInput{}, Required: []string{"occurs_on"}},
		{Method: "POST", Path: "/api/applications/{id}/milestones/{key}/move", Op: "moveMilestone", Summary: "Move a matter milestone date (occurs_on); open steps follow", h: s.moveMilestoneAPI,
			Body: moveMilestoneInput{}, Required: []string{"occurs_on"}},
		{Method: "POST", Path: "/api/steps/{id}/retry", Op: "retryStep", Summary: "Retry a failed applied step, or generate a document step that was skipped or waits; inputs carries the values Documents asked for", h: s.retryStepAPI,
			Body: retryInput{}},

		// Tasks.
		{Method: "GET", Path: "/api/tasks", Op: "listTasks", Summary: "List tasks (scope mine|team, status, matter_id, assignee_user_id, q)", h: s.listTasksAPI,
			Query: []queryParam{{"scope", "mine or team; empty lists every task you can see"}, {"status", "open, done or waived"}, {"matter_id", "Only this matter"},
				{"assignee_user_id", "Only this assignee"}, {"q", "Words in the task title"}}},
		{Method: "GET", Path: "/api/widget/my-tasks", Op: "listMyOpenTasks", Summary: "My open tasks for the widget", h: s.widgetTasksAPI},
		{Method: "POST", Path: "/api/tasks", Op: "createTask", Summary: "Create a firm task (title, matter_id, assignee_user_id, due_on)", h: s.createTaskAPI,
			Body: taskInput{}, Required: []string{"title", "matter_id", "assignee_user_id"}, Created: true},
		{Method: "GET", Path: "/api/tasks/{id}", Op: "getTask", Summary: "Get a task with comments, author IDs and timestamps", h: s.getTaskAPI},
		{Method: "PATCH", Path: "/api/tasks/{id}", Op: "updateTaskStatus", Summary: "Update a task status (open, done, waived)", h: s.patchTaskAPI,
			Body: taskStatusInput{}, Required: []string{"status"}},
		{Method: "POST", Path: "/api/tasks/{id}", Op: "updateTaskStatusByPost", Summary: "Update a task status (form post)", h: s.patchTaskAPI,
			Body: taskStatusInput{}, Required: []string{"status"}},
		{Method: "POST", Path: "/api/tasks/{id}/status", Op: "setTaskStatus", Summary: "Set task status", h: s.patchTaskStatusAPI,
			Body: taskStatusInput{}, Required: []string{"status"}},
		{Method: "POST", Path: "/api/tasks/{id}/comments", Op: "addTaskComment", Summary: "Add a comment on a task", h: s.createTaskCommentAPI,
			Body: taskCommentInput{}, Required: []string{"body"}, Created: true},

		// Message drafts.
		{Method: "GET", Path: "/api/message-drafts", Op: "listMessageDrafts", Summary: "List message drafts (matter_id)", h: s.listMessageDraftsAPI,
			Query: []queryParam{{"matter_id", "Only this matter"}}},
		{Method: "POST", Path: "/api/message-drafts/{id}/send", Op: "sendMessageDraft", Summary: "Send a message draft through core mail", h: s.sendMessageDraftAPI},

		// Runs and search.
		{Method: "GET", Path: "/api/runs", Op: "listRuns", Summary: "List workflow runs (matter_id, limit, offset); runs_page_limit caps pages", h: s.listRunsAPI,
			Query: []queryParam{{"matter_id", "Only this matter"}, {"limit", "Rows per page, capped by runs_page_limit"}, {"offset", "Rows to skip"}}},
		{Method: "GET", Path: "/api/search", Op: "searchTasks", Summary: "Search tasks by title (q)", h: s.searchTasksAPI,
			Query: []queryParam{{"q", "Words in the task title"}}},
		{Method: "GET", Path: "/api/search/tasks", Op: "searchTasksByTitle", Summary: "Search tasks by title (q)", h: s.searchTasksAPI,
			Query: []queryParam{{"q", "Words in the task title"}}},
	}
	for i := range rs {
		rs[i].handler = s.guard(rs[i].Admin, rs[i].h)
	}
	rs = append(rs, s.layoutRoutes()...)
	rs = append(rs, route{Method: "GET", Path: "/api/openapi.json", Op: "getOpenAPI", Summary: "This document", handler: s.openapi},
		route{Method: "GET", Path: "/api/{$}", Summary: "API index", handler: s.openapi})
	return rs
}

var pathParam = regexp.MustCompile(`\{([a-z_]+)\}`)

func (s *Server) openapi(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.openapiDoc())
}

// openapiDoc lists every JSON endpoint in Server.routes, so an agent reaches what a
// person reaches (MOD-WFL-08). Paths are relative to the server url /m/workflows.
func (s *Server) openapiDoc() map[string]any {
	paths := map[string]map[string]any{}
	for _, rt := range s.routes() {
		if rt.Page || !strings.HasPrefix(rt.Path, "/api/") || rt.Path == "/api/{$}" || rt.Path == "/api/openapi.json" {
			continue
		}
		if paths[rt.Path] == nil {
			paths[rt.Path] = map[string]any{}
		}
		paths[rt.Path][strings.ToLower(rt.Method)] = rt.operation()
	}
	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]string{"title": "Togavsu Workflows", "version": Version,
			"description": "Agent API of the Workflows module, served by the core under " + Prefix + "/api/. Every call carries the viewer's " + ContextHeader + " header, and the module acts only as that viewer can. Forms on the module's pages post to these same endpoints."},
		"servers": []map[string]string{{"url": Prefix}},
		"components": map[string]any{
			"securitySchemes": map[string]any{"context": map[string]string{"type": "apiKey", "in": "header", "name": ContextHeader}},
			"responses": map[string]any{"Error": map[string]any{
				"description": "Error: 401 unauthenticated, 403 forbidden or scope_denied, 404 not found or not allowed, 409 conflict, layout_limit or idempotency_conflict, 422 validation_failed, 502 core_unavailable",
				"content": map[string]any{"application/json": map[string]any{"schema": map[string]any{
					"type": "object", "required": []string{"code", "message"},
					"properties": map[string]any{"code": map[string]string{"type": "string"}, "message": map[string]string{"type": "string"}},
				}}},
			}},
		},
		"security": []map[string][]string{{"context": {}}},
		"paths":    paths,
	}
}

func (rt route) operation() map[string]any {
	ok := "200"
	if rt.Created {
		ok = "201"
	}
	op := map[string]any{
		"operationId": rt.Op,
		"summary":     rt.Summary,
		"responses": map[string]any{
			ok:        map[string]any{"description": "JSON", "content": map[string]any{"application/json": map[string]any{"schema": map[string]string{"type": "object"}}}},
			"default": map[string]string{"$ref": "#/components/responses/Error"},
		},
	}
	var params []map[string]any
	for _, m := range pathParam.FindAllStringSubmatch(rt.Path, -1) {
		params = append(params, map[string]any{"name": m[firstGroup], "in": "path", "required": true, "schema": map[string]string{"type": "string"}})
	}
	if rt.Idempotent {
		params = append(params, map[string]any{"name": "Idempotency-Key", "in": "header", "required": false,
			"description": "A key of your choosing; a retry with the same key is applied once.", "schema": map[string]string{"type": "string"}})
	}
	for _, q := range rt.Query {
		params = append(params, map[string]any{"name": q.Name, "in": "query", "required": false, "description": q.Doc, "schema": map[string]string{"type": "string"}})
	}
	if params != nil {
		op["parameters"] = params
	}
	if rt.Body != nil {
		jsonSchema, formSchema := bodySchema(rt.Body, false), bodySchema(rt.Body, true)
		if len(rt.Required) > zero {
			jsonSchema["required"], formSchema["required"] = rt.Required, rt.Required
		}
		op["requestBody"] = map[string]any{"required": len(rt.Required) > zero, "content": map[string]any{
			"application/json":                  map[string]any{"schema": jsonSchema},
			"application/x-www-form-urlencoded": map[string]any{"schema": formSchema},
		}}
	}
	if rt.Roles != nil {
		op["x-roles"] = rt.Roles
	} else if rt.Admin {
		op["x-roles"] = []string{"admin"}
	} else {
		op["x-roles"] = []string{"admin", "attorney", "staff"}
	}
	return op
}

// bodySchema reads an input struct's json and doc tags, so the schema can't drift from
// what bind reads. A form post can't carry an object, so the form schema leaves out
// map fields; send those as JSON.
func bodySchema(in any, form bool) map[string]any {
	t := reflect.TypeOf(in)
	props := map[string]any{}
	for i := zero; i < t.NumField(); i++ {
		f := t.Field(i)
		name := strings.Split(f.Tag.Get("json"), ",")[zero]
		if name == "" || name == "-" {
			continue
		}
		p := map[string]any{}
		ft := f.Type
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		switch ft.Kind() {
		case reflect.Int:
			p["type"] = "integer"
		case reflect.Bool:
			p["type"] = "boolean"
		case reflect.Map:
			if form {
				continue
			}
			p["type"] = "object"
			p["additionalProperties"] = map[string]string{"type": "string"}
		default:
			p["type"] = "string"
		}
		if d := f.Tag.Get("doc"); d != "" {
			p["description"] = d
		}
		props[name] = p
	}
	return map[string]any{"type": "object", "properties": props}
}
