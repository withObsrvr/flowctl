package storage

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/withobsrvr/flowctl/internal/utils/logger"
	flowctlpb "github.com/withobsrvr/flowctl/proto"
	bolt "go.etcd.io/bbolt"
	"go.uber.org/zap"
)

const (
	// DefaultBoltFilePath is the default path for the BoltDB file
	DefaultBoltFilePath = "flowctl-service-registry.db"

	// DefaultBoltTimeout is the default timeout for BoltDB operations
	DefaultBoltTimeout = 1 * time.Second
)

// DefaultBoltFileMode is the default file mode for the BoltDB file
var DefaultBoltFileMode = os.FileMode(0600)

// BucketName is the name of the bucket where service information is stored
var serviceBucket = []byte("services")

// pipelineRunBucket is the name of the bucket where pipeline run information is stored
var pipelineRunBucket = []byte("pipeline_runs")

// chunkRunBucket is the name of the bucket where historical chunk run information is stored.
var chunkRunBucket = []byte("chunk_runs")

var metadataBucket = []byte("schema_metadata")
var schemaVersionKey = []byte("format_version")
var pipelineRunEventBucket = []byte("pipeline_run_events")
var pipelineRunEventIndexBucket = []byte("pipeline_run_events_by_run")

// CurrentSchemaVersion is the on-disk BoltDB format version. Version 1
// represents the original unversioned layout; Open upgrades it atomically.
const CurrentSchemaVersion uint64 = 3

// BoltDBStorage implements the ServiceStorage interface using BoltDB
type BoltDBStorage struct {
	db      *bolt.DB
	path    string
	options *BoltOptions
}

// BoltOptions configures the BoltDB storage
type BoltOptions struct {
	// Path to the BoltDB file
	Path string
	// File mode for the BoltDB file
	FileMode os.FileMode
	// Timeout for BoltDB operations
	Timeout time.Duration
}

// NewBoltDBStorage creates a new BoltDBStorage with the given options
func NewBoltDBStorage(opts *BoltOptions) *BoltDBStorage {
	if opts == nil {
		opts = &BoltOptions{}
	}

	// Set default options if not provided
	if opts.Path == "" {
		opts.Path = DefaultBoltFilePath
	}
	if opts.FileMode == 0 {
		opts.FileMode = DefaultBoltFileMode
	}
	if opts.Timeout == 0 {
		opts.Timeout = DefaultBoltTimeout
	}

	return &BoltDBStorage{
		path:    opts.Path,
		options: opts,
	}
}

// Open initializes the BoltDB database
func (s *BoltDBStorage) Open() error {
	logger.Info("Opening BoltDB database", zap.String("path", s.path))

	// Make sure the directory exists
	if err := os.MkdirAll(filepath.Dir(s.path), 0755); err != nil {
		return fmt.Errorf("failed to create directory for database: %w", err)
	}

	// Open the database
	opts := &bolt.Options{Timeout: DefaultBoltTimeout}
	fileMode := DefaultBoltFileMode

	if s.options != nil {
		if s.options.Timeout > 0 {
			opts.Timeout = s.options.Timeout
		}
		if s.options.FileMode != 0 {
			fileMode = s.options.FileMode
		}
	}

	db, err := bolt.Open(s.path, fileMode, opts)
	if err != nil {
		return fmt.Errorf("failed to open BoltDB: %w", err)
	}
	s.db = db

	// Apply schema changes in a single transaction so an interrupted upgrade
	// cannot leave the store half migrated. Existing unversioned databases are
	// treated as version 0 and retain all existing records.
	err = s.db.Update(func(tx *bolt.Tx) error { return migrateBoltSchema(tx) })
	if err != nil {
		// Close the database if initialization fails
		s.db.Close()
		return fmt.Errorf("failed to initialize database: %w", err)
	}

	logger.Info("BoltDB database opened successfully")
	return nil
}

