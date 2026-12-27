package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The eligible internal roles are admin, attorney and staff; clients, accountants
// and inactive users may not hold a workflow assignment. These tests pin the one
// rule the pickers, the template endpoints, createTask and trigger execution share.

func dirUsers() []dirUser {
	return []dirUser{
		{ID: "u-admin", Name: "Admin User", Roles: []string{"admin"}, Active: true},
		{ID: "u-atty", Name: "Ada Attorney", Roles: []string{"attorney"}, Active: true},
		{ID: "u-staff", Name: "Sam Staff", Roles: []string{"staff"}, Active: true},
		{ID: "u-acct", Name: "Ari Accountant", Roles: []string{"accountant"}, Active: true},
		{ID: "u-client", Name: "Client Person", Roles: []string{"client"}, Active: true},
		{ID: "u-inactive", Name: "Idle Attorney", Roles: []string{"attorney"}, Active: false},
	}
}

func TestUserEligible(t *testing.T) {
	for _, u := range dirUsers() {
		var want bool
		switch u.ID {
		case "u-admin", "u-atty", "u-staff":
			want = true
		}
		if got := userEligible(u); got != want {
			t.Errorf("userEligible(%s) = %v, want %v", u.ID, got, want)
		}
	}
}

func TestAssignableUsersKeepsOnlyEligible(t *testing.T) {
	var ids []string
	for _, u := range assignableUsers(dirUsers()) {
		ids = append(ids, u.ID)
	}
	want := []string{"u-admin", "u-atty", "u-staff"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("assignableUsers = %v, want %v", ids, want)
	}
}

func TestValidAssigneeRule(t *testing.T) {
	for _, rule := range []string{"responsible_attorney", "paralegal", "named_user"} {
		if !validAssigneeRule(rule) {
			t.Errorf("validAssigneeRule(%q) = false, want true", rule)
		}
	}
	for _, rule := range []string{"", "client", "owner", "Responsible_Attorney"} {
		if validAssigneeRule(rule) {
			t.Errorf("validAssigneeRule(%q) = true, want false", rule)
		}
	}
}

func TestAssigneeRefusal(t *testing.T) {
	if got, want := assigneeRefusal("Client Person"), "Client Person is not an eligible assignee (admin, attorney or staff)"; got != want {
		t.Errorf("assigneeRefusal(name) = %q, want %q", got, want)
	}
	if got := assigneeRefusal("  "); got != "That user is not an eligible assignee (admin, attorney or staff)" {
		t.Errorf("assigneeRefusal(blank) = %q", got)
	}
}

func TestWaitingErrorClassification(t *testing.T) {
	if isWaiting(unprocessable("some failure", nil)) {
		t.Error("an unprocessable failure is classified as waiting")
	}
	w := undatedMilestoneWait("petition_filed")
	if !isWaiting(w) {
		t.Error("undatedMilestoneWait is not classified as waiting")
	}
	if got := w.Error(); got != `milestone "petition_filed" has no date yet` {
		t.Errorf("undatedMilestoneWait message = %q", got)
	}
	// A wrapped waiting error is still waiting.
	if !isWaiting(fmt.Errorf("applying: %w", w)) {
		t.Error("a wrapped waiting error lost its waiting classification")
	}
}

