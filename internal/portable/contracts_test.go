package portable

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const originDescription = `{"name":"origin","type":"origin","version":"0.8.0","description":"fixture origin","schema":{"id":"nebu.test.v1","output":{"type":"object"}},"future_field":true}`

func TestParsePortableDescription(t *testing.T) {
	d, err := parseDescription("src", "origin", []byte(originDescription))
	if err != nil || d.OutputSchema != "nebu.test.v1" || d.ID != "src" {
		t.Fatalf("description = %+v, err = %v", d, err)
	}
	for _, s := range []string{originDescription + "\n{}", "banner\n" + originDescription, `{"name":"x","type":"origin","version":"1"}`} {
		if _, err := parseDescription("src", "origin", []byte(s)); err == nil {
			t.Fatalf("accepted invalid envelope %q", s)
		}
	}
	if _, err := parseDescription("src", "sink", []byte(originDescription)); err == nil {
		t.Fatal("accepted incorrect role")
	}
}

func TestPortableSchemaEdge(t *testing.T) {
	if err := checkEdge("origin", []string{"one", "two"}, "filter", []string{"one"}); err == nil {
		t.Fatal("accepted an incompatible output in a multi-output stage")
	}
	if err := checkEdge("origin", []string{"one"}, "filter", []string{"one", "two"}); err != nil {
		t.Fatal(err)
	}
	if err := checkEdge("origin", []string{"one"}, "sink", nil); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverPortableExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses /bin/sh")
	}
	binary := filepath.Join(t.TempDir(), "origin")
	fixture := "#!/bin/sh\n[ \"$#\" -eq 1 ] && [ \"$1\" = --describe-json ] && [ -z \"$FLOWCTL_CONTRACT_TEST_VALUE\" ] || exit 1\nprintf '%s\\n' '" + originDescription + "'\n"
	if err := os.WriteFile(binary, []byte(fixture), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLOWCTL_CONTRACT_TEST_VALUE", "parent")
	stages := []Stage{
		{ID: "src", Command: []string{binary}, Args: []string{"--runtime-only"}, Env: map[string]string{"FLOWCTL_CONTRACT_TEST_VALUE": "component"}},
		{ID: "sink", Command: []string{"no-such-program"}, InputTypes: []string{"nebu.test.v1"}},
	}
	got, err := Discover(context.Background(), stages, []string{"src"})
	if err != nil || len(got) != 1 || got[0].OutputSchema != "nebu.test.v1" {
		t.Fatalf("discovery = %+v, err = %v", got, err)
	}
	stages[1].InputTypes = []string{"nebu.test.v2"}
	if _, err := Discover(context.Background(), stages, []string{"src"}); err == nil || !strings.Contains(err.Error(), "is not accepted") {
		t.Fatalf("schema mismatch: %v", err)
	}
	if _, err := Discover(context.Background(), stages, []string{"missing"}); err == nil {
		t.Fatal("accepted unknown probe stage")
	}
}

func TestDescriptionOutputBound(t *testing.T) {
	var w limitedDescription
	if n, err := w.Write(make([]byte, maxDescriptionBytes)); n != maxDescriptionBytes || err != nil {
		t.Fatalf("exact bound: %d %v", n, err)
	}
	if n, err := w.Write([]byte("x")); n != 0 || err == nil || !w.overflow {
		t.Fatalf("over bound: %d %v", n, err)
	}
}
