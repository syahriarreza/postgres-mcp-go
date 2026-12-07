package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

// The server binary under test, built at most once per test binary by
// buildBinary and removed by TestMain. Tests run the built binary rather than
// `go run`, so the process they start and stop is the server itself: killing
// `go run` would orphan the server child, notably on Windows.
var build struct {
	once sync.Once
	dir  string
	bin  string
	err  error
}

func TestMain(m *testing.M) {
	code := m.Run()
	if build.dir != "" {
		_ = os.RemoveAll(build.dir)
	}
	os.Exit(code)
}

// buildBinary returns the path of the server binary, compiling it on first
// use only, so a -short run never builds it.
func buildBinary(t *testing.T) string {
	t.Helper()
	build.once.Do(func() {
		if build.dir, build.err = os.MkdirTemp("", "postgres-mcp-go-test-"); build.err != nil {
			return
		}
		build.bin = filepath.Join(build.dir, "postgres-mcp-go")
		if runtime.GOOS == "windows" {
			build.bin += ".exe"
		}
		out, err := exec.Command("go", "build", "-o", build.bin, ".").CombinedOutput()
		if err != nil {
			build.err = fmt.Errorf("go build: %w\n%s", err, out)
		}
	})
	if build.err != nil {
		t.Fatal(build.err)
	}
	return build.bin
}
