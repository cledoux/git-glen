package worktree

import (
	"os"
	"testing"
)

// TestMain isolates the package tests from the developer's global Git config so
// that defaults such as glen.defaultLayout are deterministic. Individual tests
// may still point GIT_CONFIG_GLOBAL at a fixture with t.Setenv.
func TestMain(m *testing.M) {
	if err := os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}
