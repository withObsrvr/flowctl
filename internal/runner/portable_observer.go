package runner

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	flowctlv1 "github.com/withObsrvr/flow-proto/go/gen/flowctl/v1"
	"github.com/withobsrvr/flowctl/internal/portable"
	flowctlpb "github.com/withobsrvr/flowctl/proto"
	"google.golang.org/grpc"
)

type portableComponent struct {
	role          flowctlv1.ComponentType
	processState  string
	reportedState string
	statusFault   bool
	pid           int
	currentLedger *uint64
	targetLedger  *uint64
	ledgerLag     *uint64
	processed     *uint64
	lastSampleAt  time.Time
	rate          *float64
}

type portableReporter struct {
	mu         sync.Mutex
	runID      string
	components map[string]*portableComponent
	client     flowctlv1.ControlPlaneServiceClient
	conn       *grpc.ClientConn
}

func newPortableReporter(r *PipelineRunner) (*portableReporter, error) {
	client, conn, err := r.getV1ControlPlaneClient()
	if err != nil {
		return nil, fmt.Errorf("connect portable status reporter: %w", err)
	}
	reporter := &portableReporter{
		runID:      r.runID,
		client:     client,
		conn:       conn,
		components: make(map[string]*portableComponent),
	}
	register := func(id string, role flowctlv1.ComponentType) error {
		reporter.components[id] = &portableComponent{
			role:         role,
			processState: "starting",
		}
		// The control-plane persistence layer keys services by ComponentInfo.Id.
		// Both the declared component ID and registered service ID must therefore
		// be run-scoped, while Name remains the short operator-facing stage ID.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := client.RegisterComponent(ctx, &flowctlv1.RegisterRequest{
			ComponentId: r.runID + "/" + id,
			Component: &flowctlv1.ComponentInfo{
				Id:       r.runID + "/" + id,
				Name:     id,
				Type:     role,
				Endpoint: "stdio",
				Metadata: map[string]string{
					"driver":       portable.Driver,
					"run_id":       r.runID,
					"component_id": id,
				},
			},
		})
		return err
	}
	for _, c := range r.pipeline.Spec.Sources {
		if err := register(c.ID, flowctlv1.ComponentType_COMPONENT_TYPE_SOURCE); err != nil {
			conn.Close()
			return nil, fmt.Errorf("register source %s: %w", c.ID, err)
		}
	}
	for _, c := range r.pipeline.Spec.Processors {
		if err := register(c.ID, flowctlv1.ComponentType_COMPONENT_TYPE_PROCESSOR); err != nil {
			conn.Close()
			return nil, fmt.Errorf("register processor %s: %w", c.ID, err)
		}
	}
	for _, c := range r.pipeline.Spec.Sinks {
		if err := register(c.ID, flowctlv1.ComponentType_COMPONENT_TYPE_CONSUMER); err != nil {
			conn.Close()
			return nil, fmt.Errorf("register sink %s: %w", c.ID, err)
		}
	}
	return reporter, nil
}

func (p *portableReporter) Close() error {
	return p.conn.Close()
}

// Observe is called by the stdio runner; nothing here executes inside a
// processor. Only the parent's observed PID/exit and validated status counts
// are retained. Free-form child messages never enter the control plane.
func (p *portableReporter) Observe(ev portable.Observation) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.components[ev.ComponentID]
	if c == nil {
		return
	}
	switch ev.Kind {
	case "started":
		*c = portableComponent{role: c.role, processState: "running", pid: ev.PID}
	case "status":
		if ev.Status == nil {
			return
		}
		c.reportedState = ev.Status.State
		if ev.Status.CurrentLedger != nil {
			c.currentLedger = ev.Status.CurrentLedger
		}
		if ev.Status.TargetLedger != nil {
			c.targetLedger = ev.Status.TargetLedger
		}
		if ev.Status.LedgerLag != nil {
			c.ledgerLag = ev.Status.LedgerLag
		}
		if ev.Status.EventsProcessed != nil {
			now := time.Now()
			if c.processed != nil && !c.lastSampleAt.IsZero() && now.After(c.lastSampleAt) {
				delta := now.Sub(c.lastSampleAt).Seconds()
				if *ev.Status.EventsProcessed >= *c.processed && delta > 0 {
					rate := float64(*ev.Status.EventsProcessed-*c.processed) / delta
					c.rate = &rate
				} else {
					c.rate = nil // never report a negative rate after counter reset
				}
			}
			c.processed = ev.Status.EventsProcessed
			c.lastSampleAt = now
		}
	case "exited":
		if ev.Err != nil {
			c.processState = "failed"
		} else {
			c.processState = "succeeded"
		}
	case "cancelled":
		c.processState = "cancelled"
	case "status_error":
		c.statusFault = true
	}
}

