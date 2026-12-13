package test

import (
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestPortableDeliveryRecoveryCLI(t *testing.T) {
	if testing.Short() || runtime.GOOS != "linux" {
		t.Skip("Linux subprocess group and SQLite integration")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("Python 3 (standard library SQLite) required")
	}
	root := findRepoRoot(t)
	bin := filepath.Join(t.TempDir(), "flowctl")
	buildGoBinary(t, root, bin, ".")
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	harness := filepath.Join(root, "test", "testdata", "portable_recovery", "check_interruptions.py")
	out, err := exec.CommandContext(ctx, python, harness, bin).CombinedOutput()
	if err != nil {
		t.Fatalf("portable delivery recovery: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
