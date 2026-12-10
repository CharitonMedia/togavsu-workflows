package workflows

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

type apiDoc struct {
	Servers []struct {
		URL string `json:"url"`
	} `json:"servers"`
	Paths map[string]map[string]struct {
		OperationID string `json:"operationId"`
		Summary     string `json:"summary"`
		RequestBody *struct {
			Content map[string]struct {
				Schema struct {
					Required   []string       `json:"required"`
					Properties map[string]any `json:"properties"`
				} `json:"schema"`
			} `json:"content"`
		} `json:"requestBody"`
	} `json:"paths"`
}

func servedDoc(t *testing.T) apiDoc {
	t.Helper()
	rec := httptest.NewRecorder()
	New(Config{}).Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/openapi.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/openapi.json: %d", rec.Code)
	}
	var doc apiDoc
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// Every registered /api/ route is in the served openapi.json with a unique operationId
// and a summary, so the core can offer it to bots as a tool.
func TestOpenAPIListsEveryRoute(t *testing.T) {
	doc := servedDoc(t)
	if len(doc.Servers) != 1 || doc.Servers[0].URL != Prefix {
		t.Fatalf("servers: %+v, want one with url %s", doc.Servers, Prefix)
	}
	registered := 0
	for _, rt := range New(Config{}).routes() {
		if !strings.HasPrefix(rt.Path, "/api/") || rt.Path == "/api/openapi.json" || rt.Path == "/api/{$}" {
			continue
		}
		registered++
		if _, ok := doc.Paths[rt.Path][strings.ToLower(rt.Method)]; !ok {
			t.Errorf("%s %s is registered but missing from openapi.json", rt.Method, rt.Path)
		}
		if rt.Page {
			t.Errorf("%s %s is under /api/ but marked as a page", rt.Method, rt.Path)
		}
	}
	seen := map[string]string{}
	listed := 0
	for path, ops := range doc.Paths {
		for method, op := range ops {
			listed++
			where := strings.ToUpper(method) + " " + path
			if op.OperationID == "" {
				t.Errorf("%s has no operationId", where)
			}
			if strings.TrimSpace(op.Summary) == "" {
				t.Errorf("%s has no summary", where)
			}
			if prev, dup := seen[op.OperationID]; dup {
				t.Errorf("operationId %s is on both %s and %s", op.OperationID, prev, where)
			}
			seen[op.OperationID] = where
			if op.RequestBody != nil {
				if form, ok := op.RequestBody.Content["application/x-www-form-urlencoded"]; ok {
					for name, p := range form.Schema.Properties {
						if p.(map[string]any)["type"] == "object" {
							t.Errorf("%s form body lists object field %s, which a form post can't send", where, name)
						}
					}
				}
				for ct, c := range op.RequestBody.Content {
					for _, f := range c.Schema.Required {
						if _, ok := c.Schema.Properties[f]; !ok {
							t.Errorf("%s %s: required field %s has no property", where, ct, f)
						}
					}
				}
			}
		}
	}
	if listed != registered {
		t.Errorf("openapi.json lists %d operations, the routes register %d", listed, registered)
	}
}

var formAPIAction = regexp.MustCompile(`(?is)<form[^>]*method="post"[^>]*action="\{\{prefix\}\}(/api/[^"]+)"`)

// Every form a person can post from a page posts to an endpoint in openapi.json.
func TestOpenAPICoversPageForms(t *testing.T) {
	doc := servedDoc(t)
	tpl := regexp.MustCompile(`\{\{[^}]+\}\}`)
	forms := 0
	err := fs.WalkDir(pagesFS, "pages", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(name, ".html") {
			return err
		}
		raw, err := pagesFS.ReadFile(name)
		if err != nil {
			return err
		}
		for _, m := range formAPIAction.FindAllStringSubmatch(string(raw), -1) {
			forms++
			action := tpl.ReplaceAllString(m[firstGroup], "{x}")
			found := false
			for path, ops := range doc.Paths {
				if _, ok := ops["post"]; ok && samePath(path, action) {
					found = true
				}
			}
			if !found {
				t.Errorf("form in %s posts to %s, which openapi.json doesn't list", name, action)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if forms == 0 {
		t.Fatal("no forms found in pages/")
	}
}

func samePath(a, b string) bool {
	as, bs := strings.Split(a, "/"), strings.Split(b, "/")
	if len(as) != len(bs) {
		return false
	}
	for i := range as {
		if strings.HasPrefix(as[i], "{") || strings.HasPrefix(bs[i], "{") {
			continue
		}
		if as[i] != bs[i] {
			return false
		}
	}
	return true
}
