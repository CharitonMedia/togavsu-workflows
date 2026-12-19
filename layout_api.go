package workflows

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// Agent endpoints for screen layouts. Each one does what a setup bar or Customize
// button does, as JSON under /m/workflows/api/layouts/, and answers the core's JSON as
// it comes back. The core keeps the arrangement and decides who may do what; the module
// only checks that the page is one it declares and that the viewer can open that screen.

// layoutScreenAdmin marks the declared pages whose screen only admins can open, the
// same as their page routes.
var layoutScreenAdmin = map[string]bool{layoutTemplates: true, layoutTemplate: true}

var layoutOps = map[string]bool{modulekit.PanelHide: true, modulekit.PanelShow: true, modulekit.PanelUp: true,
	modulekit.PanelDown: true, modulekit.PanelSide: true, modulekit.PanelMain: true}

// Request bodies of the layout endpoints; their json and doc tags feed openapi.json.
type layoutPanelInput struct {
	Past string `json:"past" doc:"The shown panel to move past. Leave it out to move past the next shown panel."`
}

type layoutSaveInput struct {
	Name    string `json:"name" doc:"Setup name"`
	Default bool   `json:"default" doc:"Make it your default for this screen"`
}

type layoutRenameInput struct {
	Name string `json:"name" doc:"New setup name"`
}

type layoutResetInput struct {
	SetupID string `json:"setup_id" doc:"The setup to open. Leave it out for your default, else the standard layout."`
}

type layoutRoleInput struct {
	Role string `json:"role" doc:"The role, such as staff or attorney"`
}

// layoutError is a refused layout call, as the core answered it.
type layoutError struct {
	Code, Message string
}

func (e *layoutError) Error() string { return "layout: " + e.Code + " " + e.Message }

// layoutStatus maps the core's layout error code to this module's status and body.
func layoutStatus(e *layoutError) (int, map[string]any) {
	msg := e.Message
	if strings.TrimSpace(msg) == "" {
		msg = "the layout could not be changed"
	}
	switch e.Code {
	case "validation", "validation_failed":
		return http.StatusUnprocessableEntity, map[string]any{"code": "validation_failed", "message": msg}
	case "forbidden":
		return http.StatusForbidden, map[string]any{"code": "forbidden", "message": msg}
	case "not_found":
		return http.StatusNotFound, map[string]any{"code": "not_found", "message": "not found"}
	case "layout_limit":
		return http.StatusConflict, map[string]any{"code": "layout_limit", "message": msg}
	case "conflict":
		// A setup of that name already exists (save or rename).
		return http.StatusConflict, map[string]any{"code": "conflict", "message": msg}
	case "idempotency_conflict":
		// The Idempotency-Key was used before with a different call.
		return http.StatusConflict, map[string]any{"code": "idempotency_conflict", "message": msg}
	case "scope_denied":
		return http.StatusForbidden, map[string]any{"code": "scope_denied", "message": msg}
	case "unauthenticated":
		return http.StatusUnauthorized, map[string]any{"code": "unauthenticated", "message": errNoViewer.Error()}
	}
	return http.StatusBadGateway, map[string]any{"code": "core_unavailable", "message": "Workflows can't reach the core right now"}
}

