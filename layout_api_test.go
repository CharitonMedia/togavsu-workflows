package workflows

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// runtimeToken builds a throwaway token when the tests start; tests never hold a
// literal one.
func runtimeToken() string {
	b := make([]byte, sixteenBits)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// The module token and frame context token the layout tests use.
var testModuleToken, testContextToken = runtimeToken(), runtimeToken()

// apiLayoutCore is a fake core: it verifies context tokens with the roles given and
// answers layout calls with status and body, recording each one.
type apiLayoutCore struct {
	srv    *httptest.Server
	roles  []string
	status int
	answer string

	// verifyStatus, when set, is the core's answer to a context check.
	verifyStatus int
	// stall makes the core take layout reads and never answer them.
	stall bool

	mu    sync.Mutex
	calls []apiLayoutCall
}

type apiLayoutCall struct {
	Method, Path, Body, Context, Auth, Idem string
}

func newAPILayoutCore(t *testing.T, roles ...string) *apiLayoutCore {
	c := &apiLayoutCore{roles: roles, status: http.StatusOK, answer: `{"page":"m.workflows.tasks","panels":[]}`}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/api/v1/modules/"+ID+"/context-tokens/verify" {
			if c.verifyStatus != zero {
				w.WriteHeader(c.verifyStatus)
				_, _ = io.WriteString(w, `{"code":"unauthenticated"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"viewer_user_id": "u-1", "roles": c.roles})
			return
		}
		c.mu.Lock()
		c.calls = append(c.calls, apiLayoutCall{r.Method, r.URL.Path, string(raw), r.Header.Get(ContextHeader), r.Header.Get("Authorization"), r.Header.Get(idempotencyHeader)})
		c.mu.Unlock()
		if c.stall {
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(c.status)
		_, _ = io.WriteString(w, c.answer)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *apiLayoutCore) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

func (c *apiLayoutCore) last(t *testing.T) apiLayoutCall {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.calls) == zero {
		t.Fatal("the core got no layout call")
	}
	return c.calls[len(c.calls)-one]
}

func apiLayoutReq(h http.Handler, method, path, ctx, body string) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	r := httptest.NewRequest(method, path, rd)
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if ctx != "" {
		r.Header.Set(ContextHeader, ctx)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// Each layout agent endpoint calls the matching core layout call as the viewer, sends
// the body on, and answers the core's JSON as is, on every declared page.
func TestLayoutAgentEndpoints(t *testing.T) {
	core := newAPILayoutCore(t, "admin")
	tok, ctx := runtimeToken(), runtimeToken()
	h := New(Config{Core: core.srv.URL, Token: tok}).Handler()
	for _, page := range []string{layoutTasks, layoutMatter, layoutTemplates, layoutTemplate, layoutQuick, layoutSearch} {
		base := "/api/v1/modules/workflows/layout-pages/" + page
		api := "/api/layouts/" + page
		cases := []struct {
			method, path, body     string
			coreMethod, core, sent string
		}{
			{"GET", api, "", "GET", base, ""},
			{"POST", api + "/panels/list/up", `{"past":"filters"}`, "POST", base + "/panels/list/up", `{"past":"filters"}`},
			{"POST", api + "/panels/list/side", "", "POST", base + "/panels/list/side", `{"past":""}`},
			{"POST", api + "/setups", `{"name":" Mine ","default":true}`, "POST", base + "/setups", `{"default":true,"name":"Mine"}`},
			{"POST", api + "/setups/s1/apply", "", "POST", base + "/setups/s1/apply", ""},
			{"POST", api + "/setups/s1/default", "", "POST", base + "/setups/s1/default", ""},
			{"POST", api + "/setups/s1/rename", `{"name":"Short"}`, "POST", base + "/setups/s1/rename", `{"name":"Short"}`},
			{"POST", api + "/setups/s1/overwrite", "", "POST", base + "/setups/s1/overwrite", `{}`},
			{"DELETE", api + "/setups/s1", "", "DELETE", base + "/setups/s1", ""},
			{"POST", api + "/reset", `{"setup_id":"s2"}`, "POST", base + "/reset", `{"setup_id":"s2"}`},
			{"POST", api + "/reset", "", "POST", base + "/reset", `{"setup_id":""}`},
			{"POST", api + "/role-layout", `{"role":"staff"}`, "POST", base + "/role-layout", `{"role":"staff"}`},
		}
		for _, tc := range cases {
			core.answer = `{"acknowledged":true}`
			w := apiLayoutReq(h, tc.method, tc.path, ctx, tc.body)
			if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"acknowledged":true}` {
				t.Errorf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body)
				continue
			}
			got := core.last(t)
			if got.Method != tc.coreMethod || got.Path != tc.core || got.Body != tc.sent {
				t.Errorf("%s %s: core got %s %s %s, want %s %s %s", tc.method, tc.path, got.Method, got.Path, got.Body, tc.coreMethod, tc.core, tc.sent)
			}
			if got.Context != ctx || got.Auth != "Bearer "+tok {
				t.Errorf("%s %s: core got the wrong context token (%v) or module token (%v)", tc.method, tc.path, got.Context == ctx, got.Auth == "Bearer "+tok)
			}
		}
	}
	core.answer = `{"page":"m.workflows.tasks","panels":[{"id":"list","title":"Task list","column":"main"}]}`
	if w := apiLayoutReq(h, "GET", "/api/layouts/tasks", ctx, ""); !strings.Contains(w.Body.String(), `"Task list"`) {
		t.Errorf("arrangement not answered as is: %s", w.Body)
	}
}

