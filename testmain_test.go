package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain points state, config, and Pi's directory at a throwaway folder, so
// a test that forgets t.Setenv can never write the user's real files. No test
// runs the user's atuin either.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "jumpmux-test-")
	if err != nil {
		panic(err)
	}
	for _, name := range []string{"XDG_STATE_HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "PI_CODING_AGENT_DIR"} {
		if err := os.Setenv(name, dir); err != nil {
			panic(err)
		}
	}
	atuinBinary = filepath.Join(dir, "no-atuin")
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
