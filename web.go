package workflows

import (
	"bytes"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// HTTP boundary: viewer, guard, render, fail, done and writeJSON. Core calls live in
// core_client.go.

// viewer is the person (or agent) the core's context token names.
type viewer struct {
	UserID   string
	Roles    []string
	MatterID string
	Token    string
}

func (v viewer) has(roles ...string) bool {
	for _, have := range v.Roles {
		for _, want := range roles {
			if have == want {
				return true
			}
		}
	}
	return false
}

func (v viewer) firm() bool  { return v.has("admin", "attorney", "staff") }
func (v viewer) admin() bool { return v.has("admin") }

// IsAdmin is admin() for page templates.
func (v viewer) IsAdmin() bool { return v.admin() }

func contextToken(r *http.Request) string {
	if t := r.URL.Query().Get("context"); t != "" {
		return t
	}
	if t := r.Header.Get(ContextHeader); t != "" {
		return t
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") || strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := parseForm(r); err == nil {
			return r.FormValue("context")
		}
	}
	return ""
}

func parseForm(r *http.Request) error {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if r.MultipartForm != nil {
			return nil
		}
		return r.ParseMultipartForm(int64(maxMultipart))
	}
	return r.ParseForm()
}

var errNoViewer = errors.New("sign in through Togavsu")

func (s *Server) viewer(r *http.Request) (viewer, error) {
	tok := contextToken(r)
	if tok == "" {
		return viewer{}, errNoViewer
	}
	var out struct {
		UserID   string   `json:"viewer_user_id"`
		Roles    []string `json:"roles"`
		MatterID *string  `json:"matter_id"`
	}
	if err := s.call(r.Context(), http.MethodPost, "/api/v1/modules/"+ID+"/context-tokens/verify", tok, nil, &out); err != nil {
		return viewer{}, verifyError(err)
	}
	v := viewer{UserID: out.UserID, Roles: out.Roles, Token: tok}
	if out.MatterID != nil {
		v.MatterID = *out.MatterID
	}
	return v, nil
}

// verifyError tells a refused context token (the core answered no) from a core that
// could not be asked: only a refusal means "sign in"; a transport failure or a 5xx is
// the core being unavailable.
func verifyError(err error) error {
	var ce *coreError
	if errors.As(err, &ce) && ce.Status < http.StatusInternalServerError {
		return errNoViewer
	}
	return errors.Join(errors.New("workflows: verify context"), err)
}

type inputError struct {
	Status int
	Code   string
	Msg    string
	Extra  map[string]any
}

func (e *inputError) Error() string { return e.Msg }

func notFound() error {
	return &inputError{Status: http.StatusNotFound, Code: "not_found", Msg: "not found"}
}

func unprocessable(msg string, extra map[string]any) error {
	return &inputError{Status: http.StatusUnprocessableEntity, Code: "validation_failed", Msg: msg, Extra: extra}
}

func conflict(msg string) error {
	return &inputError{Status: http.StatusConflict, Code: "conflict", Msg: msg}
}

type coreError struct {
	Status int
	Code   string
	Detail string
	Path   string
}

func (e *coreError) Error() string {
	return "core " + e.Path + ": " + strconv.Itoa(e.Status) + " " + e.Code + " " + e.Detail
}

func isStatus(err error, status int) bool {
	var ce *coreError
	return errors.As(err, &ce) && ce.Status == status
}

func statusOf(err error) (int, map[string]any) {
	var ie *inputError
	if errors.As(err, &ie) {
		body := map[string]any{"code": ie.Code, "message": ie.Msg}
		for k, v := range ie.Extra {
			body[k] = v
		}
		return ie.Status, body
	}
	var le *layoutError
	if errors.As(err, &le) {
		return layoutStatus(le)
	}
	var ce *coreError
	if errors.As(err, &ce) {
		switch ce.Status {
		case http.StatusNotFound, http.StatusForbidden:
			return http.StatusNotFound, map[string]any{"code": "not_found", "message": "not found"}
		case http.StatusUnprocessableEntity, http.StatusConflict:
			return ce.Status, map[string]any{"code": ce.Code, "message": ce.Detail}
		}
	}
	if errors.Is(err, errNoViewer) {
		return http.StatusUnauthorized, map[string]any{"code": "unauthenticated", "message": errNoViewer.Error()}
	}
	return http.StatusBadGateway, map[string]any{"code": "core_unavailable", "message": "Workflows can't reach the core right now"}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func wantsPage(r *http.Request) string {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") && !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		return ""
	}
	if err := parseForm(r); err != nil {
		return ""
	}
	ret := r.FormValue("_return")
	if !strings.HasPrefix(ret, "/") || strings.HasPrefix(ret, "//") || strings.Contains(ret, "..") {
		return ""
	}
	return ret
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, body := statusOf(err)
	if status == http.StatusBadGateway {
		s.c.Log.Printf("workflows: %s %s: %v", r.Method, r.URL.Path, err)
	}
	// A person's form names the page to go back to. A refusal they can act on goes back
	// to that page with its message. One the page itself would also refuse (not signed
	// in, not found, the core unreachable) is drawn as a page here. Neither shows JSON.
	if ret := wantsPage(r); ret != "" {
		msg, _ := body["message"].(string)
		if (status == http.StatusUnprocessableEntity || status == http.StatusConflict) && msg != "" && s.back(w, r, ret, "error", msg) {
			return
		}
		s.render(w, status, "error", struct {
			NotFound bool
			Body     map[string]any
		}{status == http.StatusNotFound, body})
		return
	}
	writeJSON(w, status, body)
}