// The core's refusals keep their meaning, an unknown page or op is not_found without a
// core call, staff can't reach the admin-only template screens' layouts, and no core
// answers not available.
func TestLayoutAgentEndpointErrors(t *testing.T) {
	core := newAPILayoutCore(t, "staff")
	ctx := runtimeToken()
	h := New(Config{Core: core.srv.URL, Token: runtimeToken()}).Handler()
	for code, want := range map[string]int{"validation": http.StatusUnprocessableEntity, "forbidden": http.StatusForbidden,
		"not_found": http.StatusNotFound, "layout_limit": http.StatusConflict, "unauthenticated": http.StatusUnauthorized, "": http.StatusBadGateway,
		"conflict": http.StatusConflict, "idempotency_conflict": http.StatusConflict, "scope_denied": http.StatusForbidden} {
		core.status = map[string]int{"validation": http.StatusBadRequest, "forbidden": http.StatusForbidden, "not_found": http.StatusNotFound,
			"layout_limit": http.StatusConflict, "unauthenticated": http.StatusUnauthorized, "": http.StatusInternalServerError,
			"conflict": http.StatusConflict, "idempotency_conflict": http.StatusConflict, "scope_denied": http.StatusForbidden}[code]
		core.answer = `{"code":"` + code + `","message":"That name is taken."}`
		w := apiLayoutReq(h, "POST", "/api/layouts/tasks/setups", ctx, `{"name":"Mine"}`)
		var body struct{ Code, Message string }
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if w.Code != want || body.Code == "" || body.Message == "" || (want == http.StatusConflict && body.Code != code) {
			t.Errorf("core %q: %d %s, want %d", code, w.Code, w.Body, want)
		}
	}
	core.status, core.answer = http.StatusOK, `{"page":"m.workflows.quick","panels":[]}`
	before := core.count()
	for _, c := range []struct{ method, path string }{{"GET", "/api/layouts/nope"}, {"POST", "/api/layouts/tasks/panels/list/sideways"},
		{"GET", "/api/layouts/templates"}, {"POST", "/api/layouts/template/reset"}} {
		if w := apiLayoutReq(h, c.method, c.path, ctx, ""); w.Code != http.StatusNotFound {
			t.Errorf("%s %s: %d %s", c.method, c.path, w.Code, w.Body)
		}
	}
	if core.count() != before {
		t.Error("an unknown page, an unknown op or a refused screen reached the core")
	}
	if w := apiLayoutReq(h, "GET", "/api/layouts/quick", ctx, ""); w.Code != http.StatusOK {
		t.Errorf("staff on their quick-create screen: %d %s", w.Code, w.Body)
	}
	for _, c := range []Config{{Token: runtimeToken()}, {Core: core.srv.URL}} {
		w := apiLayoutReq(New(c).Handler(), "GET", "/api/layouts/tasks", ctx, "")
		if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "core_unavailable") {
			t.Errorf("no core (core set %v, token set %v): %d", c.Core != "", c.Token != "", w.Code)
		}
	}
}

