package components

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindComponentBinaryNamedAfterComponent(t *testing.T) {
	imageRoot := t.TempDir()
	binaryPath := filepath.Join(imageRoot, "contract-events-processor")
	if err := os.WriteFile(binaryPath, []byte("binary"), 0755); err != nil {
		t.Fatalf("write component binary: %v", err)
	}

	if got := findComponentBinary(imageRoot, "contract-events-processor"); got != binaryPath {
		t.Fatalf("findComponentBinary() = %q, want %q", got, binaryPath)
	}
}

func TestFindComponentBinaryPrefersFlowctlConvention(t *testing.T) {
	imageRoot := t.TempDir()
	standardPath := filepath.Join(imageRoot, "component")
	if err := os.WriteFile(standardPath, []byte("binary"), 0755); err != nil {
		t.Fatalf("write component binary: %v", err)
	}
	if err := os.WriteFile(filepath.Join(imageRoot, "contract-events-processor"), []byte("named"), 0755); err != nil {
		t.Fatalf("write named component binary: %v", err)
	}

	if got := findComponentBinary(imageRoot, "contract-events-processor"); got != standardPath {
		t.Fatalf("findComponentBinary() = %q, want %q", got, standardPath)
	}
}