func migrateBoltSchema(tx *bolt.Tx) error {
	meta, err := tx.CreateBucketIfNotExists(metadataBucket)
	if err != nil {
		return fmt.Errorf("failed to create schema metadata bucket: %w", err)
	}
	var version uint64
	if raw := meta.Get(schemaVersionKey); raw != nil {
		if len(raw) != 8 {
			return fmt.Errorf("invalid BoltDB schema version encoding")
		}
		for _, b := range raw {
			version = version<<8 | uint64(b)
		}
	}
	if version > CurrentSchemaVersion {
		return fmt.Errorf("BoltDB schema version %d is newer than supported version %d", version, CurrentSchemaVersion)
	}
	for version < CurrentSchemaVersion {
		switch version {
		case 0:
			for _, name := range [][]byte{serviceBucket, pipelineRunBucket, chunkRunBucket} {
				if _, err := tx.CreateBucketIfNotExists(name); err != nil {
					return fmt.Errorf("failed to create bucket %q: %w", name, err)
				}
			}
			version = 1
		case 1:
			if _, err := tx.CreateBucketIfNotExists(pipelineRunEventBucket); err != nil {
				return fmt.Errorf("failed to create pipeline_run_events bucket: %w", err)
			}
			version = 2
		case 2:
			if _, err := tx.CreateBucketIfNotExists(pipelineRunEventIndexBucket); err != nil {
				return fmt.Errorf("failed to create pipeline_run_events_by_run bucket: %w", err)
			}
			if err := backfillPipelineRunEventIndex(tx); err != nil {
				return fmt.Errorf("failed to index existing pipeline run events: %w", err)
			}
			version = 3
		default:
			return fmt.Errorf("no migration from BoltDB schema version %d", version)
		}
		encoded := make([]byte, 8)
		binary.BigEndian.PutUint64(encoded, version)
		if err := meta.Put(schemaVersionKey, encoded); err != nil {
			return fmt.Errorf("failed to record BoltDB schema version: %w", err)
		}
	}
	return nil
}

func backfillPipelineRunEventIndex(tx *bolt.Tx) error {
	events := tx.Bucket(pipelineRunEventBucket)
	index := tx.Bucket(pipelineRunEventIndexBucket)
	if events == nil || index == nil {
		return fmt.Errorf("pipeline run event buckets are missing")
	}
	cursor := events.Cursor()
	for key, value := cursor.First(); key != nil; key, value = cursor.Next() {
		if len(key) != 8 {
			continue
		}
		var event PipelineRunEvent
		if err := json.Unmarshal(value, &event); err != nil {
			return fmt.Errorf("decode event sequence %d: %w", binary.BigEndian.Uint64(key), err)
		}
		runEvents, err := index.CreateBucketIfNotExists([]byte(event.RunID))
		if err != nil {
			return fmt.Errorf("create event index for run %q: %w", event.RunID, err)
		}
		if err := runEvents.Put(append([]byte(nil), key...), []byte{1}); err != nil {
			return fmt.Errorf("index event sequence %d: %w", event.Sequence, err)
		}
	}
	return nil
}

// Close closes the BoltDB database
func (s *BoltDBStorage) Close() error {
	if s.db != nil {
		logger.Info("Closing BoltDB database")
		return s.db.Close()
	}
	return nil
}

// RegisterService stores a new service in the registry
func (s *BoltDBStorage) RegisterService(ctx context.Context, service *ServiceInfo) error {
	logger.Debug("Registering service", zap.String("id", service.Info.Id))
	return s.db.Update(func(tx *bolt.Tx) error {
		return s.registerServiceTx(tx, service)
	})
}

// registerServiceTx is the transaction version of RegisterService
func (s *BoltDBStorage) registerServiceTx(tx *bolt.Tx, service *ServiceInfo) error {
	b := tx.Bucket(serviceBucket)
	if b == nil {
		return fmt.Errorf("services bucket not found")
	}

	// Serialize the service to JSON
	data, err := json.Marshal(service)
	if err != nil {
		return fmt.Errorf("failed to marshal service: %w", err)
	}

	// Store the service
	key := []byte(service.Info.Id)
	if err := b.Put(key, data); err != nil {
		return fmt.Errorf("failed to store service: %w", err)
	}

	return nil
}

// UpdateService updates an existing service in the registry
func (s *BoltDBStorage) UpdateService(ctx context.Context, serviceID string, updater func(*ServiceInfo) error) error {
	logger.Debug("Updating service", zap.String("id", serviceID))
	return s.db.Update(func(tx *bolt.Tx) error {
		return s.updateServiceTx(tx, serviceID, updater)
	})
}

