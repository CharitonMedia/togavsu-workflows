package acceptance

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	workflows "github.com/CharitonMedia/togavsu-workflows"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// Verify the browser submits the token rendered from the core's frame GET, while
// ordinary session tokens and another person's frame token cannot authorize a write.
func TestBrowserFormFrameCSRF(t *testing.T) {
	k := installed(t)

	page := k.do(coretest.Admin, http.MethodGet, "/templates/new", "", nil)
	if page.Code != http.StatusOK {
		t.Fatalf("page: %d %s", page.Code, page.Body)
	}
	forms := regexp.MustCompile(`(?s)<form\b[^>]*>.*?</form>`).FindAllString(page.Body, -1)
	var token string
	posts := 0
	for _, form := range forms {
		field := regexp.MustCompile(`<input type="hidden" name="csrf" value="([^"]*)">`).FindStringSubmatch(form)
		if !strings.Contains(form, `method="post"`) {
			if len(field) != 0 {
				t.Fatal("GET form exposes CSRF in the URL")
			}
			continue
		}
		posts++
		if len(field) != 2 || field[1] == "" {
			t.Fatalf("POST form lacks frame CSRF: %s", form)
		}
		value := html.UnescapeString(field[1])
		if token != "" && value != token {
			t.Fatal("POST forms use different tokens")
		}
		token = value
	}
	if posts == 0 || token != k.frameCSRF(k.Admin) || token == k.Admin.CSRF {
		t.Fatal("page does not render this session's module-bound token")
	}
	contextField := regexp.MustCompile(`<input type="hidden" name="context" value="([^"]+)">`).FindStringSubmatch(page.Body)
	if len(contextField) != 2 {
		t.Fatal("form lacks context")
	}
	fields := url.Values{"context": {html.UnescapeString(contextField[1])}, "name": {"Browser CSRF template"}}
	for _, bad := range []string{"", k.Admin.CSRF, k.frameCSRF(k.Staff)} {
		fields.Set("csrf", bad)
		r := k.Admin.Do(http.MethodPost, workflows.Prefix+"/api/templates", fields, "X-CSRF-Token", "")
		if r.Code != http.StatusForbidden || !strings.Contains(r.Body, "csrf_required") {
			t.Fatalf("invalid frame CSRF: %d %s", r.Code, r.Body)
		}
	}
	fields.Set("csrf", token)
	r := k.Admin.Do(http.MethodPost, workflows.Prefix+"/api/templates", fields, "X-CSRF-Token", "")
	if r.Code != http.StatusCreated {
		t.Fatalf("browser form: %d %s", r.Code, r.Body)
	}
}
