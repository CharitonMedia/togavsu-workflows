package acceptance

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	workflows "github.com/CharitonMedia/togavsu-workflows"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// Acceptance suite on the composed core (pkg/modulekit/coretest). The module is
// installed from its signed package, approved, and served in-process.
//
// A criterion whose CORE item is missing from the pinned core is written in full and
// skipped with t.Skip("needs CORE-XX") only after Accepts/OpenAPI shows it is absent.

const (
	docsFixtureID        = "docs-gen-fixture"
	docsGenerateContract = "documents.generate.v1"
	docsFakeFileID       = "00000000-0000-7000-8000-d0c5gen00001"
)

type kit struct {
	*coretest.Core
	t            *testing.T
	logs         *syncBuffer
	api          map[string]any
	signed       []byte
	priv         ed25519.PrivateKey
	server       *workflows.Server
	docsLinked   bool
	docsFakeFile string
	docs         *docsFake
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// newKit starts the core, serves the workflows module and builds its signed package
// with a throwaway key, without installing it.
func newKit(t *testing.T) *kit { return newKitWithTransport(t, nil) }

func newKitWithTransport(t *testing.T, transport http.RoundTripper, now ...func() time.Time) *kit {
	t.Helper()
	c := coretest.New(t)
	k := &kit{Core: c, t: t, logs: &syncBuffer{}, docsFakeFile: docsFakeFileID, docs: &docsFake{fileID: docsFakeFileID}}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("module log:\n%s", k.logs.String())
		}
	})
	c.Serve(workflows.ID, func(m coretest.Module) http.Handler {
		var clock func() time.Time
		if len(now) > 0 {
			clock = now[0]
		}
		k.server = workflows.New(workflows.Config{
			Now:  clock,
			Core: m.CoreURL, Token: m.Token, WebhookSecret: m.WebhookSecret, DB: m.DB,
			HTTP: &http.Client{Transport: transport}, SkewSeconds: 300, Log: log.New(k.logs, "", 0),
		})
		handler := k.server.Handler()
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/openapi.json" {
				w.Header().Set(modulekit.FrameSessionCSRFHeader, r.Header.Get(modulekit.FrameSessionCSRFHeader))
			}
			handler.ServeHTTP(w, r)
		})
	})
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	k.priv = priv
	k.signed, _, err = modulekit.BuildInstallable(priv, shipped(t))
	if err != nil {
		t.Fatal(err)
	}
	c.TrustKey("Workflows test key", pub)
	r := c.NewClient().Do("GET", "/api/v1/openapi.json", nil)
	if r.Code != http.StatusOK {
		t.Fatalf("openapi: %d", r.Code)
	}
	if err := json.Unmarshal([]byte(r.Body), &k.api); err != nil {
		t.Fatal(err)
	}
	return k
}

// installed is newKit with the workflows module installed and every permission approved.
func installed(t *testing.T) *kit {
	t.Helper()
	k := newKit(t)
	k.Install(k.signed)
	k.ApproveAll(workflows.ID)
	return k
}

// installedWithDocs is installed plus a tiny signed documents.generate.v1 provider,
// linked for workflows via POST /api/v1/modules/contract-links.
func installedWithDocs(t *testing.T) *kit {
	t.Helper()
	k := installed(t)
	k.needs("CORE-31")
	k.installDocsFixture()
	k.linkDocs()
	return k
}

