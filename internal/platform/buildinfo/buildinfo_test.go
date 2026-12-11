package buildinfo

import (
	"strings"
	"testing"
)

func TestStringIncludesBuildMetadata(t *testing.T) {
	t.Parallel()

	got := String()
	for _, want := range []string{"version " + Version, "commit " + Commit, "go"} {
		if !strings.Contains(got, want) {
			t.Errorf("String() = %q, want it to contain %q", got, want)
		}
	}
}
