package portable

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/withobsrvr/flowctl/internal/model"
	bolt "go.etcd.io/bbolt"
)

const checkpointVersion = 1

var (
	checkpointBucket = []byte("flowctl_stdio_delivery_checkpoint")
	checkpointKey    = []byte("record")
	ErrCheckpoint    = errors.New("bounded delivery checkpoint")
)

type checkpointIdentity struct {
	Namespace string `json:"namespace"`
	Pipeline  string `json:"pipeline"`
	Stream    string `json:"stream"`
	Revision  string `json:"revision"`
	Initial   uint64 `json:"initial"`
}

type checkpointRecord struct {
	Version  int                `json:"version"`
	Identity checkpointIdentity `json:"identity"`
	Through  uint64             `json:"through"` // zero means no confirmed window
	RunID    string             `json:"run_id,omitempty"`
}

type checkpointStore struct {
	db     *bolt.DB
	record checkpointRecord
}

// The database is private to one logical delivery stream. Bolt holds its
// exclusive writer lock across the whole attempt, not just the commit.
func openCheckpoint(p *model.Pipeline) (*checkpointStore, error) {
	d := p.Spec.Delivery
	db, err := bolt.Open(filepath.Clean(d.Checkpoint.Path), 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, fmt.Errorf("%w: open local store: %w", ErrCheckpoint, err)
	}
	s := &checkpointStore{db: db}
	want := checkpointIdentity{Namespace: p.Metadata.Namespace, Pipeline: p.Metadata.Name,
		Stream: d.Stream, Revision: d.Checkpoint.Revision, Initial: d.From}
	err = db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(checkpointBucket)
		if b == nil {
			if first, _ := tx.Cursor().First(); first != nil {
				return errors.New("refusing to use a database with a different purpose")
			}
			var err error
			b, err = tx.CreateBucket(checkpointBucket)
			if err != nil {
				return err
			}
			s.record = checkpointRecord{Version: checkpointVersion, Identity: want}
			return putCheckpoint(b, s.record)
		}
		if err := json.Unmarshal(b.Get(checkpointKey), &s.record); err != nil {
			return errors.New("unreadable record")
		}
		if s.record.Version != checkpointVersion {
			return fmt.Errorf("unsupported store version %d", s.record.Version)
		}
		if s.record.Identity != want {
			return errors.New("pipeline, stream, revision, or initial position does not match this store")
		}
		if (s.record.Through == 0) != (s.record.RunID == "") ||
			(s.record.Through != 0 && s.record.Through < want.Initial) {
			return errors.New("invalid committed position or run ID")
		}
		return nil
	})
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("%w: load: %w", ErrCheckpoint, err)
	}
	return s, nil
}

func putCheckpoint(b *bolt.Bucket, r checkpointRecord) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return b.Put(checkpointKey, data)
}

func (s *checkpointStore) close() { _ = s.db.Close() }

// resume never moves a prior position backward and never increments MaxUint64.
func (s *checkpointStore) resume(window model.DeliveryWindow) (model.DeliveryWindow, bool) {
	if s.record.Through >= window.Through {
		return window, false
	}
	if s.record.Through != 0 {
		window.From = s.record.Through + 1
	}
	return window, true
}

func (s *checkpointStore) commit(window model.DeliveryWindow, runID string) error {
	expected, work := s.resume(model.DeliveryWindow{From: s.record.Identity.Initial, Through: window.Through})
	if !work || window.From != expected.From || window.Through < window.From ||
		window.Stream != s.record.Identity.Stream || runID == "" {
		return fmt.Errorf("%w: refusing noncontiguous or inconsistent commit", ErrCheckpoint)
	}
	next := s.record
	next.Through = window.Through
	next.RunID = runID
	if err := s.db.Update(func(tx *bolt.Tx) error {
		return putCheckpoint(tx.Bucket(checkpointBucket), next)
	}); err != nil {
		return fmt.Errorf("%w: write confirmed window: %w", ErrCheckpoint, err)
	}
	s.record = next
	return nil
}