func TestRunnableWaitingStepOffersRetry(t *testing.T) {
	str := func(s string) *string { return &s }
	cases := []struct {
		name string
		st   AppliedStep
		want string
	}{
		{"waiting task step", AppliedStep{Kind: "task", Status: "open", ErrorMessage: "matter has no responsible attorney"}, "Retry"},
		{"waiting deadline step", AppliedStep{Kind: "deadline", Status: "open", ErrorMessage: `milestone "x" has no date yet`}, "Retry"},
		{"failed step", AppliedStep{Kind: "task", Status: "failed", ErrorMessage: "boom"}, "Retry"},
		{"materialized task step", AppliedStep{Kind: "task", Status: "open", TaskID: str("t1")}, ""},
		{"materialized deadline with note", AppliedStep{Kind: "deadline", Status: "open", ErrorMessage: "x", DeadlineID: str("d1")}, ""},
		{"message draft step with note", AppliedStep{Kind: "message", Status: "open", ErrorMessage: "x", MessageDraftID: str("m1")}, ""},
		{"open document step generates", AppliedStep{Kind: "document", Status: "open"}, "Generate"},
		{"document step with file", AppliedStep{Kind: "document", Status: "open", DocumentFileID: str("f1")}, ""},
		{"done step", AppliedStep{Kind: "task", Status: "done"}, ""},
		{"open step with no note", AppliedStep{Kind: "task", Status: "open"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.st.Runnable(); got != tc.want {
				t.Errorf("Runnable() = %q, want %q", got, tc.want)
			}
		})
	}
}

// fakeDirectory answers /api/v1/user-directory with the given rows, the way the core
// answers a firm caller: full rows, every user. The module filters by id itself.
func fakeDirectory(t *testing.T, users []dirUser) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/user-directory" {
			http.Error(w, `{"code":"not_found","message":"no"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": users, "page": map[string]any{"next_cursor": nil}})
	}))
}

func TestNormalizeAssignee(t *testing.T) {
	core := fakeDirectory(t, dirUsers())
	defer core.Close()
	s := New(Config{Core: core.URL, Token: runtimeToken()})
	ctxTok := runtimeToken()
	ctx := context.Background()

	t.Run("eligible named user is kept", func(t *testing.T) {
		id := "u-atty"
		rule, assignee, err := s.normalizeAssignee(ctx, ctxTok, "named_user", &id)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if rule != "named_user" || assignee == nil || *assignee != id {
			t.Fatalf("rule=%q assignee=%v", rule, assignee)
		}
	})
	t.Run("client assignee is refused", func(t *testing.T) {
		id := "u-client"
		_, _, err := s.normalizeAssignee(ctx, ctxTok, "named_user", &id)
		if err == nil || !strings.Contains(err.Error(), "not an eligible assignee") {
			t.Fatalf("err = %v, want an eligibility refusal", err)
		}
		if isWaiting(err) {
			t.Error("a template refusal is not a waiting error")
		}
	})
	t.Run("inactive attorney is refused", func(t *testing.T) {
		id := "u-inactive"
		_, _, err := s.normalizeAssignee(ctx, ctxTok, "named_user", &id)
		if err == nil || !strings.Contains(err.Error(), "not an eligible assignee") {
			t.Fatalf("err = %v, want an eligibility refusal", err)
		}
	})
	t.Run("unknown user is refused", func(t *testing.T) {
		id := "u-ghost"
		_, _, err := s.normalizeAssignee(ctx, ctxTok, "named_user", &id)
		if err == nil || !strings.Contains(err.Error(), "not an eligible assignee") {
			t.Fatalf("err = %v, want an eligibility refusal", err)
		}
	})
	t.Run("named_user with no assignee is refused", func(t *testing.T) {
		_, _, err := s.normalizeAssignee(ctx, ctxTok, "named_user", nil)
		if err == nil || err.Error() != namedAssigneeRequired {
			t.Fatalf("err = %v, want %q", err, namedAssigneeRequired)
		}
	})
	t.Run("unknown rule is refused", func(t *testing.T) {
		_, _, err := s.normalizeAssignee(ctx, ctxTok, "owner", nil)
		if err == nil || err.Error() != assigneeRuleRefusal {
			t.Fatalf("err = %v, want %q", err, assigneeRuleRefusal)
		}
	})
	t.Run("non-named rule drops any assignee", func(t *testing.T) {
		id := "u-client"
		rule, assignee, err := s.normalizeAssignee(ctx, ctxTok, "responsible_attorney", &id)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if rule != "responsible_attorney" || assignee != nil {
			t.Fatalf("rule=%q assignee=%v, want responsible_attorney and no assignee", rule, assignee)
		}
	})
}
