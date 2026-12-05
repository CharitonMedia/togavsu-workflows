package workflows

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// settings reads the module's settings from the core
// (GET /api/v1/modules/workflows/settings).

func (s *Server) settings(ctx context.Context) (map[string]string, error) {
	var rows []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := s.call(ctx, http.MethodGet, "/api/v1/modules/"+ID+"/settings", "", nil, &rows); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, r := range rows {
		out[r.Key] = r.Value
	}
	return out, nil
}

func (s *Server) dayCal(ctx context.Context) (dayCalendar, error) {
	st, err := s.settings(ctx)
	if err != nil {
		return dayCalendar{}, err
	}
	return dayCalendar{
		Weekdays: parseWeekdays(st["business_weekdays"]),
		Holiday:  parseHolidays(st["federal_holidays"]),
	}, nil
}

func (s *Server) stringSetting(ctx context.Context, key string) (string, error) {
	st, err := s.settings(ctx)
	if err != nil {
		return "", err
	}
	v, ok := st[key]
	if !ok {
		return "", fmt.Errorf("workflows: setting %s is not set", key)
	}
	return v, nil
}

func (s *Server) intSetting(ctx context.Context, key string) (int, error) {
	v, err := s.stringSetting(ctx, key)
	if err != nil {
		return zero, err
	}
	return strconv.Atoi(v)
}

// firmLocation deliberately has no UTC fallback: an unusable firm profile must
// leave reminders unsent and retryable.
func (s *Server) firmLocation(ctx context.Context) (*time.Location, error) {
	var profile struct {
		TimeZone string `json:"time_zone"`
	}
	if err := s.call(ctx, http.MethodGet, "/api/v1/firm-profile", "", nil, &profile); err != nil {
		return nil, err
	}
	if profile.TimeZone == "" {
		return nil, fmt.Errorf("firm time zone is not set")
	}
	return time.LoadLocation(profile.TimeZone)
}

// RunReminders owns the module's schedule. The process cancels ctx on shutdown;
// failures are logged. Transient failures retry on the next poll; a task whose
// matter read returned 403 or 404 waits for that task to change before trying again.
func (s *Server) RunReminders(ctx context.Context) {
	// Bootstrap retry cadence from this setting's declared registry default, and
	// retain the last readable firm value if the core settings request fails.
	raw, err := packageFS.ReadFile("package/" + modulekit.ManifestFile)
	if err != nil {
		s.c.Log.Printf("workflows: reminder defaults: %v", err)
		return
	}
	manifest, err := modulekit.ParseManifest(raw)
	if err != nil {
		s.c.Log.Printf("workflows: reminder defaults: %v", err)
		return
	}
	var delay time.Duration
	for _, setting := range manifest.Settings {
		if setting.Key == "task_reminder_poll_seconds" {
			seconds, err := strconv.Atoi(setting.Default)
			if err == nil && seconds >= one {
				delay = time.Duration(seconds) * time.Duration(billion)
			}
		}
	}
	if delay <= zero {
		s.c.Log.Printf("workflows: reminder setting has no valid default")
		return
	}
	for ctx.Err() == nil {
		if err := s.remindDueTasks(ctx); err != nil {
			s.c.Log.Printf("workflows: task reminders unresolved; retrying: %v", err)
		}
		seconds, err := s.intSetting(ctx, "task_reminder_poll_seconds")
		if err != nil || seconds < one {
			s.c.Log.Printf("workflows: reminder schedule unavailable; retrying")
		} else {
			delay = time.Duration(seconds) * time.Duration(billion)
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
