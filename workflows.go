// Package workflows is the Workflows module for Togavsu: versioned practice-area
// templates of tasks, deadlines, calendar events, documents and messages, applied to a
// matter by hand or by trigger, plus the firm's tasks.
//
// The module reaches core records only through the core API with its scoped token and
// the viewer's context token. Walls, roles and attorney-only rules come from the core.
// Its own rows live in schema mod_workflows.
package workflows

import (
	"database/sql"
	"embed"
	"io"
	"io/fs"
	"log"
	"net/http"
	"time"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// ID is the module id from the manifest.
const ID = "workflows"

// Version is the module version from the manifest.
const Version = "1.0.2"

// Prefix is where the core serves the module's pages.
const Prefix = "/m/" + ID

// ContextHeader carries a frame's context token on calls back to the core.
const ContextHeader = "X-Togavsu-Context-Token"

//go:embed package
var packageFS embed.FS

//go:embed pages
var pagesFS embed.FS

// Files returns the package files (manifest, pending.yaml and migrations) by package path.
func Files() (map[string][]byte, error) {
	dir, err := fs.Sub(packageFS, "package")
	if err != nil {
		return nil, err
	}
	return modulekit.Files(dir)
}

// Config is what the container gets: the core's address, its secrets and its own DB.
type Config struct {
	Core          string
	Token         string
	WebhookSecret string
	DB            *sql.DB
	HTTP          *http.Client
	Now           func() time.Time
	SkewSeconds   int
	Log           *log.Logger
}

// Server is the module's HTTP server.
type Server struct {
	c Config
}

// New returns the server.
func New(c Config) *Server {
	if c.HTTP == nil {
		c.HTTP = http.DefaultClient
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Log == nil {
		c.Log = log.New(io.Discard, "", zero)
	}
	return &Server{c: c}
}

// Handler serves every page, JSON endpoint and the event webhook.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	for _, rt := range s.routes() {
		m.HandleFunc(rt.Method+" "+rt.Path, rt.handler)
	}
	m.HandleFunc("POST /events", s.events)
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })
	m.HandleFunc("GET /static/{name}", s.static)
	m.Handle("/layout/", modulekit.LayoutFormHandler(s.layoutClient()))
	return m
}