// snapshot builds a separate immutable view before making network calls.
func (p *portableReporter) snapshot() (map[string]map[string]string, map[string]flowctlv1.HealthStatus, *flowctlpb.RunMetrics) {
	p.mu.Lock()
	defer p.mu.Unlock()
	values := make(map[string]map[string]string, len(p.components))
	health := make(map[string]flowctlv1.HealthStatus, len(p.components))
	metrics := &flowctlpb.RunMetrics{ComponentMetrics: make(map[string]*flowctlpb.ComponentMetrics, len(p.components))}
	for id, c := range p.components {
		fields := map[string]string{"process_state": c.processState, "driver": portable.Driver, "run_id": p.runID}
		if c.pid > 0 {
			fields["pid"] = strconv.Itoa(c.pid)
		}
		if c.reportedState != "" {
			fields["reported_state"] = c.reportedState
		}
		if c.statusFault {
			fields["status_error"] = "invalid_status_stream"
		}
		if c.currentLedger != nil {
			fields["current_ledger"] = strconv.FormatUint(*c.currentLedger, 10)
		}
		if c.targetLedger != nil {
			fields["target_ledger"] = strconv.FormatUint(*c.targetLedger, 10)
		}
		if c.ledgerLag != nil {
			fields["ledger_lag"] = strconv.FormatUint(*c.ledgerLag, 10)
		}
		cm := &flowctlpb.ComponentMetrics{}
		if c.rate != nil {
			fields["events_per_second"] = strconv.FormatFloat(*c.rate, 'f', 2, 64)
			if c.role == flowctlv1.ComponentType_COMPONENT_TYPE_CONSUMER {
				metrics.EventsPerSecond = *c.rate
			}
		}
		if c.processed != nil {
			fields["events_processed"] = strconv.FormatUint(*c.processed, 10)
			// nebu reports consumed records for transforms and sinks. Do not
			// invent an emitted-record count for filtering transforms.
			cm.EventsIn = saturatingInt64(*c.processed)
			if c.role == flowctlv1.ComponentType_COMPONENT_TYPE_CONSUMER {
				metrics.EventsProcessed = cm.EventsIn
			}
		}
		if c.processed != nil {
			// Do not serialize a false zero for uninstrumented tools.
			metrics.ComponentMetrics[id] = cm
		}
		values[id] = fields
		switch {
		case c.processState == "failed" || c.reportedState == "error":
			health[id] = flowctlv1.HealthStatus_HEALTH_STATUS_UNHEALTHY
		case c.reportedState == "blocked" || c.processState == "cancelled" || c.statusFault:
			health[id] = flowctlv1.HealthStatus_HEALTH_STATUS_DEGRADED
		case c.processState == "starting":
			health[id] = flowctlv1.HealthStatus_HEALTH_STATUS_STARTING
		default:
			health[id] = flowctlv1.HealthStatus_HEALTH_STATUS_HEALTHY
		}
	}
	return values, health, metrics
}

func saturatingInt64(v uint64) int64 {
	const maxInt64 = uint64(1<<63 - 1)
	if v > maxInt64 {
		return int64(maxInt64)
	}
	return int64(v)
}

// Pulse refreshes health even for tools without nebu.status.v1 support.
// A missed heartbeat is a process-supervisor failure, not proof of bad data.
func (p *portableReporter) Pulse() *flowctlpb.RunMetrics {
	values, health, metrics := p.snapshot()
	for id, fields := range values {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, err := p.client.Heartbeat(ctx, &flowctlv1.HeartbeatRequest{
			ServiceId: p.runID + "/" + id,
			Status:    health[id],
			Metrics:   fields,
		})
		cancel()
		if err != nil {
			// A heartbeat failure affects monitoring, not data-plane delivery.
			// Report only the known stage ID and RPC status (not input data).
			fmt.Fprintf(os.Stderr, "stdio: status heartbeat for %s failed: %v\n", id, err)
		}
	}
	return metrics
}
