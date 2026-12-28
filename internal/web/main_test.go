package web

import (
	"os"
	"testing"
)

// The library keeps the name of the present login and the pages read the
// state file of Claude Code. In a test, neither may be those of whoever runs
// the tests.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ccx-web-test")
	if err != nil {
		panic(err)
	}
	for _, name := range []string{"HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "CCTRACE_DATA_DIR"} {
		if err := os.Setenv(name, dir); err != nil {
			panic(err)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
