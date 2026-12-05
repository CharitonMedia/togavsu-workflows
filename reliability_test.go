package workflows

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateErrPreservesRunes(t *testing.T) {
	input := strings.Repeat("界", maxErrorMessageRunes+one)
	got := truncateErr(errors.New(input))
	if !utf8.ValidString(got) || utf8.RuneCountInString(got) != maxErrorMessageRunes {
		t.Fatalf("invalid rune truncation: %q", got)
	}
}
