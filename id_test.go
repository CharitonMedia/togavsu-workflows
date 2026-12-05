package workflows

import (
	"regexp"
	"testing"
)

func TestNewIDIsRandomVersionFourUUID(t *testing.T) {
	pattern := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	seen := make(map[string]bool)
	for i := 0; i < 100; i++ {
		id := newID()
		if !pattern.MatchString(id) || seen[id] {
			t.Fatalf("invalid or repeated UUID: %s", id)
		}
		seen[id] = true
	}
}
