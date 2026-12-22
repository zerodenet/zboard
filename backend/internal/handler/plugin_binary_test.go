package handler

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

// Share only the executable bytes. Each test still signs its own archive,
// installs it into a private directory and starts a real plugin process.
var nativeFixtureBuilds sync.Map

func nativeFixtureBinary(t testing.TB, name, ldflags string) []byte {
	t.Helper()
	key := struct{ name, ldflags string }{name, ldflags}
	build, _ := nativeFixtureBuilds.LoadOrStore(key, sync.OnceValues(func() ([]byte, error) {
		dir, err := os.MkdirTemp("", "zboard-plugin-build-*")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		binary := filepath.Join(dir, "plugin")
		cmd := exec.Command("go", "build", "-p", "1", "-ldflags", "-s -w "+ldflags, "-o", binary, "../plugins/testdata/"+name)
		if output, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("build %s plugin: %w %s", name, err, output)
		}
		return os.ReadFile(binary)
	}))
	payload, err := build.(func() ([]byte, error))()
	if err != nil {
		t.Fatal(err)
	}
	return payload
}
