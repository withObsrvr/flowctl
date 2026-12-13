package runner

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/withobsrvr/flowctl/internal/model"
	"github.com/withobsrvr/flowctl/internal/portable"
	"github.com/withobsrvr/flowctl/internal/storage"
	flowctlpb "github.com/withobsrvr/flowctl/proto"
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
	dbPath := filepath.Join(t.TempDir(), "portable.db")
	r, err := NewPipelineRunner(p, Config{
		OrchestratorType: "process",
		ControlPlanePort: 0,
		DBPath:           dbPath,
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
	db := storage.NewBoltDBStorage(&storage.BoltOptions{Path: dbPath})
	if err := db.Open(); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	run, err := db.GetPipelineRun(context.Background(), r.runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Run.GetStatus() != flowctlpb.RunStatus_RUN_STATUS_COMPLETED {
		t.Fatalf("expected persisted completed run, got %v", run.Run.GetStatus())
	}
	if len(run.Run.GetMetrics().GetComponentMetrics()) != 0 {
		t.Fatalf("unreported stage counts must remain absent: %#v", run.Run.GetMetrics().GetComponentMetrics())
	}
}

func TestRunPortablePersistsNebuStageProgress(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "status.db")
	sourceScript := `printf '{"_schema":"nebu.status.v1","state":"done","lifecycle":"succeeded","run_id":"%s","component_id":"source","ts":"2026-12-13T15:00:00Z","events_processed":7}\n' "$FLOWCTL_RUN_ID" > "$NEBU_STATUS_FILE"; printf '{"value":1}\n'`
	p := &model.Pipeline{
		APIVersion: "flowctl/v1",
		Kind:       "Pipeline",
		Metadata:   model.Metadata{Name: "portable-progress"},
		Spec: model.Spec{
			Driver: portable.Driver,
			Sources: []model.Component{
				{ID: "source", Command: []string{"sh", "-c", sourceScript}},
			},
			Sinks: []model.Component{
				{ID: "sink", Command: []string{"cat"}},
			},
		},
	}
	r, err := NewPipelineRunner(p, Config{
		OrchestratorType: "process",
		ControlPlanePort: 0,
		DBPath:           dbPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.RunPortable(); err != nil {
		t.Fatal(err)
	}
	db := storage.NewBoltDBStorage(&storage.BoltOptions{Path: dbPath})
	if err := db.Open(); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	run, err := db.GetPipelineRun(context.Background(), r.runID)
	if err != nil {
		t.Fatal(err)
	}
	metrics := run.Run.GetMetrics().GetComponentMetrics()
	sourceMetrics := metrics["source"]
	if sourceMetrics == nil || sourceMetrics.GetEventsIn() != 7 {
		t.Fatalf("missing persisted nebu count: %#v", metrics)
	}
	if _, ok := metrics["sink"]; ok {
		t.Fatal("uninstrumented sink must not fabricate progress")
	}
	info, err := db.GetService(context.Background(), r.runID + "/source")
	if err != nil {
		t.Fatal(err)
	}
	if info.Status.GetMetrics()["events_processed"] != "7" {
		t.Fatalf("missing status heartbeat: %#v", info.Status.GetMetrics())
	}
}
