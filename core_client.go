package workflows

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Core API client. Every call carries the module token; a viewer-triggered call also
// carries that viewer's context token so the core's access rules apply (MOD-WFL-07).

func success(code int) bool { return code >= http.StatusOK && code < http.StatusMultipleChoices }

func readProblem(resp *http.Response, path string) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, int64(one<<sixteenBits)))
	var p struct {
		Code    string `json:"code"`
		Detail  string `json:"detail"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &p)
	detail := p.Detail
	if detail == "" {
		detail = p.Message
	}
	return &coreError{Status: resp.StatusCode, Code: p.Code, Detail: detail, Path: path}
}

func (s *Server) request(ctx context.Context, method, path, tok string, hdr map[string]string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(s.c.Core, "/")+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.c.Token)
	if tok != "" {
		req.Header.Set(ContextHeader, tok)
	}
	if method != http.MethodGet {
		req.Header.Set("Idempotency-Key", newID())
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := s.c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if !success(resp.StatusCode) {
		defer resp.Body.Close()
		return nil, readProblem(resp, path)
	}
	return resp, nil
}

func (s *Server) call(ctx context.Context, method, path, tok string, body, out any) error {
	return s.callWithKey(ctx, method, path, tok, "", body, out)
}

func (s *Server) callWithKey(ctx context.Context, method, path, tok, key string, body, out any) error {
	var rd io.Reader
	hdr := map[string]string{}
	if key != "" {
		hdr["Idempotency-Key"] = key
	}
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
		hdr["Content-Type"] = "application/json"
	}
	resp, err := s.request(ctx, method, path, tok, hdr, rd)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

type pageCursor struct {
	NextCursor *string `json:"next_cursor"`
}

func listAll[T any](ctx context.Context, s *Server, path string, q url.Values, tok string) ([]T, error) {
	if q == nil {
		q = url.Values{}
	}
	var out []T
	for {
		var pg struct {
			Data []T        `json:"data"`
			Page pageCursor `json:"page"`
		}
		if err := s.call(ctx, http.MethodGet, path+"?"+q.Encode(), tok, nil, &pg); err != nil {
			return nil, err
		}
		out = append(out, pg.Data...)
		if pg.Page.NextCursor == nil || *pg.Page.NextCursor == "" {
			return out, nil
		}
		q.Set("cursor", *pg.Page.NextCursor)
	}
}

func (s *Server) getMatter(ctx context.Context, tok, id string) (coreMatter, error) {
	var m coreMatter
	err := s.call(ctx, http.MethodGet, "/api/v1/matters/"+url.PathEscape(id), tok, nil, &m)
	return m, err
}

func (s *Server) practiceAreas(ctx context.Context, tok string) (map[string]string, error) {
	type pa struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	list, err := listAll[pa](ctx, s, "/api/v1/practice-areas", nil, tok)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, a := range list {
		out[a.ID] = a.Name
	}
	return out, nil
}

func areaList(m map[string]string) []area {
	var out []area
	for id, n := range m {
		out = append(out, area{id, n})
	}
	return out
}

func (s *Server) directoryUsers(ctx context.Context, tok string) ([]dirUser, error) {
	return listAll[dirUser](ctx, s, "/api/v1/user-directory", nil, tok)
}

// matterAccessible reports whether the viewer may see the matter. A core not_found
// means the viewer may not, as for a client off the matter (MOD-WFL-07).
func (s *Server) matterAccessible(ctx context.Context, tok, matterID string) bool {
	_, err := s.getMatter(ctx, tok, matterID)
	if err == nil {
		return true
	}
	if isStatus(err, http.StatusNotFound) || isStatus(err, http.StatusForbidden) {
		return false
	}
	// On core failure, omit rather than show a matter the core did not confirm.
	return false
}

// accessibleMatters is one batched matter lookup: every matter the viewer may see.
// The pinned listMatter API has q/status/practice filters, but no id-set filter.
// Omitting status includes closed matters. A matter-specific list uses one get.
func (s *Server) accessibleMatters(ctx context.Context, tok string, matterIDs ...string) (map[string]coreMatter, error) {
	if len(matterIDs) > zero && matterIDs[zero] != "" {
		m, err := s.getMatter(ctx, tok, matterIDs[zero])
		if err != nil {
			return nil, err
		}
		return map[string]coreMatter{m.ID: m}, nil
	}
	list, err := listAll[coreMatter](ctx, s, "/api/v1/matters", nil, tok)
	if err != nil {
		return nil, err
	}
	out := make(map[string]coreMatter, len(list))
	for _, m := range list {
		out[m.ID] = m
	}
	return out, nil
}

type matterParty struct {
	ID        string `json:"id"`
	MatterID  string `json:"matter_id"`
	ContactID string `json:"contact_id"`
	Role      string `json:"role"`
	Primary   bool   `json:"primary"`
}

// matterPartyContactID returns a party contact on the matter by role (default client).
func (s *Server) matterPartyContactID(ctx context.Context, tok, matterID, role string) (string, error) {
	if role == "" {
		role = "client"
	}
	q := url.Values{"matter_id": {matterID}}
	list, err := listAll[matterParty](ctx, s, "/api/v1/matter-parties", q, tok)
	if err != nil {
		return "", err
	}
	var fallback string
	for _, p := range list {
		if !strings.EqualFold(p.Role, role) {
			continue
		}
		if p.Primary {
			return p.ContactID, nil
		}
		if fallback == "" {
			fallback = p.ContactID
		}
	}
	if fallback != "" {
		return fallback, nil
	}
	return "", unprocessable("matter has no "+role+" party contact", nil)
}

type coreDeadline struct {
	ID       string `json:"id"`
	MatterID string `json:"matter_id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	DueOn    string `json:"due_on"`

	UpdatedAt string `json:"updated_at"`
}

func (s *Server) getDeadline(ctx context.Context, tok, id string) (coreDeadline, error) {
	var d coreDeadline
	err := s.call(ctx, http.MethodGet, "/api/v1/deadlines/"+url.PathEscape(id), tok, nil, &d)
	return d, err
}

type coreCalendarEvent struct {
	ID       string `json:"id"`
	MatterID string `json:"matter_id"`
	Title    string `json:"title"`
	Kind     string `json:"kind"`
}

func (s *Server) getCalendarEvent(ctx context.Context, tok, id string) (coreCalendarEvent, error) {
	var e coreCalendarEvent
	err := s.call(ctx, http.MethodGet, "/api/v1/calendar-events/"+url.PathEscape(id), tok, nil, &e)
	return e, err
}

func (s *Server) notifyTaskDue(ctx context.Context, tok, userID, matterID, taskID, title string) error {
	body := map[string]any{
		"kind":    ID + ".task_due",
		"title":   "Task due soon: " + title,
		"link":    "/modules/" + ID + "/tasks",
		"user_id": userID,
	}
	if matterID != "" {
		body["matter_id"] = matterID
	}
	return s.call(ctx, http.MethodPost, "/api/v1/notifications", tok, body, nil)
}

func (s *Server) applicationMatterID(ctx context.Context, applicationID string) (string, error) {
	var matterID string
	err := s.c.DB.QueryRowContext(ctx, `SELECT matter_id FROM applications WHERE id = $1`, applicationID).Scan(&matterID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", notFound()
	}
	return matterID, err
}
