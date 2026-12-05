package workflows

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

func TestEventsVerifyTimestampedHeadersBeforeProcessing(t *testing.T) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	secret := hex.EncodeToString(key)
	now := time.Now().UTC().Truncate(time.Second)
	const body = `{}` // Valid signatures reach envelope validation, without a database.
	for _, tc := range []struct {
		name   string
		signed time.Time
		change func(http.Header)
		body   string
		skew   int
		want   int
	}{
		{name: "current", signed: now, body: body, want: http.StatusUnprocessableEntity},
		{name: "expired", signed: now.Add(-301 * time.Second), body: body, want: http.StatusUnauthorized},
		{name: "future", signed: now.Add(301 * time.Second), body: body, want: http.StatusUnauthorized},
		{name: "oversized skew accepts current", signed: now, body: body, skew: 301, want: http.StatusUnprocessableEntity},
		{name: "oversized skew rejects expired", signed: now.Add(-301 * time.Second), body: body, skew: 600, want: http.StatusUnauthorized},
		{name: "oversized skew rejects future", signed: now.Add(301 * time.Second), body: body, skew: 600, want: http.StatusUnauthorized},
		{name: "maximum integer skew", signed: now, body: body, skew: int(^uint(0) >> 1), want: http.StatusUnprocessableEntity},
		{name: "shorter skew accepts boundary", signed: now.Add(-30 * time.Second), body: body, skew: 30, want: http.StatusUnprocessableEntity},
		{name: "shorter skew rejects expired", signed: now.Add(-31 * time.Second), body: body, skew: 30, want: http.StatusUnauthorized},
		{name: "shorter skew rejects future", signed: now.Add(31 * time.Second), body: body, skew: 30, want: http.StatusUnauthorized},
		{name: "changed body", signed: now, body: `{"id":"changed"}`, want: http.StatusUnauthorized},
		{name: "missing signature", signed: now, body: body, want: http.StatusUnauthorized, change: func(h http.Header) {
			h.Del(modulekit.SignatureHeader)
		}},
		{name: "empty timestamp", signed: now, body: body, want: http.StatusUnauthorized, change: func(h http.Header) {
			h.Set(modulekit.TimestampHeader, "")
		}},
		{name: "mismatched timestamp", signed: now, body: body, want: http.StatusUnauthorized, change: func(h http.Header) {
			h.Set(modulekit.TimestampHeader, strconv.FormatInt(now.Add(time.Second).Unix(), 10))
		}},
		{name: "refreshed expired timestamp", signed: now.Add(-301 * time.Second), body: body, want: http.StatusUnauthorized, change: func(h http.Header) {
			old := strconv.FormatInt(now.Add(-301*time.Second).Unix(), 10)
			current := strconv.FormatInt(now.Unix(), 10)
			h.Set(modulekit.SignatureHeader, strings.Replace(h.Get(modulekit.SignatureHeader), old, current, 1))
			h.Set(modulekit.TimestampHeader, current)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New(Config{WebhookSecret: secret, SkewSeconds: tc.skew, Now: func() time.Time { return now }})
			r := httptest.NewRequest(http.MethodPost, "/events", strings.NewReader(tc.body))
			r.Header = modulekit.SignWebhookHeaders(secret, tc.signed, []byte(body))
			if tc.change != nil {
				tc.change(r.Header)
			}
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status=%d want=%d", w.Code, tc.want)
			}
		})
	}
}
