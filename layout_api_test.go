package workflows

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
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

	mu    sync.Mutex
	calls []apiLayoutCall
}

type apiLayoutCall struct {
	Method, Path, Body, Context, Auth string
}

func newAPILayoutCore(t *testing.T, roles ...string) *apiLayoutCore {
	c := &apiLayoutCore{roles: roles, status: http.StatusOK, answer: `{"page":"m.workflows.tasks","panels":[]}`}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/api/v1/modules/"+ID+"/context-tokens/verify" {
			_ = json.NewEncoder(w).Encode(map[string]any{"viewer_user_id": "u-1", "roles": c.roles})
			return
		}
		c.mu.Lock()
		c.calls = append(c.calls, apiLayoutCall{r.Method, r.URL.Path, string(raw), r.Header.Get(ContextHeader), r.Header.Get("Authorization")})
		c.mu.Unlock()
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
				t.Errorf("%s %s: core got context %q auth %q", tc.method, tc.path, got.Context, got.Auth)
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
		"not_found": http.StatusNotFound, "layout_limit": http.StatusConflict, "unauthenticated": http.StatusUnauthorized, "": http.StatusBadGateway} {
		core.status = map[string]int{"validation": http.StatusBadRequest, "forbidden": http.StatusForbidden, "not_found": http.StatusNotFound,
			"layout_limit": http.StatusConflict, "unauthenticated": http.StatusUnauthorized, "": http.StatusInternalServerError}[code]
		core.answer = `{"code":"` + code + `","message":"That name is taken."}`
		w := apiLayoutReq(h, "POST", "/api/layouts/tasks/setups", ctx, `{"name":"Mine"}`)
		var body struct{ Code, Message string }
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if w.Code != want || body.Code == "" || body.Message == "" {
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
			t.Errorf("no core %+v: %d %s", c, w.Code, w.Body)
		}
	}
}