// back sends a form post to the page it names, with the frame's context and, when key
// is set, one more query value. It reports false when the page address can't be read.
func (s *Server) back(w http.ResponseWriter, r *http.Request, ret, key, value string) bool {
	u, err := url.Parse(ret)
	if err != nil {
		return false
	}
	q := u.Query()
	q.Del("error")
	q.Del("message")
	q.Set("context", contextToken(r))
	if key != "" {
		q.Set(key, value)
	}
	u.RawQuery = q.Encode()
	http.Redirect(w, r, Prefix+u.String(), http.StatusSeeOther)
	return true
}

func (s *Server) done(w http.ResponseWriter, r *http.Request, status int, v any) {
	if ret := wantsPage(r); ret != "" && s.back(w, r, ret, "", "") {
		return
	}
	writeJSON(w, status, v)
}

func (s *Server) guard(admin bool, h func(http.ResponseWriter, *http.Request, viewer)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := s.viewer(r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !v.firm() || (admin && !v.admin()) {
			s.fail(w, r, notFound())
			return
		}
		h(w, r, v)
	}
}

func bind(r *http.Request, out any) error {
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct == "application/json" {
		if err := json.NewDecoder(io.LimitReader(r.Body, int64(maxJSONBody))).Decode(out); err != nil && !errors.Is(err, io.EOF) {
			return unprocessable("the request body is not valid JSON", nil)
		}
		return nil
	}
	if err := parseForm(r); err != nil {
		return unprocessable("the form could not be read", nil)
	}
	rv := reflect.ValueOf(out).Elem()
	rt := rv.Type()
	for i := zero; i < rt.NumField(); i++ {
		f := rt.Field(i)
		name := strings.Split(f.Tag.Get("json"), ",")[0]
		if name == "" || name == "-" {
			continue
		}
		vals, ok := r.Form[name]
		if !ok {
			continue
		}
		fv := rv.Field(i)
		switch fv.Kind() {
		case reflect.String:
			fv.SetString(vals[0])
		case reflect.Bool:
			fv.SetBool(vals[len(vals)-1] == "true" || vals[len(vals)-1] == "on" || vals[len(vals)-1] == "1")
		case reflect.Int:
			n, err := strconv.Atoi(vals[0])
			if err != nil {
				return unprocessable(name+" must be a whole number", nil)
			}
			fv.SetInt(int64(n))
		case reflect.Pointer:
			switch fv.Type().Elem().Kind() {
			case reflect.String:
				s := vals[0]
				fv.Set(reflect.ValueOf(&s))
			case reflect.Int:
				n, err := strconv.Atoi(vals[0])
				if err != nil {
					return unprocessable(name+" must be a whole number", nil)
				}
				fv.Set(reflect.ValueOf(&n))
			case reflect.Bool:
				b := vals[len(vals)-1] == "true" || vals[len(vals)-1] == "on" || vals[len(vals)-1] == "1"
				fv.Set(reflect.ValueOf(&b))
			}
		}
	}
	return nil
}

var pages = template.Must(template.New("pages").Funcs(template.FuncMap{
	"link": func(ctx, p string, kv ...string) string {
		q := url.Values{"context": {ctx}}
		for i := zero; i+one < len(kv); i += two {
			if kv[i+one] != "" {
				q.Set(kv[i], kv[i+one])
			}
		}
		return Prefix + p + "?" + q.Encode()
	},
	"prefix":  func() string { return Prefix },
	"docHint": func() string { return documentsInstallHint },
	"coreCSS": func() string { return modulekit.CoreStylesheet },
	"list":    func(v ...string) []string { return v },
	"join":    strings.Join,
	"eq":      func(a, b string) bool { return a == b },
	"hasHint": func(steps []AppliedStep) bool {
		for _, st := range steps {
			if st.InstallHint != "" {
				return true
			}
		}
		return false
	},
	"date": func(s string) string {
		if s == "" {
			return ""
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.UTC().Format("Jan 2, 2006 15:04 UTC")
		}
		return s
	},
}).ParseFS(pagesFS, "pages/*.html"))

func (s *Server) render(w http.ResponseWriter, status int, name string, data any) {
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, name, data); err != nil {
		s.c.Log.Printf("workflows: page %s: %v", name, err)
		http.Error(w, "the page could not be drawn", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self'; form-action 'self'; base-uri 'none'")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	name := path.Base(r.PathValue("name"))
	b, err := pagesFS.ReadFile("pages/" + name)
	if err != nil || (name != "style.css" && name != "app.js") {
		http.NotFound(w, r)
		return
	}
	if strings.HasSuffix(name, ".css") {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	}
	_, _ = w.Write(b)
}

type pageData struct {
	Title   string
	Context string
	CSRF    string
	Viewer  viewer
	Matter  *coreMatter
	Data    any
	Message string
	// Error is why the form this page just posted was refused.
	Error string
	// Layout is the screen's panels in the viewer's order, on screens drawn as panels.
	Layout *screenLayout
}
