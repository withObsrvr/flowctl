package portable

import (
	"errors"
	"math"
	"path/filepath"
	"testing"

	"github.com/withobsrvr/flowctl/internal/model"
	bolt "go.etcd.io/bbolt"
)

func checkpointPipeline(t *testing.T) *model.Pipeline {
	t.Helper()
	return &model.Pipeline{
		Metadata: model.Metadata{Name: "fixture", Namespace: "test"},
		Spec: model.Spec{Driver: Driver, Delivery: &model.DeliveryWindow{
			Stream: "testnet:fixture", From: 1, Through: 2,
			Checkpoint: &model.DeliveryCheckpoint{Path: filepath.Join(t.TempDir(), "checkpoint.db"), Revision: "test-v1"},
		}},
	}
}

func TestCheckpointReopen(t *testing.T) {
	p := checkpointPipeline(t)
	s, err := openCheckpoint(p)
	if err != nil {
		t.Fatal(err)
	}
	window := *p.Spec.Delivery
	if err := s.commit(window, "attempt-1"); err != nil {
		t.Fatal(err)
	}
	s.close()
	window.Through = 6
	p.Spec.Delivery = &window
	s, err = openCheckpoint(p)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	got, work := s.resume(window)
	if !work || got.From != 3 || got.Through != 6 || s.record.RunID != "attempt-1" {
		t.Fatalf("resume: %+v %v", got, work)
	}
	ahead := got
	ahead.From++
	if err := s.commit(ahead, "gap"); !errors.Is(err, ErrCheckpoint) {
		t.Fatalf("gap error = %v", err)
	}
	if err := s.commit(got, "attempt-2"); err != nil {
		t.Fatal(err)
	}
	if _, work := s.resume(window); work {
		t.Fatal("already-complete window was scheduled")
	}
	s.record.Through = math.MaxUint64
	window.Through = math.MaxUint64
	if _, work := s.resume(window); work {
		t.Fatal("maximum position wrapped")
	}
}

func TestCheckpointIdentityAndLock(t *testing.T) {
	p := checkpointPipeline(t)
	s, err := openCheckpoint(p)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := openCheckpoint(p); !errors.Is(err, bolt.ErrTimeout) {
		if other != nil {
			other.close()
		}
		t.Fatalf("concurrent open error = %v", err)
	}
	s.close()
	for name, change := range map[string]func(*model.Pipeline){
		"stream":   func(p *model.Pipeline) { p.Spec.Delivery.Stream = "pubnet:fixture" },
		"revision": func(p *model.Pipeline) { p.Spec.Delivery.Checkpoint.Revision = "test-v2" },
		"initial":  func(p *model.Pipeline) { p.Spec.Delivery.From = 2 },
		"pipeline": func(p *model.Pipeline) { p.Metadata.Name = "other" },
	} {
		t.Run(name, func(t *testing.T) {
			other := *p
			window := *p.Spec.Delivery
			cfg := *window.Checkpoint
			window.Checkpoint = &cfg
			other.Spec.Delivery = &window
			change(&other)
			if reopened, err := openCheckpoint(&other); !errors.Is(err, ErrCheckpoint) {
				if reopened != nil {
					reopened.close()
				}
				t.Fatalf("invalid identity error = %v", err)
			}
		})
	}
}

func TestCheckpointRejectsOtherDatabase(t *testing.T) {
	p := checkpointPipeline(t)
	db, err := bolt.Open(p.Spec.Delivery.Checkpoint.Path, 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error { _, err := tx.CreateBucket([]byte("pipeline_runs")); return err }); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err := openCheckpoint(p); !errors.Is(err, ErrCheckpoint) {
		if s != nil {
			s.close()
		}
		t.Fatalf("foreign store error = %v", err)
	}
}
