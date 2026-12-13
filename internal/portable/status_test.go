package portable

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStatusReaderWaitsForCompleteLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.ndjson")
	reader := &statusFile{componentID: "extract", path: path}
	var states []string
	observe := func(event Observation) {
		if event.Status != nil {
			states = append(states, event.Status.State)
		}
	}
	valid := `{"_schema":"nebu.status.v1","state":"working","lifecycle":"running","run_id":"run-1","component_id":"extract","ts":"2026-12-13T12:00:00Z","events_processed":42}`
	if err := os.WriteFile(path, []byte(valid[:len(valid)/2]), 0600); err != nil {
		t.Fatal(err)
	}
	if err := reader.pollStatus("run-1", observe); err != nil {
		t.Fatal(err)
	}
	if len(states) != 0 || reader.offset != 0 {
		t.Fatalf("partial line was emitted: %v, %d", states, reader.offset)
	}
	if err := os.WriteFile(path, []byte(valid+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := reader.pollStatus("run-1", observe); err != nil {
		t.Fatal(err)
	}
	if len(states) != 1 || states[0] != "working" {
		t.Fatalf("expected one valid status: %v", states)
	}
	if err := reader.pollStatus("run-1", observe); err != nil {
		t.Fatal(err)
	}
	if len(states) != 1 {
		t.Fatalf("status replayed unexpectedly: %v", states)
	}
}

func TestStatusReaderRejectsWrongIdentityAndInvalidStates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.ndjson")
	body := `{"_schema":"nebu.status.v1","state":"working","lifecycle":"running","run_id":"other","ts":"2026-12-13T12:00:00Z"}` + "\n" +
		`{"_schema":"nebu.status.v1","state":"error","lifecycle":"succeeded","run_id":"run-1","ts":"2026-12-13T12:00:00Z"}` + "\n" +
		`{"_schema":"nebu.status.v1","state":"done","lifecycle":"succeeded","run_id":"run-1","component_id":"other","ts":"2026-12-13T12:00:00Z"}` + "\n" +
		`{"_schema":"nebu.status.v1","state":"done","lifecycle":"succeeded","run_id":"run-1","component_id":"extract","ts":"2026-12-13T12:00:00Z","events_processed":9223372036854775808}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	reader := &statusFile{componentID: "extract", path: path}
	var found []Observation
	if err := reader.pollStatus("run-1", func(event Observation) { found = append(found, event) }); err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].Status.EventsProcessed == nil ||
		*found[0].Status.EventsProcessed != uint64(9223372036854775808) {
		t.Fatalf("wrong status filtering or precision: %#v", found)
	}
}

func TestStatusReaderIgnoresMissingFile(t *testing.T) {
	reader := &statusFile{componentID: "jq", path: filepath.Join(t.TempDir(), "missing.ndjson")}
	if err := reader.pollStatus("run-1", nil); err != nil {
		t.Fatal(err)
	}
}