// updateServiceTx is the transaction version of UpdateService
func (s *BoltDBStorage) updateServiceTx(tx *bolt.Tx, serviceID string, updater func(*ServiceInfo) error) error {
	b := tx.Bucket(serviceBucket)
	if b == nil {
		return fmt.Errorf("services bucket not found")
	}

	// Get the service
	key := []byte(serviceID)
	data := b.Get(key)
	if data == nil {
		return ErrServiceNotFound{ServiceID: serviceID}
	}

	// Deserialize the service
	var service ServiceInfo
	if err := json.Unmarshal(data, &service); err != nil {
		return fmt.Errorf("failed to unmarshal service: %w", err)
	}

	// Apply the updater function
	if err := updater(&service); err != nil {
		return err
	}

	// Serialize the updated service
	updatedData, err := json.Marshal(service)
	if err != nil {
		return fmt.Errorf("failed to marshal updated service: %w", err)
	}

	// Store the updated service
	if err := b.Put(key, updatedData); err != nil {
		return fmt.Errorf("failed to store updated service: %w", err)
	}

	return nil
}

// GetService retrieves a service by its ID
func (s *BoltDBStorage) GetService(ctx context.Context, serviceID string) (*ServiceInfo, error) {
	logger.Debug("Getting service", zap.String("id", serviceID))
	var service *ServiceInfo
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		service, err = s.getServiceTx(tx, serviceID)
		return err
	})
	return service, err
}

// getServiceTx is the transaction version of GetService
func (s *BoltDBStorage) getServiceTx(tx *bolt.Tx, serviceID string) (*ServiceInfo, error) {
	b := tx.Bucket(serviceBucket)
	if b == nil {
		return nil, fmt.Errorf("services bucket not found")
	}

	// Get the service
	key := []byte(serviceID)
	data := b.Get(key)
	if data == nil {
		return nil, ErrServiceNotFound{ServiceID: serviceID}
	}

	// Deserialize the service
	var service ServiceInfo
	if err := json.Unmarshal(data, &service); err != nil {
		return nil, fmt.Errorf("failed to unmarshal service: %w", err)
	}

	return &service, nil
}

// ListServices retrieves all services in the registry
func (s *BoltDBStorage) ListServices(ctx context.Context) ([]*ServiceInfo, error) {
	logger.Debug("Listing services")
	var services []*ServiceInfo
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		services, err = s.listServicesTx(tx)
		return err
	})
	return services, err
}

// listServicesTx is the transaction version of ListServices
func (s *BoltDBStorage) listServicesTx(tx *bolt.Tx) ([]*ServiceInfo, error) {
	b := tx.Bucket(serviceBucket)
	if b == nil {
		return nil, fmt.Errorf("services bucket not found")
	}

	// Collect all services
	var services []*ServiceInfo
	err := b.ForEach(func(k, v []byte) error {
		var service ServiceInfo
		if err := json.Unmarshal(v, &service); err != nil {
			return fmt.Errorf("failed to unmarshal service: %w", err)
		}
		services = append(services, &service)
		return nil
	})
	if err != nil {
		return nil, err
	}

	return services, nil
}

// DeleteService removes a service from the registry
func (s *BoltDBStorage) DeleteService(ctx context.Context, serviceID string) error {
	logger.Debug("Deleting service", zap.String("id", serviceID))
	return s.db.Update(func(tx *bolt.Tx) error {
		return s.deleteServiceTx(tx, serviceID)
	})
}

// UnregisterService removes a service from the registry (alias for DeleteService)
func (s *BoltDBStorage) UnregisterService(ctx context.Context, serviceID string) error {
	return s.DeleteService(ctx, serviceID)
}

// deleteServiceTx is the transaction version of DeleteService
func (s *BoltDBStorage) deleteServiceTx(tx *bolt.Tx, serviceID string) error {
	b := tx.Bucket(serviceBucket)
	if b == nil {
		return fmt.Errorf("services bucket not found")
	}

	// Check if the service exists
	key := []byte(serviceID)
	if b.Get(key) == nil {
		return ErrServiceNotFound{ServiceID: serviceID}
	}

	// Delete the service
	if err := b.Delete(key); err != nil {
		return fmt.Errorf("failed to delete service: %w", err)
	}

	return nil
}

// WithTransaction executes the given function within a transaction
func (s *BoltDBStorage) WithTransaction(ctx context.Context, fn func(txn Transaction) error) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		boltTxn := &boltTransaction{tx: tx, storage: s}
		return fn(boltTxn)
	})
}

// boltTransaction implements the Transaction interface
type boltTransaction struct {
	tx      *bolt.Tx
	storage *BoltDBStorage
}

