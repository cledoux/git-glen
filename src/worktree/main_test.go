package worktree

import (
	"os"
	"testing"
)

// TestMain isolates the package tests from the developer's global Git config
// and template directory so that defaults such as glen.defaultLayout and
// init.templateDir are deterministic. Individual tests may still point
// GIT_CONFIG_GLOBAL or GIT_TEMPLATE_DIR at a fixture with t.Setenv.
func TestMain(m *testing.M) {
	if err := os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull); err != nil {
		panic(err)
	}
	if err := os.Unsetenv("GIT_TEMPLATE_DIR"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}
