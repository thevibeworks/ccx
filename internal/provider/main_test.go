package provider

import (
	"os"
	"testing"
)

// NewMulti opens the session cache under the data directory and prunes it.
// In a test that must not be the one of whoever runs the tests.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ccx-provider-test")
	if err != nil {
		panic(err)
	}
	for _, name := range []string{"XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_CONFIG_HOME"} {
		if err := os.Setenv(name, dir); err != nil {
			panic(err)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
