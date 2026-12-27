package workflows

import (
	"context"
	"errors"
	"net/url"
	"strings"
)

// Assignee eligibility and waiting steps.
//
// One rule decides who may hold a workflow assignment, and the pickers, the template
// endpoints, createTask and trigger execution all ask it. The core directory answers
// rows for every user to firm callers, clients and accountants included, so the module
// filters with this rule and nowhere else (the core's own firm-facing set is
// admin, attorney and staff).
//
// A step that cannot run yet because the firm must still supply a missing assignee or
// a milestone date waits: it stays open with the explanation as its note (the schema
// has no 'waiting' status), the run carries the joined explanation, and Retry
// re-evaluates the step once the firm can supply what was missing.

// eligibleAssigneeRoles are the firm roles a workflow assignment may name.
var eligibleAssigneeRoles = []string{"admin", "attorney", "staff"}

// userEligible reports whether a directory user may hold a workflow assignment:
// active and holding at least one eligible firm role.
func userEligible(u dirUser) bool {
	if !u.Active {
		return false
	}
	for _, r := range u.Roles {
		for _, want := range eligibleAssigneeRoles {
			if r == want {
				return true
			}
		}
	}
	return false
}

// assignableUsers keeps the directory rows a person may pick as an assignee.
func assignableUsers(users []dirUser) []dirUser {
	var out []dirUser
	for _, u := range users {
		if userEligible(u) {
			out = append(out, u)
		}
	}
	return out
}

// validAssigneeRule reports whether rule names a way a step picks its assignee.
func validAssigneeRule(rule string) bool {
	return rule == "responsible_attorney" || rule == "paralegal" || rule == "named_user"
}

// Refusals a template step's assignee carries. The steps table CHECKs named_user
// against a set assignee and the other rules against none; these turn what would
// be a raw database refusal into a clean 422.
const (
	assigneeRuleRefusal   = "assignee_rule must be responsible_attorney, paralegal or named_user"
	namedAssigneeRequired = "a named_user step needs an assignee (admin, attorney or staff)"
)

// assigneeRefusal is the explanation a step or task carries when its assignee may
// not hold the assignment.
func assigneeRefusal(name string) string {
	if strings.TrimSpace(name) == "" {
		name = "That user"
	}
	return name + " is not an eligible assignee (admin, attorney or staff)"
}

// waitingError marks a refusal a step waits on rather than fails with: the firm can
// still supply what is missing (an eligible assignee, a milestone date). The step
// stays open with the explanation as its note.
type waitingError struct{ msg string }

func (e *waitingError) Error() string { return e.msg }

func waiting(msg string) error { return &waitingError{msg: msg} }

// isWaiting reports whether err is a refusal the step waits on.
func isWaiting(err error) bool {
	var we *waitingError
	return errors.As(err, &we)
}

// undatedMilestoneWait is the note a task, deadline or calendar step waits with
// while the milestone it is timed from has no date.
func undatedMilestoneWait(key string) error {
	return waiting("milestone \"" + key + "\" has no date yet")
}

// directoryUserByID returns the core directory row for userID. found is false when
// the core lists no such user.
func (s *Server) directoryUserByID(ctx context.Context, tok, userID string) (u dirUser, found bool, err error) {
	if strings.TrimSpace(userID) == "" {
		return dirUser{}, false, nil
	}
	q := url.Values{"ids": {userID}}
	list, err := listAll[dirUser](ctx, s, "/api/v1/user-directory", q, tok)
	if err != nil {
		return dirUser{}, false, err
	}
	for _, cand := range list {
		if cand.ID == userID {
			return cand, true, nil
		}
	}
	return dirUser{}, false, nil
}

// assigneeEligible reports whether userID may hold a workflow assignment, with the
// directory name for the refusal text. It answers false without error for an empty
// id; a core that cannot answer is returned as an error for the caller to weigh.
func (s *Server) assigneeEligible(ctx context.Context, tok, userID string) (eligible bool, name string, err error) {
	u, found, err := s.directoryUserByID(ctx, tok, userID)
	if err != nil {
		return false, "", err
	}
	if !found || !userEligible(u) {
		return false, u.Name, nil
	}
	return true, u.Name, nil
}

// normalizeAssignee validates a template step's assignee rule and named assignee and
// returns the values the steps table stores: no assignee unless the rule is
// named_user, and a named assignee the directory says is eligible (admin, attorney
// or staff). A core that cannot answer is returned as an error; the refusal turns
// what the database CHECK would make a raw failure into a clean 422.
func (s *Server) normalizeAssignee(ctx context.Context, tok, rule string, assignee *string) (string, *string, error) {
	if !validAssigneeRule(rule) {
		return rule, nil, unprocessable(assigneeRuleRefusal, nil)
	}
	if rule != "named_user" {
		return rule, nil, nil
	}
	id := ""
	if assignee != nil {
		id = strings.TrimSpace(*assignee)
	}
	if id == "" {
		return rule, nil, unprocessable(namedAssigneeRequired, nil)
	}
	eligible, name, err := s.assigneeEligible(ctx, tok, id)
	if err != nil {
		return rule, nil, err
	}
	if !eligible {
		return rule, nil, unprocessable(assigneeRefusal(name), nil)
	}
	return rule, &id, nil
}

// waitingNote joins the explanations of an application's steps that wait on the firm
// (a missing assignee or a milestone date) for the run log, or nil when no step
// waits. A step whose record exists, a document step waiting for a person to press
// Generate, and a failed step are not waiting notes.
func (s *Server) waitingNote(ctx context.Context, appID string) error {
	rows, err := s.c.DB.QueryContext(ctx, `SELECT error_message FROM applied_steps
WHERE application_id = $1 AND status = 'open' AND error_message <> '' AND kind <> 'document'
  AND task_id IS NULL AND deadline_id IS NULL AND calendar_event_id IS NULL AND message_draft_id IS NULL
ORDER BY position`, appID)
	if err != nil {
		s.c.Log.Printf("workflows: waiting note for %s: %v", appID, err)
		return nil
	}
	defer rows.Close()
	var msgs []string
	for rows.Next() {
		var msg string
		if err := rows.Scan(&msg); err != nil {
			s.c.Log.Printf("workflows: waiting note for %s: %v", appID, err)
			return nil
		}
		msgs = append(msgs, msg)
	}
	if err := rows.Err(); err != nil {
		s.c.Log.Printf("workflows: waiting note for %s: %v", appID, err)
		return nil
	}
	if len(msgs) == zero {
		return nil
	}
	return errors.New("waiting on: " + strings.Join(msgs, "; "))
}
