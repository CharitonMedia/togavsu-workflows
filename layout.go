package workflows

import (
	"bytes"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// Screen layouts (core PRD 8.6). Every staff screen Workflows serves in a frame is a list
// of panels the manifest declares under layout_pages. Each person moves, hides and saves
// setups of those panels with the setup bar and Customize buttons; the core keeps the
// arrangement, and the screen draws its panels in that order. When the core can't be
// reached the screen draws the panels in the declared order with no bar.

// layoutAction is the frame address the layout forms post to; Handler mounts
// modulekit.LayoutFormHandler at /layout/.
const layoutAction = Prefix + "/layout"

// Layout page ids as the manifest declares them under layout_pages.
const (
	layoutTasks     = "tasks"
	layoutMatter    = "matter"
	layoutTemplates = "templates"
	layoutTemplate  = "template"
	layoutQuick     = "quick"
	layoutSearch    = "search"
)

var (
	layoutOnce  sync.Once
	layoutPages map[string]modulekit.LayoutPage
	layoutErr   error
)

// declaredLayouts reads layout_pages from the embedded manifest once.
func declaredLayouts() (map[string]modulekit.LayoutPage, error) {
	layoutOnce.Do(func() {
		raw, err := packageFS.ReadFile("package/" + modulekit.ManifestFile)
		if err != nil {
			layoutErr = err
			return
		}
		m, err := modulekit.ParseManifest(raw)
		if err != nil {
			layoutErr = err
			return
		}
		layoutPages = map[string]modulekit.LayoutPage{}
		for _, p := range m.LayoutPages {
			layoutPages[p.ID] = p
		}
	})
	return layoutPages, layoutErr
}

func (s *Server) layoutClient() modulekit.LayoutClient {
	return modulekit.LayoutClient{Core: s.c.Core, Token: s.c.Token, Module: ID, HTTP: s.c.HTTP}
}

// layoutPanel is one drawn panel: its title, Customize buttons and body.
type layoutPanel struct {
	ID, Title     string
	Buttons, Body template.HTML
}

// screenLayout is what a screen template draws: the setup bar, the two columns and the
// Customize list of hidden panels.
type screenLayout struct {
	Page       string
	Editing    bool
	Bar        template.HTML
	HiddenList template.HTML
	Main, Side []layoutPanel
}

// layoutView reads the viewer's arrangement of page. live is false when the core
// couldn't answer; the view then holds the declared order and draws no controls.
func (s *Server) layoutView(r *http.Request, v viewer, page string) (modulekit.LayoutView, bool, error) {
	q := url.Values{}
	for k, vals := range r.URL.Query() {
		q[k] = append([]string(nil), vals...)
	}
	editing := q.Get(modulekit.EditParam) == "1"
	notice := q.Get(modulekit.NoticeParam)
	q.Del(modulekit.EditParam)
	q.Del(modulekit.NoticeParam)
	q.Del("message")
	if v.Token != "" {
		q.Set(modulekit.ContextParam, v.Token)
	}
	view := modulekit.LayoutView{Page: page, Action: layoutAction, Back: Prefix + r.URL.Path, Context: v.Token,
		CSRF: r.Header.Get(modulekit.FrameSessionCSRFHeader), Editing: editing, Notice: notice}
	if enc := q.Encode(); enc != "" {
		view.Back += "?" + enc
	}
	if s.c.Core != "" && s.c.Token != "" && v.Token != "" {
		a, err := s.layoutClient().Arrangement(r.Context(), v.Token, page)
		if err == nil {
			view.Arrangement = a
			return view, true, nil
		}
		s.c.Log.Printf("workflows: layout %s: %v", page, err)
	}
	pages, err := declaredLayouts()
	if err != nil {
		return modulekit.LayoutView{}, false, err
	}
	decl, ok := pages[page]
	if !ok {
		return modulekit.LayoutView{}, false, fmt.Errorf("workflows: layout page %q is not in the manifest", page)
	}
	view.Editing = false
	for _, p := range decl.Panels {
		view.Arrangement.Panels = append(view.Arrangement.Panels, modulekit.LayoutPanel{ID: p.ID, Title: p.Title, Tab: p.Tab, Side: p.Side, Hidden: p.Hidden})
	}
	return view, false, nil
}

// screen draws a staff screen as panels. Template name draws the page and calls
// "layout" with .Layout; each panel's body is the template name.<panel id>, run with
// the page data. A panel whose body is empty, such as Milestones before a workflow is
// chosen, is left out.
func (s *Server) screen(w http.ResponseWriter, r *http.Request, v viewer, name, page, title string, m *coreMatter, data any) {
	d := pageData{Title: title, Context: contextToken(r), CSRF: r.Header.Get(modulekit.FrameSessionCSRFHeader), Viewer: v, Matter: m,
		Data: data, Message: r.URL.Query().Get("message")}
	view, live, err := s.layoutView(r, v, page)
	if err != nil {
		s.c.Log.Printf("workflows: layout %s: %v", page, err)
		http.Error(w, "the page could not be drawn", http.StatusInternalServerError)
		return
	}
	lay := &screenLayout{Page: page, Editing: live && view.Editing}
	if live {
		lay.Bar = view.Bar()
		lay.HiddenList = view.HiddenPanels("")
	}
	d.Layout = lay
	for _, side := range []bool{false, true} {
		for _, p := range view.Column("", side) {
			var b bytes.Buffer
			if err := pages.ExecuteTemplate(&b, name+"."+p.ID, d); err != nil {
				s.c.Log.Printf("workflows: page %s.%s: %v", name, p.ID, err)
				http.Error(w, "the page could not be drawn", http.StatusInternalServerError)
				return
			}
			if strings.TrimSpace(b.String()) == "" {
				continue
			}
			lp := layoutPanel{ID: p.ID, Title: p.Title, Body: template.HTML(b.String())}
			if live {
				lp.Buttons = view.Buttons(p.ID)
			}
			if side {
				lay.Side = append(lay.Side, lp)
			} else {
				lay.Main = append(lay.Main, lp)
			}
		}
	}
	s.render(w, http.StatusOK, name, d)
}