func shipped(t *testing.T) map[string][]byte {
	t.Helper()
	f, err := workflows.Files()
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func installable(t *testing.T) (map[string][]byte, []modulekit.Held) {
	t.Helper()
	ip, err := modulekit.Installable(shipped(t))
	if err != nil {
		t.Fatal(err)
	}
	return ip.Files, ip.Held
}

// has reports whether the core OpenAPI serves method at path.
func (k *kit) has(method, path string) bool {
	paths, _ := k.api["paths"].(map[string]any)
	ops, _ := paths[path].(map[string]any)
	_, ok := ops[strings.ToLower(method)]
	return ok
}

// needs skips unless every named CORE item is present in Accepts().CoreItems, or (when
// detectable) on the core OpenAPI surface.
func (k *kit) needs(items ...string) {
	k.t.Helper()
	for _, item := range items {
		if !k.landed(item) {
			k.t.Skip("needs " + item)
		}
	}
}

func (k *kit) landed(item string) bool {
	acc := modulekit.Accepts()
	if slices.Contains(acc.CoreItems, item) {
		return true
	}
	switch item {
	case "CORE-30":
		// Wider service calls: createDeadline / createCalendarEvent as a module token.
		return k.has("POST", "/api/v1/deadlines") && k.has("POST", "/api/v1/calendar-events")
	case "CORE-31":
		return k.has("POST", "/api/v1/modules/contract-links")
	case "CORE-04", "CORE-05", "CORE-29":
		return k.has("POST", "/api/v1/mail/messages")
	}
	return false
}

// --- Calling the module as a viewer through the core's /m/ route ---

func (k *kit) ctx(who, matter string) string {
	k.t.Helper()
	body := map[string]any{}
	if matter != "" {
		body["matter_id"] = matter
	}
	r := k.As(who).Do("POST", "/api/v1/modules/"+workflows.ID+"/context-tokens", body)
	if r.Code != http.StatusCreated {
		return ""
	}
	tok, _ := r.JSON["token"].(string)
	return tok
}

func at(path, tok string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return "/m/" + workflows.ID + path + sep + "context=" + url.QueryEscape(tok)
}

func (k *kit) do(who, method, path, matter string, body any) coretest.Resp {
	k.t.Helper()
	return k.doTok(k.As(who), k.ctx(who, matter), method, path, body)
}

func (k *kit) doTok(u *coretest.User, tok, method, path string, body any) coretest.Resp {
	k.t.Helper()
	if method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions {
		return u.Do(method, at(path, tok), body, "X-CSRF-Token", k.frameCSRF(u))
	}
	return u.Do(method, at(path, tok), body)
}

func (k *kit) want(r coretest.Resp, code int) coretest.Resp {
	k.t.Helper()
	if r.Code != code {
		k.t.Fatalf("status %d, want %d: %s", r.Code, code, r.Body)
	}
	return r
}

func (k *kit) decode(r coretest.Resp, v any) {
	k.t.Helper()
	if err := json.Unmarshal([]byte(r.Body), v); err != nil {
		k.t.Fatalf("not JSON (%d): %s", r.Code, r.Body)
	}
}

func (k *kit) id(r coretest.Resp) string {
	k.t.Helper()
	id, _ := r.JSON["id"].(string)
	if id == "" {
		k.t.Fatalf("no id in %d %s", r.Code, r.Body)
	}
	return id
}

func (k *kit) coreJSON(who, path string, v any) coretest.Resp {
	k.t.Helper()
	r := k.As(who).Do("GET", path, nil)
	if v != nil && r.Code == http.StatusOK {
		k.decode(r, v)
	}
	return r
}

func (k *kit) moduleCount(q string, args ...any) int {
	k.t.Helper()
	var n int
	if err := k.ModuleDB(workflows.ID).QueryRow(q, args...).Scan(&n); err != nil {
		k.t.Fatalf("%s: %v", q, err)
	}
	return n
}

func (k *kit) setModuleSetting(key, value string) {
	k.t.Helper()
	k.Admin.Must(http.StatusOK, "PUT", "/api/v1/modules/"+workflows.ID+"/settings", map[string]string{key: value})
}

// --- Tiny documents.generate.v1 fixture provider (acceptance only) ---

func (k *kit) installDocsFixture() {
	k.t.Helper()
	k.Serve(docsFixtureID, func(m coretest.Module) http.Handler {
		return k.docs.handler(m.WebhookSecret)
	})
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		k.t.Fatal(err)
	}
	signed, _, err := modulekit.BuildInstallable(priv, docsFixtureFiles())
	if err != nil {
		k.t.Fatal(err)
	}
	k.TrustKey("Docs generate fixture key", pub)
	k.Install(signed)
	k.ApproveAll(docsFixtureID)
}