// A duplicate setup name on rename keeps the core's 409 conflict, and the caller's
// Idempotency-Key reaches the core on writes, never on reads.
func TestLayoutAgentConflictAndIdempotencyKey(t *testing.T) {
	core := newAPILayoutCore(t, "staff")
	h := New(Config{Core: core.srv.URL, Token: runtimeToken()}).Handler()
	ctx, key := runtimeToken(), runtimeToken()
	core.status, core.answer = http.StatusConflict, `{"code":"conflict","message":"You already have a setup with that name."}`
	if w := apiLayoutReq(h, "POST", "/api/layouts/tasks/setups/s1/rename", ctx, `{"name":"Mine"}`); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"conflict"`) {
		t.Fatalf("rename to a taken name: %d %s", w.Code, w.Body)
	}
	core.status, core.answer = http.StatusOK, `{"acknowledged":true}`
	for _, tc := range []struct{ method, path string }{{"POST", "/api/layouts/tasks/panels/list/down"}, {"GET", "/api/layouts/tasks"}} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Header.Set(ContextHeader, ctx)
		r.Header.Set(idempotencyHeader, key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s: %d", tc.method, tc.path, w.Code)
		}
		if got, want := core.last(t).Idem == key, tc.method != "GET"; got != want {
			t.Errorf("%s %s: key passed to the core %v, want %v", tc.method, tc.path, got, want)
		}
	}
	doc := New(Config{}).openapiDoc()["paths"].(map[string]map[string]any)
	role := doc["/api/layouts/{page}/role-layout"]["post"].(map[string]any)
	if roles := role["x-roles"].([]string); strings.Join(roles, ",") != "admin" {
		t.Errorf("role-layout lists roles %v", roles)
	}
	if !strings.Contains(fmtJSON(t, role["parameters"]), `"Idempotency-Key"`) || strings.Contains(fmtJSON(t, doc["/api/layouts/{page}"]["get"]), "Idempotency-Key") {
		t.Error("openapi.json lists the Idempotency-Key header on the wrong calls")
	}
}

func fmtJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A context check the core refuses is 401; a core that fails the check (5xx) or can't
// be reached is core_unavailable, not a sign-in problem.
func TestLayoutVerifyFailureIsNotSignIn(t *testing.T) {
	for status, want := range map[int]int{http.StatusUnauthorized: http.StatusUnauthorized, http.StatusInternalServerError: http.StatusBadGateway} {
		core := newAPILayoutCore(t, "staff")
		core.verifyStatus = status
		h := New(Config{Core: core.srv.URL, Token: runtimeToken()}).Handler()
		if w := apiLayoutReq(h, "GET", "/api/layouts/tasks", runtimeToken(), ""); w.Code != want {
			t.Errorf("verify %d: %d %s, want %d", status, w.Code, w.Body, want)
		}
	}
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	if w := apiLayoutReq(New(Config{Core: dead.URL, Token: runtimeToken()}).Handler(), "GET", "/api/layouts/tasks", runtimeToken(), ""); w.Code != http.StatusBadGateway {
		t.Errorf("unreachable core: %d %s", w.Code, w.Body)
	}
}

func layoutFormPost(h http.Handler, f url.Values, header string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/layout/panel", strings.NewReader(f.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if header != "" {
		r.Header.Set(ContextHeader, header)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// The setup bar and Customize forms have the screens' checks: staff can't change the
// admin-only template screens, an undeclared page is not_found, a context token beside
// the form that differs from the form's is refused, and staff change their tasks screen.
func TestLayoutFormsNeedTheScreensAccess(t *testing.T) {
	core := newAPILayoutCore(t, "staff")
	core.answer = `{"acknowledged":true}`
	h := New(Config{Core: core.srv.URL, Token: runtimeToken()}).Handler()
	ctx := runtimeToken()
	form := func(page string) url.Values {
		return url.Values{"context": {ctx}, "page": {page}, "back": {"/m/workflows/" + page}, "panel": {"list"}, "op": {"hide"}}
	}
	for _, page := range []string{layoutTemplates, layoutTemplate, "nope"} {
		if w := layoutFormPost(h, form(page), ""); w.Code != http.StatusNotFound {
			t.Errorf("staff form on %s: %d", page, w.Code)
		}
	}
	if w := layoutFormPost(h, form(layoutTasks), runtimeToken()); w.Code != http.StatusForbidden {
		t.Errorf("form with another context beside it: %d", w.Code)
	}
	if core.count() != zero {
		t.Fatalf("a refused form reached the core %d times", core.count())
	}
	w := layoutFormPost(h, form(layoutTasks), ctx)
	got := core.last(t)
	if w.Code != http.StatusSeeOther || got.Path != "/api/v1/modules/workflows/layout-pages/tasks/panels/list/hide" || got.Context != ctx {
		t.Fatalf("staff form on tasks: %d %s", w.Code, got.Path)
	}
}

// A screen reads its layout with the token the guard verified: the header's when the
// frame sends only a header, the address's when the address has one.
func TestScreenLayoutUsesTheVerifiedToken(t *testing.T) {
	core := newAPILayoutCore(t, "staff")
	core.answer = `{"page":"m.workflows.search","panels":[{"id":"search","title":"Search"},{"id":"results","title":"Results"}]}`
	h := New(Config{Core: core.srv.URL, Token: runtimeToken()}).Handler()
	header, query := runtimeToken(), runtimeToken()
	for _, tc := range []struct{ name, path, want string }{{"header only", "/search", header}, {"address and header", "/search?context=" + query, query}} {
		before := core.count()
		r := httptest.NewRequest(http.MethodGet, tc.path, nil)
		r.Header.Set(ContextHeader, header)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK || core.count() != before+one || core.last(t).Context != tc.want {
			t.Errorf("%s: %d, the layout read used the verified token: %v", tc.name, w.Code, core.count() == before+one && core.last(t).Context == tc.want)
		}
		if !strings.Contains(w.Body.String(), `name="context" value="`+tc.want+`"`) {
			t.Errorf("%s: the screen's forms carry another token", tc.name)
		}
	}
}

// A core that takes the layout read and never answers still lets the screen draw, in
// the declared order with no setup bar, once the layout wait runs out.
func TestScreenDrawsWhenTheLayoutReadStalls(t *testing.T) {
	core := newAPILayoutCore(t, "staff")
	core.stall = true
	s := New(Config{Core: core.srv.URL, Token: testModuleToken})
	start := time.Now()
	body := drawTemplates(t, s, "")
	if took := time.Since(start); took > layoutWait+time.Duration(two*billion) {
		t.Fatalf("the screen waited %s", took)
	}
	if got := panelOrder(body); got != "actions filters list" || strings.Contains(body, "page-setups") {
		t.Fatalf("stalled core drew %q, bar %v", got, strings.Contains(body, "page-setups"))
	}
}