// layoutRoutes are the layout agent endpoints, for routes().
func (s *Server) layoutRoutes() []route {
	const base = "/api/layouts/{page}"
	rs := []route{
		{Method: "GET", Path: base, Op: "getLayout", Summary: "Your arrangement of a screen: panels in order, saved setups, and Reset choices", h: s.layoutGet},
		{Method: "POST", Path: base + "/panels/{panel}/{op}", Op: "changeLayoutPanel", Summary: "Hide, show, or move one panel (op is hide, show, up, down, side, or main)",
			Body: layoutPanelInput{}, h: s.layoutPanelOp},
		{Method: "POST", Path: base + "/setups", Op: "saveLayoutSetup", Summary: "Save your current arrangement as a named setup",
			Body: layoutSaveInput{}, Required: []string{"name"}, h: s.layoutSave},
		{Method: "POST", Path: base + "/setups/{setup_id}/apply", Op: "openLayoutSetup", Summary: "Open one of your saved setups", h: s.layoutSetupCall("/apply")},
		{Method: "POST", Path: base + "/setups/{setup_id}/default", Op: "defaultLayoutSetup", Summary: "Make a saved setup your default and open it", h: s.layoutSetupCall("/default")},
		{Method: "POST", Path: base + "/setups/{setup_id}/rename", Op: "renameLayoutSetup", Summary: "Rename one of your saved setups",
			Body: layoutRenameInput{}, Required: []string{"name"}, h: s.layoutRename},
		{Method: "POST", Path: base + "/setups/{setup_id}/overwrite", Op: "overwriteLayoutSetup", Summary: "Replace a saved setup with your current arrangement", h: s.layoutSetupCall("/overwrite")},
		{Method: "DELETE", Path: base + "/setups/{setup_id}", Op: "deleteLayoutSetup", Summary: "Delete one of your saved setups", h: s.layoutSetupCall("")},
		{Method: "POST", Path: base + "/reset", Op: "resetLayout", Summary: "Reset the screen to a saved setup, or with no setup_id to your default, else the standard layout",
			Body: layoutResetInput{}, h: s.layoutReset},
		{Method: "POST", Path: base + "/role-layout", Op: "setRoleLayout", Summary: "Save your current arrangement as the starting layout for a role (admins only; the core decides)",
			Body: layoutRoleInput{}, Required: []string{"role"}, Roles: []string{"admin"}, h: s.layoutRole},
	}
	for i := range rs {
		rs[i].handler = s.layoutGuard(rs[i].h)
		rs[i].Idempotent = rs[i].Method != http.MethodGet
	}
	return rs
}

// layoutGuard answers "not available" when the module has no core to call, accepts
// only declared pages, and lets the viewer through when they can open that screen.
func (s *Server) layoutGuard(h func(http.ResponseWriter, *http.Request, viewer)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSpace(s.c.Core) == "" || strings.TrimSpace(s.c.Token) == "" {
			s.fail(w, r, errors.New("workflows: layout: no core address or token"))
			return
		}
		declared, err := declaredLayouts()
		page := r.PathValue("page")
		if _, ok := declared[page]; err != nil || !ok {
			s.fail(w, r, notFound())
			return
		}
		s.guard(layoutScreenAdmin[page], h)(w, r)
	}
}

// idempotencyHeader is the caller's retry key, passed to the core on layout writes.
const idempotencyHeader = "Idempotency-Key"

// layoutForms is the kit's handler for the setup bar and Customize forms, behind the
// same checks as the screens and the layout agent endpoints: the form's page must be
// one this module declares, the form's context token must name someone who can open
// that screen (an admin for the template screens), and a context token sent beside the
// form, in the address or the header, must be that same token.
func (s *Server) layoutForms() http.Handler {
	forms := modulekit.LayoutFormHandler(s.layoutClient())
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			forms.ServeHTTP(w, r)
			return
		}
		if err := r.ParseForm(); err != nil {
			s.fail(w, r, unprocessable("the form could not be read", nil))
			return
		}
		tok := r.PostFormValue(modulekit.ContextParam)
		for _, other := range []string{r.URL.Query().Get(modulekit.ContextParam), r.Header.Get(ContextHeader)} {
			if other != "" && other != tok {
				s.fail(w, r, &inputError{Status: http.StatusForbidden, Code: "forbidden", Msg: "This form belongs to another sign-in. Reload the page and try again."})
				return
			}
		}
		declared, err := declaredLayouts()
		page := r.PostFormValue("page")
		if _, ok := declared[page]; err != nil || !ok {
			s.fail(w, r, notFound())
			return
		}
		s.guard(layoutScreenAdmin[page], func(w http.ResponseWriter, r *http.Request, _ viewer) {
			forms.ServeHTTP(w, r)
		})(w, r)
	})
}