func (k *kit) linkDocs() {
	k.t.Helper()
	k.Admin.Must(http.StatusCreated, "POST", "/api/v1/modules/contract-links", map[string]any{
		"contract": docsGenerateContract, "consumer_id": workflows.ID, "provider_id": docsFixtureID,
	})
	k.docsLinked = true
}

func docsFixtureFiles() map[string][]byte {
	manifest := fmt.Sprintf(`id: %s
name: Documents Generate Fixture
version: "1.0.0"
author: Chariton Media
homepage: https://github.com/CharitonMedia/togavsu-workflows
license: Same as Togavsu
price: Free
container:
  image: ghcr.io/charitonmedia/togavsu-docs-gen-fixture
  digest: sha256:0000000000000000000000000000000000000000000000000000000000000000
  port: 8080
  events: /events
permissions:
  - scope: contracts:provide
    reason: Provide documents.generate.v1 for workflows acceptance.
provides:
  - contract: %s
    operations:
      - name: generate
        path: /contracts/generate
      - name: list_templates
        path: /contracts/list_templates
help:
  heading: Documents Generate Fixture
  pages:
    - id: overview
      title: Documents Generate Fixture
      keywords: [documents, generate, fixture]
      covers: []
      body: |
        Acceptance-only provider of documents.generate.v1.
`, docsFixtureID, docsGenerateContract)
	return map[string][]byte{
		modulekit.ManifestFile:        []byte(manifest),
		"migrations/0001_fixture.sql": []byte("-- Acceptance fixture schema.\nCREATE TABLE fixture_marker (id TEXT PRIMARY KEY);\n"),
	}
}

// docsFake is the acceptance provider of documents.generate.v1. It answers in the
// contract's exact shape (docs/contracts/documents.generate.v1.md), records every
// request, and has a switch for each refusal.
type docsFake struct {
	mu     sync.Mutex
	fileID string
	// refuse is a refusal code generate answers until it is cleared.
	refuse string
	// need makes generate answer missing_input until every required token is sent.
	need []docsMissing
	// noFile makes generate answer ok with no file.
	noFile bool
	// down makes every operation answer HTTP 500.
	down     bool
	requests []docsRequest
}

type docsMissing struct {
	Token    string       `json:"token"`
	Label    string       `json:"label"`
	Type     string       `json:"type"`
	Required bool         `json:"required"`
	Choices  []docsChoice `json:"choices"`
}

type docsChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// docsRequest is one contract request the fake received.
type docsRequest struct {
	Op, RequestID, TemplateID, MatterID, OnBehalfOf string
	Inputs                                          map[string]string
	HasContext                                      bool
}

var docsRefusals = map[string]string{
	"missing_input":     "This document needs a few more values.",
	"template_archived": "This template is archived.",
	"not_found":         "That template doesn't exist.",
	"not_allowed":       "Only firm staff can generate documents.",
	"invalid_input":     "The template has a mistake in it.",
	"unsupported":       "This template asks for a repeating list. Generate it from Documents.",
	"unavailable":       "This document is still being made. Try again shortly.",
}

func (d *docsFake) set(change func(*docsFake)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	change(d)
}

// calls returns the requests received for one operation, oldest first.
func (d *docsFake) calls(op string) []docsRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []docsRequest
	for _, r := range d.requests {
		if r.Op == op {
			out = append(out, r)
		}
	}
	return out
}