// RegisterService stores a new service in the registry within a transaction
func (t *boltTransaction) RegisterService(service *ServiceInfo) error {
	return t.storage.registerServiceTx(t.tx, service)
}

// UpdateService updates an existing service in the registry within a transaction
func (t *boltTransaction) UpdateService(serviceID string, updater func(*ServiceInfo) error) error {
	return t.storage.updateServiceTx(t.tx, serviceID, updater)
}

// GetService retrieves a service by its ID within a transaction
func (t *boltTransaction) GetService(serviceID string) (*ServiceInfo, error) {
	return t.storage.getServiceTx(t.tx, serviceID)
}

// ListServices retrieves all services in the registry within a transaction
func (t *boltTransaction) ListServices() ([]*ServiceInfo, error) {
	return t.storage.listServicesTx(t.tx)
}

// DeleteService removes a service from the registry within a transaction
func (t *boltTransaction) DeleteService(serviceID string) error {
	return t.storage.deleteServiceTx(t.tx, serviceID)
}

// Pipeline run storage methods

// CreatePipelineRun stores a new pipeline run in the registry
func (s *BoltDBStorage) CreatePipelineRun(ctx context.Context, run *PipelineRunInfo) error {
	logger.Debug("Creating pipeline run", zap.String("run_id", run.Run.RunId))
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(pipelineRunBucket)
		if b == nil {
			return fmt.Errorf("pipeline_runs bucket not found")
		}

		// Serialize the run to JSON
		data, err := json.Marshal(run)
		if err != nil {
			return fmt.Errorf("failed to marshal pipeline run: %w", err)
		}

		// Store the run
		key := []byte(run.Run.RunId)
		if err := b.Put(key, data); err != nil {
			return fmt.Errorf("failed to store pipeline run: %w", err)
		}
		return appendPipelineRunEventTx(tx, run.Run, "created")
	})
}

// UpdatePipelineRun updates an existing pipeline run in the registry
func (s *BoltDBStorage) UpdatePipelineRun(ctx context.Context, runID string, updater func(*PipelineRunInfo) error) error {
	logger.Debug("Updating pipeline run", zap.String("run_id", runID))
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(pipelineRunBucket)
		if b == nil {
			return fmt.Errorf("pipeline_runs bucket not found")
		}

		// Get the run
		key := []byte(runID)
		data := b.Get(key)
		if data == nil {
			return ErrPipelineRunNotFound{RunID: runID}
		}

		// Deserialize the run
		var run PipelineRunInfo
		if err := json.Unmarshal(data, &run); err != nil {
			return fmt.Errorf("failed to unmarshal pipeline run: %w", err)
		}

		previousStatus, previousError := run.Run.Status, run.Run.Error
		// Apply the updater function
		if err := updater(&run); err != nil {
			return err
		}

		// Serialize the updated run
		updatedData, err := json.Marshal(run)
		if err != nil {
			return fmt.Errorf("failed to marshal updated pipeline run: %w", err)
		}

		// Store the updated run
		if err := b.Put(key, updatedData); err != nil {
			return fmt.Errorf("failed to store updated pipeline run: %w", err)
		}
		if run.Run.Status != previousStatus {
			if err := appendPipelineRunEventTx(tx, run.Run, "status_changed"); err != nil {
				return err
			}
		} else if run.Run.Error != previousError && run.Run.Error != "" {
			if err := appendPipelineRunEventTx(tx, run.Run, "error_recorded"); err != nil {
				return err
			}
		}
		return nil
	})
}

func appendPipelineRunEventTx(tx *bolt.Tx, run *flowctlpb.PipelineRun, eventType string) error {
	b := tx.Bucket(pipelineRunEventBucket)
	if b == nil {
		return fmt.Errorf("pipeline_run_events bucket not found")
	}
	index := tx.Bucket(pipelineRunEventIndexBucket)
	if index == nil {
		return fmt.Errorf("pipeline_run_events_by_run bucket not found")
	}
	seq, err := b.NextSequence()
	if err != nil {
		return fmt.Errorf("allocate pipeline run event sequence: %w", err)
	}
	event := PipelineRunEvent{Sequence: seq, RunID: run.GetRunId(), Type: eventType, Status: run.GetStatus(), OccurredAt: time.Now().UTC(), Error: run.GetError()}
	data, err := json.Marshal(&event)
	if err != nil {
		return fmt.Errorf("marshal pipeline run event: %w", err)
	}
	key := make([]byte, 8)
	binary.BigEndian.PutUint64(key, seq)
	if err := b.Put(key, data); err != nil {
		return err
	}
	runEvents, err := index.CreateBucketIfNotExists([]byte(run.GetRunId()))
	if err != nil {
		return fmt.Errorf("create event index for run %q: %w", run.GetRunId(), err)
	}
	if err := runEvents.Put(key, []byte{1}); err != nil {
		return fmt.Errorf("index event sequence %d: %w", seq, err)
	}
	return nil
}

