package acceptance

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

func TestUnusedDeadlineAndCalendarEventsNeedNoCoreRead(t *testing.T) {
	var reads atomic.Int32
	k := installedWithTransport(t, transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == "GET" && (strings.HasPrefix(r.URL.Path, "/api/v1/deadlines/") || strings.HasPrefix(r.URL.Path, "/api/v1/calendar-events/")) {
			reads.Add(1)
		}
		return http.DefaultTransport.RoundTrip(r)
	}))
	w := k.world()
	tm := k.createTemplate(coretest.Admin, "Inactive triggers")
	for _, action := range []string{"deadline.updated", "calendar_event.created"} {
		k.addTrigger(coretest.Admin, tm.ID, map[string]any{"event_action": action, "mode": "apply_workflow", "active": false})
		payload := eventPayload("unused-"+action, action, "unreferenced-record", w.Matter)
		for i := 0; i < 2; i++ {
			if status := k.postEvent(payload); status != http.StatusOK {
				t.Fatalf("%s status=%d", action, status)
			}
		}
		if n := k.moduleCount(`SELECT count(*) FROM received_events WHERE event_id=$1 AND status='handled' AND attempts=1`, "unused-"+action); n != 1 {
			t.Fatalf("%s not handled once", action)
		}
	}
	if reads.Load() != 0 || k.moduleCount(`SELECT count(*) FROM runs`) != 0 {
		t.Fatalf("unused events read core %d times or created run noise", reads.Load())
	}
}