func (d *docsFake) handler(secret string) http.Handler {
	mux := http.NewServeMux()
	refusal := func(w http.ResponseWriter, code string, missing []docsMissing) {
		body := map[string]any{"code": code, "message": docsRefusals[code]}
		if code == "missing_input" {
			for i := range missing {
				if missing[i].Choices == nil {
					missing[i].Choices = []docsChoice{}
				}
			}
			body["missing"] = missing
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": body})
	}
	serve := func(op string, answer func(http.ResponseWriter, docsRequest)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, "unreadable", http.StatusBadRequest)
				return
			}
			if err := modulekit.VerifyWebhookHeaders(secret, r.Header, raw, time.Now(), 300*time.Second); err != nil {
				http.Error(w, "bad signature", http.StatusUnauthorized)
				return
			}
			var env struct {
				RequestID string `json:"request_id"`
				Input     *struct {
					TemplateID string            `json:"template_id"`
					MatterID   string            `json:"matter_id"`
					Inputs     map[string]string `json:"inputs"`
					OnBehalfOf string            `json:"on_behalf_of_user_id"`
				} `json:"input"`
			}
			bad := json.Unmarshal(raw, &env) != nil || len(env.RequestID) != 36 || env.Input == nil
			req := docsRequest{Op: op, RequestID: env.RequestID, HasContext: r.Header.Get(workflows.ContextHeader) != ""}
			if env.Input != nil {
				req.TemplateID, req.MatterID, req.Inputs, req.OnBehalfOf = env.Input.TemplateID, env.Input.MatterID, env.Input.Inputs, env.Input.OnBehalfOf
			}
			d.mu.Lock()
			d.requests = append(d.requests, req)
			down := d.down
			d.mu.Unlock()
			if down {
				http.Error(w, "down", http.StatusInternalServerError)
				return
			}
			if bad {
				refusal(w, "invalid_input", nil)
				return
			}
			if !req.HasContext {
				refusal(w, "not_allowed", nil)
				return
			}
			answer(w, req)
		}
	}
	mux.HandleFunc("POST /contracts/generate", serve("generate", func(w http.ResponseWriter, req docsRequest) {
		d.mu.Lock()
		refuse, need, noFile, fileID := d.refuse, append([]docsMissing(nil), d.need...), d.noFile, d.fileID
		d.mu.Unlock()
		if req.TemplateID == "" || req.MatterID == "" || req.Inputs == nil {
			refusal(w, "invalid_input", nil)
			return
		}
		if refuse != "" {
			refusal(w, refuse, need)
			return
		}
		for _, m := range need {
			if m.Required && req.Inputs[m.Token] == "" {
				refusal(w, "missing_input", need)
				return
			}
		}
		files := []map[string]string{}
		if !noFile {
			files = append(files, map[string]string{"file_id": fileID, "template_id": req.TemplateID, "arrival_name": "fixture-2026-01-05.docx"})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"run_id": "run-fixture-1", "files": files}})
	}))
	mux.HandleFunc("POST /contracts/list_templates", serve("list_templates", func(w http.ResponseWriter, _ docsRequest) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"templates":[{"template_id":"tmpl-fixture","name":"Fixture","kind":"template","practice_area_ids":[]}]}}`))
	}))
	mux.HandleFunc("POST /events", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	return mux
}

func installedWithTransport(t *testing.T, transport http.RoundTripper) *kit {
	t.Helper()
	k := newKitWithTransport(t, transport)
	k.Install(k.signed)
	k.ApproveAll(workflows.ID)
	return k
}

// frameCSRF reads the module-bound token delivered by the real core on a frame GET.
// The test adapter above exposes that header on the OpenAPI response so even users
// denied module pages can pass CSRF and reach the module's authorization checks.
func (k *kit) frameCSRF(u *coretest.User) string {
	k.t.Helper()
	req, err := http.NewRequest(http.MethodGet, k.URL+"/m/"+workflows.ID+"/api/openapi.json", nil)
	if err != nil {
		k.t.Fatal(err)
	}
	res, err := u.HTTP.Do(req)
	if err != nil {
		k.t.Fatal(err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	token := res.Header.Get(modulekit.FrameSessionCSRFHeader)
	if res.StatusCode != http.StatusOK || token == "" {
		k.t.Fatalf("frame GET: status %d, missing module CSRF token: %t", res.StatusCode, token == "")
	}
	return token
}
