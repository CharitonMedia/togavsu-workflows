package workflows

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// Page handlers. Each page reads through the same calls as the JSON endpoints.

func (s *Server) page(w http.ResponseWriter, r *http.Request, v viewer, name, title string, m *coreMatter, data any) {
	s.render(w, http.StatusOK, name, pageData{Title: title, Context: contextToken(r), CSRF: r.Header.Get(modulekit.FrameSessionCSRFHeader), Viewer: v, Matter: m,
		Data: data, Message: r.URL.Query().Get("message"), Error: r.URL.Query().Get("error")})
}

func (s *Server) pageMatter(r *http.Request, v viewer) (coreMatter, error) {
	id := r.URL.Query().Get("matter_id")
	if id == "" {
		id = v.MatterID
	}
	if id == "" {
		return coreMatter{}, notFound()
	}
	return s.getMatter(r.Context(), v.Token, id)
}

func (s *Server) tasksPage(w http.ResponseWriter, r *http.Request, v viewer) {
	q := r.URL.Query()
	if id := q.Get("task_id"); id != "" {
		detail, err := s.taskWithComments(r.Context(), v, id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		names := map[string]string{}
		if len(detail.Comments) > 0 {
			if users, err := s.directoryUsers(r.Context(), v.Token); err == nil {
				for _, user := range users {
					names[user.ID] = user.Name
				}
			}
		}
		s.page(w, r, v, "comments", "Task comments", nil, map[string]any{"Task": detail, "Names": names})
		return
	}
	scope := q.Get("scope")
	if scope == "" {
		scope = "mine"
	}
	st := q.Get("status")
	list, err := s.listTasks(r.Context(), v, taskQuery{Scope: scope, Status: st, MatterID: q.Get("matter_id"), AssigneeID: q.Get("assignee_user_id"), Q: q.Get("q"), Limit: tasksListRows})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	runs, err := s.listRuns(r.Context(), v, q.Get("matter_id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.screen(w, r, v, "tasks", layoutTasks, "Tasks", nil, map[string]any{"Runs": runs, "Tasks": list, "Scope": scope, "Status": st, "Q": q.Get("q")})
}

func (s *Server) widgetPage(w http.ResponseWriter, r *http.Request, v viewer) {
	list, err := s.listTasks(r.Context(), v, taskQuery{Scope: "mine", Status: "open", Limit: widgetTaskRows})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.page(w, r, v, "widget", "My tasks", nil, map[string]any{"Tasks": list})
}

func (s *Server) matterPage(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	m, err := s.pageMatter(r, v)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	apps, err := s.listApplications(ctx, m.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var steps []AppliedStep
	var milestones []MatterMilestone
	selected := r.URL.Query().Get("application_id")
	if selected == "" && len(apps) > zero {
		selected = apps[zero].ID
	}
	if selected != "" {
		steps, err = s.listAppliedSteps(ctx, selected)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		milestones, err = s.listMatterMilestones(ctx, selected)
		if err != nil {
			s.fail(w, r, err)
			return
		}
	}
	templates, err := s.listTemplates(ctx, "active")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	drafts, err := s.listMessageDrafts(ctx, v, m.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.screen(w, r, v, "matter", layoutMatter, "Workflow", &m, map[string]any{
		"Drafts": drafts, "Applications": apps, "Steps": steps, "Milestones": milestones, "Selected": selected, "Templates": templates,
	})
}

func (s *Server) addTaskPage(w http.ResponseWriter, r *http.Request, v viewer) {
	m, err := s.pageMatter(r, v)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	users, err := s.directoryUsers(r.Context(), v.Token)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.page(w, r, v, "add_task", "Add task", &m, map[string]any{"Users": assignableUsers(users)})
}

func (s *Server) templatesPage(w http.ResponseWriter, r *http.Request, v viewer) {
	list, err := s.listTemplates(r.Context(), r.URL.Query().Get("status"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	areas, err := s.practiceAreas(r.Context(), v.Token)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.screen(w, r, v, "templates", layoutTemplates, "Workflow templates", nil, map[string]any{"Templates": list, "Areas": areaList(areas), "Status": r.URL.Query().Get("status")})
}

func (s *Server) newTemplatePage(w http.ResponseWriter, r *http.Request, v viewer) {
	areas, err := s.practiceAreas(r.Context(), v.Token)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.page(w, r, v, "template_new", "New workflow template", nil, map[string]any{"Areas": areaList(areas)})
}

func (s *Server) templatePage(w http.ResponseWriter, r *http.Request, v viewer) {
	view, err := s.templateView(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	areas, err := s.practiceAreas(r.Context(), v.Token)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	users, err := s.directoryUsers(r.Context(), v.Token)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The page opens whether or not Documents answers; the notice takes the select's place.
	docs, notice := s.documentTemplates(r.Context(), v.Token)
	names := map[string]string{}
	for _, d := range docs {
		names[d.TemplateID] = d.Name
	}
	docNames := map[string]string{}
	for _, st := range view.Steps {
		if st.Kind != "document" || st.DocumentTemplateID == nil || *st.DocumentTemplateID == "" {
			continue
		}
		docNames[st.ID] = *st.DocumentTemplateID
		if n := names[*st.DocumentTemplateID]; n != "" {
			docNames[st.ID] = n
		}
	}
	s.screen(w, r, v, "template", layoutTemplate, view.Template.Name, nil, map[string]any{"T": view, "Areas": areaList(areas), "Events": triggerEvents,
		"DocTemplates": docs, "DocNotice": notice, "DocNames": docNames, "Users": assignableUsers(users)})
}

func (s *Server) quickTaskPage(w http.ResponseWriter, r *http.Request, v viewer) {
	q := url.Values{"limit": {"50"}, "status": {"open"}}
	if t := strings.TrimSpace(r.URL.Query().Get("q")); t != "" {
		q.Set("q", t)
	}
	var page struct {
		Data []coreMatter `json:"data"`
	}
	if err := s.call(r.Context(), http.MethodGet, "/api/v1/matters?"+q.Encode(), v.Token, nil, &page); err != nil {
		s.fail(w, r, err)
		return
	}
	users, err := s.directoryUsers(r.Context(), v.Token)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.screen(w, r, v, "quick", layoutQuick, "New task", nil, map[string]any{"Matters": page.Data, "Users": assignableUsers(users), "Q": r.URL.Query().Get("q"), "MatterID": r.URL.Query().Get("matter_id")})
}

func (s *Server) searchPage(w http.ResponseWriter, r *http.Request, v viewer) {
	q := r.URL.Query().Get("q")
	list, err := s.searchTasks(r.Context(), v, q)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.screen(w, r, v, "search", layoutSearch, "Tasks", nil, map[string]any{"Tasks": list, "Q": q})
}