// layoutCall sends one layout call to the core as the viewer and answers the core's
// JSON as is.
func (s *Server) layoutCall(w http.ResponseWriter, r *http.Request, v viewer, method, sub string, body any) {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		rd = bytes.NewReader(raw)
	}
	p := "/api/v1/modules/" + url.PathEscape(ID) + "/layout-pages/" + url.PathEscape(r.PathValue("page")) + sub
	req, err := http.NewRequestWithContext(r.Context(), method, strings.TrimRight(s.c.Core, "/")+p, rd)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	req.Header.Set("Authorization", "Bearer "+s.c.Token)
	req.Header.Set(ContextHeader, v.Token)
	// A retried write with the same key is answered once by the core, so a repeated
	// relative move never applies twice.
	if key := r.Header.Get(idempotencyHeader); key != "" && method != http.MethodGet {
		req.Header.Set(idempotencyHeader, key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.c.HTTP.Do(req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxJSONBody)))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !success(resp.StatusCode) {
		var pr struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &pr)
		s.fail(w, r, &layoutError{Code: pr.Code, Message: pr.Message})
		return
	}
	if !json.Valid(raw) {
		s.fail(w, r, errors.New("workflows: layout: the core's answer is not JSON"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (s *Server) layoutGet(w http.ResponseWriter, r *http.Request, v viewer) {
	s.layoutCall(w, r, v, http.MethodGet, "", nil)
}

func (s *Server) layoutPanelOp(w http.ResponseWriter, r *http.Request, v viewer) {
	op := r.PathValue("op")
	if !layoutOps[op] {
		s.fail(w, r, notFound())
		return
	}
	var in layoutPanelInput
	if err := bind(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	s.layoutCall(w, r, v, http.MethodPost, "/panels/"+url.PathEscape(r.PathValue("panel"))+"/"+url.PathEscape(op), map[string]any{"past": in.Past})
}

func (s *Server) layoutSave(w http.ResponseWriter, r *http.Request, v viewer) {
	var in layoutSaveInput
	if err := bind(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	s.layoutCall(w, r, v, http.MethodPost, "/setups", map[string]any{"name": strings.TrimSpace(in.Name), "default": in.Default})
}

// layoutSetupCall handles the setup calls that take no body: apply, default,
// overwrite, and (with "" and DELETE) delete.
func (s *Server) layoutSetupCall(sub string) func(http.ResponseWriter, *http.Request, viewer) {
	return func(w http.ResponseWriter, r *http.Request, v viewer) {
		p := "/setups/" + url.PathEscape(r.PathValue("setup_id")) + sub
		switch sub {
		case "":
			s.layoutCall(w, r, v, http.MethodDelete, p, nil)
		case "/overwrite":
			s.layoutCall(w, r, v, http.MethodPost, p, map[string]any{})
		default:
			s.layoutCall(w, r, v, http.MethodPost, p, nil)
		}
	}
}

func (s *Server) layoutRename(w http.ResponseWriter, r *http.Request, v viewer) {
	var in layoutRenameInput
	if err := bind(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	s.layoutCall(w, r, v, http.MethodPost, "/setups/"+url.PathEscape(r.PathValue("setup_id"))+"/rename", map[string]any{"name": strings.TrimSpace(in.Name)})
}

func (s *Server) layoutReset(w http.ResponseWriter, r *http.Request, v viewer) {
	var in layoutResetInput
	if err := bind(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	s.layoutCall(w, r, v, http.MethodPost, "/reset", map[string]any{"setup_id": in.SetupID})
}

func (s *Server) layoutRole(w http.ResponseWriter, r *http.Request, v viewer) {
	var in layoutRoleInput
	if err := bind(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	s.layoutCall(w, r, v, http.MethodPost, "/role-layout", map[string]any{"role": in.Role})
}
