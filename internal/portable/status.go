package portable

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// Observation reports process lifecycle separately from optional nebu status.
// An uninstrumented executable still emits started and exited observations.
type Observation struct {
	ComponentID string
	Kind        string // started, status, exited
	PID         int
	Status      *NebuStatus
	Err         error
}

// Observer must be safe to invoke from the polling and process goroutines.
type Observer func(Observation)

// NebuStatus is a deliberately narrow decoder for nebu.status.v1.
// Unknown fields, including free-form message text, are never persisted.
type NebuStatus struct {
	Schema          string  `json:"_schema"`
	State           string  `json:"state"`
	Lifecycle       string  `json:"lifecycle"`
	RunID           string  `json:"run_id"`
	ComponentID     string  `json:"component_id"`
	Timestamp       string  `json:"ts"`
	CurrentLedger   *uint64 `json:"current_ledger,omitempty"`
	TargetLedger    *uint64 `json:"target_ledger,omitempty"`
	LedgerLag       *uint64 `json:"ledger_lag,omitempty"`
	EventsProcessed *uint64 `json:"events_processed,omitempty"`
}

type statusFile struct {
	componentID string
	path        string
	offset      int64
}

// pollStatus consumes complete NDJSON lines only, including when writers
// split a line across multiple writes. It never interprets partial lines.
// Invalid or foreign records are ignored and never passed to the observer.
func (f *statusFile) pollStatus(runID string, observe Observer) error {
	file, err := os.Open(f.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil // a generic executable may not emit status
		}
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() < f.offset {
		f.offset = 0 // a processor reopened the status file with truncation
	}
	const block = 64 * 1024
	buffer := make([]byte, block)
	for {
		n, readErr := file.ReadAt(buffer, f.offset)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}
		if n == 0 {
			return nil
		}
		last := bytes.LastIndexByte(buffer[:n], '\n')
		if last < 0 {
			if n == block {
				return fmt.Errorf("status record exceeds %d bytes for %s", block, f.componentID)
			}
			return nil // wait for the writer to terminate this line
		}
		for _, line := range bytes.Split(buffer[:last], []byte{'\n'}) {
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			var status NebuStatus
			if err := json.Unmarshal(line, &status); err != nil {
				continue
			}
			if !validStatus(status, runID, f.componentID) {
				continue
			}
			if observe != nil {
				copy := status
				observe(Observation{ComponentID: f.componentID, Kind: "status", Status: &copy})
			}
		}
		f.offset += int64(last + 1)
		if n < block {
			return nil
		}
	}
}

func validStatus(s NebuStatus, runID, componentID string) bool {
	if s.Schema != "nebu.status.v1" || s.RunID != runID {
		return false
	}
	if s.ComponentID != "" && s.ComponentID != componentID {
		return false
	}
	if _, err := time.Parse(time.RFC3339, s.Timestamp); err != nil {
		return false
	}
	switch s.State {
	case "working":
		return s.Lifecycle == "running"
	case "blocked":
		return s.Lifecycle == "running"
	case "done":
		return s.Lifecycle == "succeeded"
	case "idle":
		return s.Lifecycle == "cancelled"
	case "error":
		return s.Lifecycle == "failed"
	default:
		return false
	}
}