func TestRunsLimitUsesModuleSetting(t *testing.T) {
	k := installed(t)
	k.setModuleSetting("runs_page_limit", "5")
	for i := 0; i < 12; i++ {
		if _, err := k.ModuleDB("workflows").Exec(`INSERT INTO runs(id,matter_id,result,started_at,finished_at) VALUES ($1,$2,'failed',$3,$3)`, fmt.Sprintf("bounded-run-%d", i), k.Open, time.Now().Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		limit string
		want  int
	}{{"", 5}, {"1000000", 5}, {"5", 5}, {"2", 2}, {"-1", 5}, {"invalid", 5}, {"999999999999999999999999999999", 5}} {
		r := k.want(k.do(coretest.Staff, "GET", "/api/runs?limit="+tc.limit, "", nil), http.StatusOK)
		var out listResp[map[string]any]
		k.decode(r, &out)
		if len(out.Data) != tc.want {
			t.Fatalf("limit=%q got=%d want=%d", tc.limit, len(out.Data), tc.want)
		}
	}
}

func TestTasksViewRemainsPublished(t *testing.T) {
	f, held := installable(t)
	for _, h := range held {
		if strings.Contains(h.String(), "data.views") {
			t.Fatal("published tasks view held back")
		}
	}
	pkg, _, err := modulekit.Check(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkg.Manifest.Data.Views) != 1 || pkg.Manifest.Data.Views[0].Name != "tasks" {
		t.Fatalf("published view missing: %+v", pkg.Manifest.Data.Views)
	}
	k := installed(t)
	if n := k.moduleCount(`SELECT count(*) FROM information_schema.views WHERE table_schema=current_schema() AND table_name='tasks'`); n != 1 {
		t.Fatal("tasks view not installed")
	}
}

// The firm profile read uses the composed core; the module's background read of the
// task's matter answers not_found, so reminder suppression after a read failure is real.
func TestReminderReadFailureWaitsForTaskChangeAcrossSchedulerRestarts(t *testing.T) {
	var unreadable string
	var reads atomic.Int32
	var settingsCalls int
	var cancel context.CancelFunc
	k := installedWithTransport(t, transportFunc(func(r *http.Request) (*http.Response, error) {
		if unreadable != "" && r.Method == "GET" && r.URL.Path == "/api/v1/matters/"+unreadable && r.Header.Get("X-Togavsu-Context-Token") == "" {
			reads.Add(1)
			return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{"code":"not_found","detail":"Not found."}`)), Request: r}, nil
		}
		resp, err := http.DefaultTransport.RoundTrip(r)
		if cancel != nil && r.Method == "GET" && r.URL.Path == "/api/v1/modules/workflows/settings" {
			settingsCalls++
			if settingsCalls == 2 { // window setting, then cadence setting after the poll
				cancel()
			}
		}
		return resp, err
	}))
	matter, _ := k.Matter("Estate of Quist", "", nil)
	task := k.createTask(coretest.Attorney, matter, "Sample reminder", k.Attorney.ID, "2026-03-02")
	unreadable = matter
	poll := func() {
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		cancel, settingsCalls = stop, 0
		k.server.RunReminders(ctx)
		cancel = nil
	}
	for i := 0; i < 3; i++ {
		poll() // restart the schedule each time; failure state must be durable
	}
	if reads.Load() != 1 {
		t.Fatalf("unchanged unreadable task read %d times", reads.Load())
	}
	if n := k.moduleCount(`SELECT count(*) FROM firm_tasks WHERE id=$1 AND reminder_failed_version=updated_at AND reminder_error<>'' AND reminded_at IS NULL`, task.ID); n != 1 {
		t.Fatal("reminder read failure was not recorded against the task revision")
	}
	for _, status := range []string{"done", "open"} {
		k.want(k.do(coretest.Attorney, "PATCH", "/api/tasks/"+task.ID, matter, map[string]string{"status": status}), http.StatusOK)
	}
	poll()
	poll()
	if reads.Load() != 2 {
		t.Fatalf("changed task should retry exactly once: reads=%d", reads.Load())
	}
	if n := strings.Count(k.logs.String(), "task reminders unresolved; retrying"); n != 2 {
		t.Fatalf("expected one failure log per task revision, got %d", n)
	}
}

func TestReminderMatterLookupRetriesTransientFailures(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var matter string
			var reads, notifications, settingsCalls int
			var cancel context.CancelFunc
			k := installedWithTransport(t, transportFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method == "GET" && r.URL.Path == "/api/v1/matters/"+matter && r.Header.Get("X-Togavsu-Context-Token") == "" {
					reads++
					if reads == 1 {
						return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"code":"lookup_failed"}`))}, nil
					}
				}
				if r.Method == "POST" && r.URL.Path == "/api/v1/notifications" {
					notifications++
					return &http.Response{StatusCode: http.StatusCreated, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
				}
				resp, err := http.DefaultTransport.RoundTrip(r)
				if cancel != nil && r.Method == "GET" && r.URL.Path == "/api/v1/modules/workflows/settings" {
					settingsCalls++
					if settingsCalls == 2 { // window setting, then cadence setting after one poll
						cancel()
					}
				}
				return resp, err
			}))
			matter = k.Open
			task := k.createTask(coretest.Attorney, matter, "Review Sample matter", k.Attorney.ID, "2026-03-02")
			poll := func() {
				ctx, stop := context.WithCancel(context.Background())
				defer stop()
				cancel, settingsCalls = stop, 0
				k.server.RunReminders(ctx)
				cancel = nil
			}
			poll()
			if reads != 1 || notifications != 0 {
				t.Fatalf("failed lookup: reads=%d notifications=%d", reads, notifications)
			}
			if !strings.Contains(k.logs.String(), "task reminders unresolved; retrying") {
				t.Fatal("matter lookup failure was not logged")
			}
			if n := k.moduleCount(`SELECT count(*) FROM firm_tasks WHERE id=$1 AND reminded_at IS NULL`, task.ID); n != 1 {
				t.Fatal("failed lookup marked reminder sent")
			}
			if status == http.StatusForbidden {
				if n := k.moduleCount(`SELECT count(*) FROM firm_tasks WHERE id=$1 AND reminder_failed_version=updated_at AND reminder_error<>''`, task.ID); n != 1 {
					t.Fatal("403 did not record failed task revision")
				}
				poll()
				poll()
				if reads != 1 || notifications != 0 {
					t.Fatalf("unchanged forbidden task retried: reads=%d notifications=%d", reads, notifications)
				}
				for _, state := range []string{"done", "open"} {
					k.want(k.do(coretest.Attorney, "PATCH", "/api/tasks/"+task.ID, matter, map[string]string{"status": state}), http.StatusOK)
				}
			} else if n := k.moduleCount(`SELECT count(*) FROM firm_tasks WHERE id=$1 AND reminder_failed_version IS NULL AND reminder_error=''`, task.ID); n != 1 {
				t.Fatal("transient lookup failure suppressed the task revision")
			}
			poll()
			if reads != 2 || notifications != 1 {
				t.Fatalf("recovered lookup: reads=%d notifications=%d", reads, notifications)
			}
			if n := k.moduleCount(`SELECT count(*) FROM firm_tasks WHERE id=$1 AND reminded_at IS NOT NULL AND reminder_failed_version IS NULL AND reminder_error=''`, task.ID); n != 1 {
				t.Fatal("successful retry did not mark reminder sent and clear failure state")
			}
			poll()
			if reads != 2 || notifications != 1 {
				t.Fatalf("reminder sent again: reads=%d notifications=%d", reads, notifications)
			}
		})
	}
}
