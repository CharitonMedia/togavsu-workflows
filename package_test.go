package workflows

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func manifest(t *testing.T) string {
	t.Helper()
	files, err := Files()
	if err != nil {
		t.Fatal(err)
	}
	m, ok := files["togavsu-module.yaml"]
	if !ok {
		t.Fatal("no togavsu-module.yaml in the package")
	}
	return string(m)
}

func TestPackageFiles(t *testing.T) {
	files, err := Files()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	want := "migrations/0001_schema.sql migrations/0002_views.sql migrations/0003_reliability.sql migrations/0004_reminder_failures.sql migrations/0005_step_sets_milestone.sql migrations/0006_document_missing.sql migrations/0007_trigger_matches.sql pending.yaml togavsu-module.yaml"
	if got := strings.Join(names, " "); got != want {
		t.Fatalf("package files:\n%s\nwant\n%s", got, want)
	}
}

func TestManifestShape(t *testing.T) {
	m := manifest(t)
	for _, want := range []string{"id: workflows\n", `version: "` + Version + `"`, "author: Chariton Media", "license: Same as Togavsu", "price: Free",
		"homepage: https://github.com/CharitonMedia/togavsu-workflows", "events: /events"} {
		if !strings.Contains(m, want) {
			t.Errorf("manifest lacks %q", want)
		}
	}
	if n := strings.Count(m, "  - scope: "); n != 18 {
		t.Errorf("%d scopes, want 18", n)
	}
	// Without both layout scopes the core refuses a read and answers a change with
	// no arrangement.
	for _, scope := range []string{"layouts:read", "layouts:write"} {
		if !strings.Contains(m, "  - scope: "+scope+"\n") {
			t.Errorf("manifest lacks scope %s", scope)
		}
	}
	if !strings.Contains(m, "  - scope: firm:read\n") {
		t.Error("firm:read permission missing")
	}
	if n := strings.Count(m, "required: false"); n != four {
		t.Errorf("%d optional scopes, want 4", n)
	}
	for _, s := range []string{"contracts:call", "mail:send", "notes:write", "doc_tender:read"} {
		i := strings.Index(m, "scope: "+s)
		if i < 0 || !strings.HasPrefix(strings.TrimSpace(m[i+len("scope: "+s):]), "required: false") {
			t.Errorf("%s is not optional", s)
		}
	}
	for _, k := range []string{"business_weekdays", "federal_holidays", "default_offset_unit", "task_due_reminder_hours"} {
		if !strings.Contains(m, "key: "+k) {
			t.Errorf("setting %s missing", k)
		}
	}
	if n := strings.Count(regexp.MustCompile(`(?s)help:.*?\nevents:`).FindString(m), "    - id: "); n != four {
		t.Errorf("%d help pages, want 4", n)
	}
	if !strings.Contains(m, "heading: Workflows") {
		t.Error("help heading")
	}
	if !strings.Contains(m, "tab: tasks") || !strings.Contains(m, "- id: tasks\n    title: Tasks\n    placement: home") {
		t.Error("the widget target names the tasks tab, which must be a home tab")
	}
}

func TestManifestPathsServed(t *testing.T) {
	m := manifest(t)
	h := New(Config{}).Handler()
	for _, match := range regexp.MustCompile(`(?m)^\s+(?:path|events): (/\S*)$`).FindAllStringSubmatch(m, -1) {
		p := match[1]
		method := http.MethodGet
		if p == "/events" {
			method = http.MethodPost
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, p, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s = %d, want 401", method, p, rec.Code)
		}
	}
}

func TestMigrationRules(t *testing.T) {
	files, _ := Files()
	coreFK := regexp.MustCompile(`REFERENCES core\.[a-z_]+ \(id\)( ON DELETE [A-Z ]+)?`)
	for name, b := range files {
		if !strings.HasPrefix(name, "migrations/") {
			continue
		}
		up := gooseUpOnly(string(b))
		var stmts []string
		for _, line := range strings.Split(up, "\n") {
			if i := strings.Index(line, "--"); i >= 0 {
				line = line[:i]
			}
			stmts = append(stmts, line)
		}
		for _, st := range strings.Split(strings.Join(stmts, "\n"), ";") {
			st = strings.TrimSpace(st)
			if st == "" {
				continue
			}
			ok := regexp.MustCompile(`^CREATE (TABLE|INDEX|UNIQUE INDEX|VIEW) `).MatchString(st) ||
				strings.HasPrefix(st, "ALTER TABLE") ||
				strings.HasPrefix(st, "DROP VIEW IF EXISTS")
			if !ok {
				t.Errorf("%s: statement %q", name, st[:min(40, len(st))])
			}
		}
		for _, fk := range coreFK.FindAllStringSubmatch(up, -1) {
			if fk[1] != " ON DELETE RESTRICT" {
				t.Errorf("%s: %s", name, fk[0])
			}
		}
	}
}

// gooseUpOnly keeps the Up section of a goose migration (core upSection).
func gooseUpOnly(src string) string {
	var b strings.Builder
	for _, line := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(strings.ReplaceAll(line, "--", ""))
		if strings.EqualFold(trimmed, "+goose down") {
			break
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}
