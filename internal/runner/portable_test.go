package runner

import (
	"testing"

	"github.com/withobsrvr/flowctl/internal/model"
	"github.com/withobsrvr/flowctl/internal/portable"
)

func TestRunPortableRecordsManagedRun(t *testing.T) {
	p := &model.Pipeline{
		APIVersion: "flowctl/v1",
		Kind:       "Pipeline",
		Metadata:   model.Metadata{Name: "portable-smoke"},
		Spec: model.Spec{
			Driver: portable.Driver,
			Sources: []model.Component{
				{ID: "source", Command: []string{"cat", "/dev/null"}},
			},
			Sinks: []model.Component{
				{ID: "sink", Command: []string{"cat"}},
			},
		},
	}
	r, err := NewPipelineRunner(p, Config{
		OrchestratorType: "process",
		ControlPlanePort: 0,
		NoPersistence:    true,
	})
	if err != nil {
		t.Fatalf("create runner: %v", err)
	}
	if err := r.RunPortable(); err != nil {
		t.Fatalf("run lightweight pipeline: %v", err)
	}
	if r.runID == "" {
		t.Fatal("expected managed run identity")
	}
}