// ListPipelineRunEvents returns ordered events strictly after afterSequence.
func (s *BoltDBStorage) ListPipelineRunEvents(ctx context.Context, runID string, afterSequence uint64, limit int32) ([]*PipelineRunEvent, error) {
	events := make([]*PipelineRunEvent, 0)
	if afterSequence == ^uint64(0) {
		return events, nil
	}
	err := s.db.View(func(tx *bolt.Tx) error {
		allEvents := tx.Bucket(pipelineRunEventBucket)
		if allEvents == nil {
			return fmt.Errorf("pipeline_run_events bucket not found")
		}
		b := allEvents
		if runID != "" {
			index := tx.Bucket(pipelineRunEventIndexBucket)
			if index == nil {
				return fmt.Errorf("pipeline_run_events_by_run bucket not found")
			}
			b = index.Bucket([]byte(runID))
			if b == nil {
				return nil
			}
		}
		cursor := b.Cursor()
		seek := make([]byte, 8)
		binary.BigEndian.PutUint64(seek, afterSequence)
		for k, v := cursor.Seek(seek); k != nil; k, v = cursor.Next() {
			if len(k) != 8 || binary.BigEndian.Uint64(k) <= afterSequence {
				continue
			}
			if runID != "" {
				v = allEvents.Get(k)
				if v == nil {
					return fmt.Errorf("event sequence %d is missing from pipeline_run_events", binary.BigEndian.Uint64(k))
				}
			}
			var event PipelineRunEvent
			if err := json.Unmarshal(v, &event); err != nil {
				return fmt.Errorf("unmarshal pipeline run event: %w", err)
			}
			events = append(events, &event)
			if limit > 0 && int32(len(events)) >= limit {
				break
			}
		}
		return nil
	})
	return events, err
}

// GetPipelineRun retrieves a pipeline run by its ID
func (s *BoltDBStorage) GetPipelineRun(ctx context.Context, runID string) (*PipelineRunInfo, error) {
	logger.Debug("Getting pipeline run", zap.String("run_id", runID))
	var run *PipelineRunInfo
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(pipelineRunBucket)
		if b == nil {
			return fmt.Errorf("pipeline_runs bucket not found")
		}

		// Get the run
		key := []byte(runID)
		data := b.Get(key)
		if data == nil {
			return ErrPipelineRunNotFound{RunID: runID}
		}

		// Deserialize the run
		var r PipelineRunInfo
		if err := json.Unmarshal(data, &r); err != nil {
			return fmt.Errorf("failed to unmarshal pipeline run: %w", err)
		}

		run = &r
		return nil
	})
	return run, err
}

// ListPipelineRuns retrieves pipeline runs, optionally filtered by pipeline name and status
func (s *BoltDBStorage) ListPipelineRuns(ctx context.Context, pipelineName string, status flowctlpb.RunStatus, limit int32) ([]*PipelineRunInfo, error) {
	logger.Debug("Listing pipeline runs", zap.String("pipeline_name", pipelineName), zap.Any("status", status), zap.Int32("limit", limit))
	var runs []*PipelineRunInfo
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(pipelineRunBucket)
		if b == nil {
			return fmt.Errorf("pipeline_runs bucket not found")
		}

		// Collect matching runs
		count := int32(0)
		err := b.ForEach(func(k, v []byte) error {
			// Check if we've reached the limit
			if limit > 0 && count >= limit {
				return nil
			}

			var run PipelineRunInfo
			if err := json.Unmarshal(v, &run); err != nil {
				return fmt.Errorf("failed to unmarshal pipeline run: %w", err)
			}

			// Apply filters
			if pipelineName != "" && run.Run.PipelineName != pipelineName {
				return nil
			}
			if status != flowctlpb.RunStatus_RUN_STATUS_UNKNOWN && run.Run.Status != status {
				return nil
			}

			runs = append(runs, &run)
			count++
			return nil
		})
		if err != nil {
			return err
		}

		return nil
	})
	return runs, err
}

