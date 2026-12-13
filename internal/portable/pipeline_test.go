package portable

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/withobsrvr/flowctl/internal/model"
)

func pipeline(source, transform, sink model.Component) *model.Pipeline {
	return &model.Pipeline{Spec: model.Spec{
		Driver:     Driver,
		Sources:    []model.Component{source},
		Processors: []model.Component{transform},
		Sinks:      []model.Component{sink},
	}}
}

func TestStagesRejectUnsupportedLayouts(t *testing.T) {
	good := pipeline(
		model.Component{ID: "source", Command: []string{"cat"}},
		model.Component{ID: "filter", Command: []string{"cat"}},
		model.Component{ID: "sink", Command: []string{"cat"}},
	)
	if _, err := Stages(good); err != nil {
		t.Fatalf("valid pipeline: %v", err)
	}
	cases := []struct {
		name   string
		change func(*model.Pipeline)
	}{
		{"no source", func(p *model.Pipeline) { p.Spec.Sources = nil }},
		{"two sinks", func(p *model.Pipeline) { p.Spec.Sinks = append(p.Spec.Sinks, p.Spec.Sinks[0]) }},
		{"missing command", func(p *model.Pipeline) { p.Spec.Processors[0].Command = nil }},
		{"image", func(p *model.Pipeline) { p.Spec.Processors[0].Image = "image:latest" }},
		{"duplicate id", func(p *model.Pipeline) { p.Spec.Processors[0].ID = "source" }},
		{"nested pipeline", func(p *model.Pipeline) {
			p.Spec.Pipelines = []model.Component{{ID: "nested"}}
		}},
		{"DAG", func(p *model.Pipeline) { p.Spec.Processors[0].DependsOn = []string{"source"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := pipeline(good.Spec.Sources[0], good.Spec.Processors[0], good.Spec.Sinks[0])
			tc.change(p)
			if _, err := Stages(p); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestRunPipeAndFilter(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "in.ndjson")
	output := filepath.Join(dir, "out.ndjson")
	original := "{\"_schema\":\"example.v1\",\"asset\":\"USDC\"}\n{\"_schema\":\"example.v1\",\"asset\":\"XLM\"}\n"
	if err := os.WriteFile(input, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	p := pipeline(
		model.Component{ID: "source", Command: []string{"cat", input}},
		model.Component{ID: "transform", Command: []string{"cat"}},
		model.Component{ID: "sink", Command: []string{"tee", output}},
	)
	if err := Run(context.Background(), p); err != nil {
		t.Fatalf("run failed: %v", err)
	}
	b, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != original {
		t.Fatalf("output mismatch: %q", b)
	}
}

func TestRunFailsOnComponentError(t *testing.T) {
	p := pipeline(
		model.Component{ID: "source", Command: []string{"true"}},
		model.Component{ID: "transform", Command: []string{"false"}},
		model.Component{ID: "sink", Command: []string{"cat"}},
	)
	err := Run(context.Background(), p)
	if err == nil || !strings.Contains(err.Error(), "transform") {
		t.Fatalf("expected component failure, got %v", err)
	}
}

func TestRunWithJQFilter(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq executable is not installed")
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "input.ndjson")
	output := filepath.Join(dir, "output.ndjson")
	records := "{\"asset\":\"USDC\",\"amount\":\"12500000000000000001\"}\n{\"asset\":\"XLM\",\"amount\":\"10000000\"}\n"
	if err := os.WriteFile(input, []byte(records), 0600); err != nil {
		t.Fatal(err)
	}
	p := pipeline(
		model.Component{ID: "source", Command: []string{"cat", input}},
		model.Component{ID: "jq", Command: []string{"jq", "-c", `select(.asset == "USDC")`}},
		model.Component{ID: "sink", Command: []string{"tee", output}},
	)
	if err := RunWithIdentity(context.Background(), p, "test-run-123"); err != nil {
		t.Fatalf("jq pipeline failed: %v", err)
	}
	actual, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\"asset\":\"USDC\",\"amount\":\"12500000000000000001\"}\n"
	if string(actual) != want {
		t.Fatalf("unexpected jq output:\n got: %s\nwant: %s", actual, want)
	}
}

func TestRunObservedCapturesStatusWithoutChangingDataPipe(t *testing.T) {
	dir := t.TempDir()
	output := filepath.Join(dir, "output.ndjson")
	record := `{"_schema":"nebu.status.v1","state":"done","lifecycle":"succeeded","run_id":"observability-test","component_id":"source","ts":"2026-12-13T14:00:00Z","events_processed":1}`
	sourceScript := "printf '%s\\n' '" + record + "' > \"$NEBU_STATUS_FILE\"; printf '%s\\n' '{\"asset\":\"USDC\"}'"
	p := &model.Pipeline{Spec: model.Spec{
		Driver:  Driver,
		Sources: []model.Component{{ID: "source", Command: []string{"sh", "-c", sourceScript}}},
		Sinks:   []model.Component{{ID: "sink", Command: []string{"tee", output}}},
	}}
	var mu sync.Mutex
	var observations []Observation
	err := RunObserved(context.Background(), p, "observability-test", func(o Observation) {
		mu.Lock()
		defer mu.Unlock()
		observations = append(observations, o)
	})
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "{\"asset\":\"USDC\"}\n" {
		t.Fatalf("status polluted stdout data: %q", b)
	}
	var foundStart, foundStatus, foundExit bool
	for _, o := range observations {
		if o.ComponentID != "source" {
			continue
		}
		switch o.Kind {
		case "started":
			foundStart = true
		case "status":
			foundStatus = o.Status != nil && o.Status.State == "done"
		case "exited":
			foundExit = o.Err == nil
		}
	}
	if !foundStart || !foundStatus || !foundExit {
		t.Fatalf("missing process or status observations: %+v", observations)
	}
}
