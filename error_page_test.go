package workflows

import (
	"bytes"
	"strings"
	"testing"
)

// The page a refused form gets when it has no page to go back to draws, as Not found
// and with a message.
func TestErrorPageDraws(t *testing.T) {
	for _, nf := range []bool{true, false} {
		var buf bytes.Buffer
		err := pages.ExecuteTemplate(&buf, "error", struct {
			NotFound bool
			Body     map[string]any
		}{nf, map[string]any{"message": "synthetic refusal"}})
		if err != nil || strings.Contains(buf.String(), "synthetic refusal") == nf {
			t.Fatalf("%v: %v\n%s", nf, err, buf.String())
		}
	}
}