// DeletePipelineRun removes a pipeline run from the registry
func (s *BoltDBStorage) DeletePipelineRun(ctx context.Context, runID string) error {
	logger.Debug("Deleting pipeline run", zap.String("run_id", runID))
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(pipelineRunBucket)
		if b == nil {
			return fmt.Errorf("pipeline_runs bucket not found")
		}

		// Check if the run exists
		key := []byte(runID)
		if b.Get(key) == nil {
			return ErrPipelineRunNotFound{RunID: runID}
		}

		// Delete the run
		if err := b.Delete(key); err != nil {
			return fmt.Errorf("failed to delete pipeline run: %w", err)
		}

		return nil
	})
}

// UpsertChunkRun creates or replaces a chunk run in the registry.
func (s *BoltDBStorage) UpsertChunkRun(ctx context.Context, chunk *ChunkRunInfo) error {
	logger.Debug("Upserting chunk run", zap.String("chunk_id", chunk.Chunk.ChunkId))
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(chunkRunBucket)
		if b == nil {
			return fmt.Errorf("chunk_runs bucket not found")
		}

		data, err := json.Marshal(chunk)
		if err != nil {
			return fmt.Errorf("failed to marshal chunk run: %w", err)
		}

		if err := b.Put([]byte(chunk.Chunk.ChunkId), data); err != nil {
			return fmt.Errorf("failed to store chunk run: %w", err)
		}
		return nil
	})
}

// GetChunkRun retrieves a chunk run by its ID.
func (s *BoltDBStorage) GetChunkRun(ctx context.Context, chunkID string) (*ChunkRunInfo, error) {
	logger.Debug("Getting chunk run", zap.String("chunk_id", chunkID))
	var chunk *ChunkRunInfo
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(chunkRunBucket)
		if b == nil {
			return fmt.Errorf("chunk_runs bucket not found")
		}

		data := b.Get([]byte(chunkID))
		if data == nil {
			return ErrChunkRunNotFound{ChunkID: chunkID}
		}

		var c ChunkRunInfo
		if err := json.Unmarshal(data, &c); err != nil {
			return fmt.Errorf("failed to unmarshal chunk run: %w", err)
		}
		chunk = &c
		return nil
	})
	return chunk, err
}

// ListChunkRuns retrieves chunk runs, optionally filtered by pipeline run, component, and status.
func (s *BoltDBStorage) ListChunkRuns(ctx context.Context, pipelineRunID string, componentID string, status flowctlpb.ChunkStatus, limit int32) ([]*ChunkRunInfo, error) {
	logger.Debug("Listing chunk runs", zap.String("pipeline_run_id", pipelineRunID), zap.String("component_id", componentID), zap.Any("status", status), zap.Int32("limit", limit))
	var chunks []*ChunkRunInfo
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(chunkRunBucket)
		if b == nil {
			return fmt.Errorf("chunk_runs bucket not found")
		}

		count := int32(0)
		cursor := b.Cursor()
		for k, v := cursor.First(); k != nil; k, v = cursor.Next() {
			if limit > 0 && count >= limit {
				break
			}

			var chunk ChunkRunInfo
			if err := json.Unmarshal(v, &chunk); err != nil {
				return fmt.Errorf("failed to unmarshal chunk run: %w", err)
			}
			if pipelineRunID != "" && chunk.Chunk.PipelineRunId != pipelineRunID {
				continue
			}
			if componentID != "" && chunk.Chunk.ComponentId != componentID {
				continue
			}
			if status != flowctlpb.ChunkStatus_CHUNK_STATUS_UNKNOWN && chunk.Chunk.Status != status {
				continue
			}

			chunks = append(chunks, &chunk)
			count++
		}
		return nil
	})
	return chunks, err
}

// DeleteChunkRun removes a chunk run from the registry.
func (s *BoltDBStorage) DeleteChunkRun(ctx context.Context, chunkID string) error {
	logger.Debug("Deleting chunk run", zap.String("chunk_id", chunkID))
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(chunkRunBucket)
		if b == nil {
			return fmt.Errorf("chunk_runs bucket not found")
		}

		key := []byte(chunkID)
		if b.Get(key) == nil {
			return ErrChunkRunNotFound{ChunkID: chunkID}
		}
		if err := b.Delete(key); err != nil {
			return fmt.Errorf("failed to delete chunk run: %w", err)
		}
		return nil
	})
}
