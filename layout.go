package workflows

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"sync"
	"time"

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

// layoutWait bounds the layout read when a screen is drawn. The core answers it in
// milliseconds; if the core takes the call and never answers, the screen still draws
// its panels in the declared order, without the setup bar, once this wait runs out.
// Only the layout read has this bound; the screen's data reads keep the request's
// context.
const layoutWait = time.Duration(three * billion)

// layoutView reads the viewer's arrangement of page through the kit's LayoutViewFor.
// live is false when the core couldn't answer; the view then holds the declared order
// and draws no controls. The frame may send the context token as a header, so it goes
// into the address the view reads; a one-time message never goes back to the forms.
func (s *Server) layoutView(r *http.Request, v viewer, page string) (modulekit.LayoutView, bool, error) {
	lr := r.Clone(r.Context())
	q := lr.URL.Query()
	q.Del("message")
	if v.Token != "" {
		q.Set(modulekit.ContextParam, v.Token)
	}
	lr.URL.RawQuery = q.Encode()
	if s.c.Core != "" && s.c.Token != "" && v.Token != "" {
		ctx, cancel := context.WithTimeout(r.Context(), layoutWait)
		defer cancel()
		view, err := modulekit.LayoutViewFor(lr.WithContext(ctx), s.layoutClient(), page, layoutAction)
		if err == nil {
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
	view := modulekit.LayoutView{Page: page, Action: layoutAction}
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
		Data: data, Message: r.URL.Query().Get("message"), Error: r.URL.Query().Get("error")}
	view, live, err := s.layoutView(r, v, page)
	if err != nil {
		s.c.Log.Printf("workflows: layout %s: %v", page, err)
		http.Error(w, "the page could not be drawn", http.StatusInternalServerError)
		return
	}
	lay := &screenLayout{Page: page, Editing: live && view.Editing}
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
			if side {
				lay.Side = append(lay.Side, lp)
			} else {
				lay.Main = append(lay.Main, lp)
			}
		}
	}
	if live {
		// The Customize buttons move a panel past the panel the viewer sees next to it,
		// so they come from the panels drawn here, not from every panel the core lists.
		view = drawnOnly(view, lay.Main, lay.Side)
		lay.Bar = view.Bar()
		lay.HiddenList = view.HiddenPanels("")
		for i := range lay.Main {
			lay.Main[i].Buttons = view.Buttons(lay.Main[i].ID)
		}
		for i := range lay.Side {
			lay.Side[i].Buttons = view.Buttons(lay.Side[i].ID)
		}
	}
	s.render(w, http.StatusOK, name, d)
}

// drawnOnly keeps in view's arrangement the hidden panels (for the Customize list of
// hidden panels) and the shown panels that were drawn, in the viewer's order. A shown
// panel with no body on this screen, such as Steps before a workflow is applied, is
// left out, so no button moves a panel past it.
func drawnOnly(view modulekit.LayoutView, cols ...[]layoutPanel) modulekit.LayoutView {
	drawn := map[string]bool{}
	for _, col := range cols {
		for _, p := range col {
			drawn[p.ID] = true
		}
	}
	var keep []modulekit.LayoutPanel
	for _, p := range view.Arrangement.Panels {
		if p.Hidden || drawn[p.ID] {
			keep = append(keep, p)
		}
	}
	view.Arrangement.Panels = keep
	return view
}
