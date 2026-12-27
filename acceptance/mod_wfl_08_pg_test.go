package acceptance

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	workflows "github.com/CharitonMedia/togavsu-workflows"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

var (
	pathParam  = regexp.MustCompile(`\{[a-z_]+\}`)
	formAction = regexp.MustCompile(`(?i)<form[^>]*\saction="\{\{prefix\}\}(/api/[^"]+)"`)
	formMethod = regexp.MustCompile(`(?i)method="(get|post)"`)
)

// MOD-WFL-08 Every screen action has an agent endpoint. Form actions are derived from
// the page templates so a new form without a registered route fails this test.
func TestMODWFL08ScreenActionsHaveAPI(t *testing.T) {
	k := installed(t)
	w := k.world()

	var doc struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	k.decode(k.want(k.doTok(k.Admin, "", "GET", "/api/openapi.json", nil), http.StatusOK), &doc)
	if len(doc.Paths) == 0 {
		t.Fatal("openapi.json has no paths")
	}

	// Registered routes (from openapi, which is built from Server.routes).
	registered := map[string]map[string]bool{}
	for path, ops := range doc.Paths {
		p := strings.TrimPrefix(path, workflows.Prefix)
		registered[p] = map[string]bool{}
		for method := range ops {
			registered[p][strings.ToUpper(method)] = true
		}
	}

	forms := pageAPIForms(t)
	if len(forms) == 0 {
		t.Fatal("no api forms found in pages/")
	}
	missing := []string{}
	for _, f := range forms {
		matched := false
		for path, ops := range registered {
			if !ops[f.method] {
				continue
			}
			if pathMatchesForm(path, f.path) {
				matched = true
				break
			}
		}
		if !matched {
			missing = append(missing, f.method+" "+f.path+" (form in "+f.file+")")
		}
	}
	if len(missing) > 0 {
		t.Fatalf("registered routes missing form endpoints:\n%s", strings.Join(missing, "\n"))
	}

	tm := k.createTemplate(coretest.Admin, "OpenAPI smoke")
	k.addMilestone(coretest.Admin, tm.ID, "matter_opened", "Matter opened", 0)
	k.addStep(coretest.Admin, tm.ID, map[string]any{
		"kind": "task", "title": "Smoke task", "milestone_key": "matter_opened",
		"offset_days": 0, "offset_unit": "calendar", "assignee_rule": "responsible_attorney",
		"position": 0,
	})
	app := k.applyWorkflow(coretest.Attorney, w.Matter, tm.ID)
	_ = k.applicationSteps(coretest.Attorney, w.Matter, app.ID)
	_ = k.listTasks(coretest.Attorney, "")
	_ = k.widgetTasks(coretest.Attorney)
	_ = k.searchTasks(coretest.Attorney, "Smoke")
	opened := time.Now().UTC().Format(time.DateOnly)
	task := k.createTask(coretest.Attorney, w.Matter, "Agent add task", k.Attorney.ID, opened)
	posted := k.want(k.do(coretest.Attorney, "POST", "/api/tasks/"+task.ID+"/comments", w.Matter, map[string]any{
		"body": "agent comment",
	}), http.StatusCreated)
	var comment workflows.TaskComment
	k.decode(posted, &comment)
	var detail struct{ Comments []workflows.TaskComment }
	k.decode(k.want(k.do(coretest.Attorney, "GET", "/api/tasks/"+task.ID, w.Matter, nil), http.StatusOK), &detail)
	if len(detail.Comments) != 1 || detail.Comments[0] != comment || comment.AuthorUserID != k.Attorney.ID || comment.CreatedAt == "" || comment.Body != "agent comment" {
		t.Fatalf("comment readback: %+v", detail)
	}
	page := k.want(k.do(coretest.Attorney, "GET", "/tasks?task_id="+task.ID, w.Matter, nil), http.StatusOK)
	if !strings.Contains(string(page.Body), "agent comment") {
		t.Fatal("missing comment on task page")
	}
	k.want(k.do(coretest.Attorney, "GET", "/api/matters/"+w.Matter+"/applications", w.Matter, nil), http.StatusOK)
	k.want(k.do(coretest.Attorney, "GET", "/api/runs?matter_id="+w.Matter, w.Matter, nil), http.StatusOK)
}

type formRef struct {
	method, path, file string
}

func pageAPIForms(t *testing.T) []formRef {
	t.Helper()
	dir := filepath.Join("..", "pages")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	tplExpr := regexp.MustCompile(`\{\{[^}]+\}\}`)
	var out []formRef
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".html") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		body := string(raw)
		for _, m := range formAction.FindAllStringSubmatchIndex(body, -1) {
			action := tplExpr.ReplaceAllString(body[m[2]:m[3]], "{param}")
			chunkStart := m[0] - 80
			if chunkStart < 0 {
				chunkStart = 0
			}
			chunk := body[chunkStart:m[1]]
			method := "POST"
			if mm := formMethod.FindStringSubmatch(chunk); len(mm) > 1 {
				method = strings.ToUpper(mm[1])
			}
			out = append(out, formRef{method: method, path: action, file: e.Name()})
		}
	}
	return out
}

// pathMatchesForm compares an openapi path (/api/.../{id}) to a form path with {param}.
func pathMatchesForm(openapiPath, formPath string) bool {
	a := strings.Split(strings.Trim(openapiPath, "/"), "/")
	b := strings.Split(strings.Trim(formPath, "/"), "/")
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if strings.HasPrefix(a[i], "{") && strings.HasSuffix(a[i], "}") {
			continue
		}
		if strings.HasPrefix(b[i], "{") && strings.HasSuffix(b[i], "}") {
			continue
		}
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Failure: accountant and client get 404 on module API paths.
func TestMODWFL08NoAccessRoles(t *testing.T) {
	k := installed(t)
	var doc struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	k.decode(k.want(k.doTok(k.Admin, "", "GET", "/api/openapi.json", nil), http.StatusOK), &doc)
	const zero = "00000000-0000-7000-8000-000000000000"
	for _, who := range []string{coretest.Accountant, coretest.ClientRole} {
		u := k.As(who)
		tok := k.ctx(who, "")
		if tok == "" {
			t.Fatalf("core issues %s no context token", who)
		}
		checked := 0
		for path, ops := range doc.Paths {
			p := pathParam.ReplaceAllString(strings.TrimPrefix(path, "/m/"+workflows.ID), zero)
			if p == "/api/openapi.json" || p == "/api/" || p == "/api/{$}" {
				continue
			}
			if !strings.HasPrefix(p, "/api/") {
				continue
			}
			for method := range ops {
				var body any
				if method != "get" {
					body = map[string]any{}
				}
				if r := k.doTok(u, tok, strings.ToUpper(method), p, body); r.Code != http.StatusNotFound {
					t.Errorf("%s: %s %s %d", who, strings.ToUpper(method), p, r.Code)
				}
				checked++
			}
		}
		t.Logf("%s: checked %d endpoints for 404", who, checked)
	}
}
