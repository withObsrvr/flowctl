package runner

import (
	"testing"
	"time"

	flowctlv1 "github.com/withObsrvr/flow-proto/go/gen/flowctl/v1"
	"github.com/withobsrvr/flowctl/internal/portable"
)

func TestPortableReporterTracksProcessAndReportedProgress(t *testing.T) {
	reporter := &portableReporter{
		runID: "run-22",
		components: map[string]*portableComponent{
			"source": {role: flowctlv1.ComponentType_COMPONENT_TYPE_SOURCE, processState: "starting"},
			"jq":     {role: flowctlv1.ComponentType_COMPONENT_TYPE_PROCESSOR, processState: "starting"},
			"sink":   {role: flowctlv1.ComponentType_COMPONENT_TYPE_CONSUMER, processState: "starting"},
		},
	}
	processed := uint64(9223372036854775808)
	ledger := uint64(62_000_000)
	reporter.Observe(portable.Observation{ComponentID: "source", Kind: "started", PID: 123})
	reporter.Observe(portable.Observation{ComponentID: "source", Kind: "status", Status: &portable.NebuStatus{
		State: "blocked", CurrentLedger: &ledger,
	}})
	reporter.Observe(portable.Observation{ComponentID: "sink", Kind: "status", Status: &portable.NebuStatus{
		State: "working", EventsProcessed: &processed,
	}})
	values, health, metrics := reporter.snapshot()
	if values["source"]["current_ledger"] != "62000000" ||
		values["source"]["pid"] != "123" ||
		values["source"]["reported_state"] != "blocked" {
		t.Fatalf("missing source telemetry: %#v", values["source"])
	}
	if health["source"] != flowctlv1.HealthStatus_HEALTH_STATUS_DEGRADED {
		t.Fatal("blocked is running but degraded, not a failed process")
	}
	if values["jq"]["process_state"] != "starting" {
		t.Fatal("uninstrumented processor must remain observable")
	}
	if metrics.GetEventsProcessed() != int64(1<<63-1) {
		t.Fatalf("overflow in aggregate counter: %d", metrics.GetEventsProcessed())
	}
	reporter.Observe(portable.Observation{ComponentID: "jq", Kind: "exited"})
	values, _, _ = reporter.snapshot()
	if values["jq"]["process_state"] != "succeeded" {
		t.Fatalf("expected generic exit observation: %v", values["jq"])
	}
}

func TestPortableReporterMeasuresOnlyReportedThroughput(t *testing.T) {
	reporter := &portableReporter{
		runID: "run-rate",
		components: map[string]*portableComponent{
			"sink": {role: flowctlv1.ComponentType_COMPONENT_TYPE_CONSUMER, processState: "running"},
			"jq":   {role: flowctlv1.ComponentType_COMPONENT_TYPE_PROCESSOR, processState: "running"},
		},
	}
	initial := uint64(5)
	reporter.Observe(portable.Observation{ComponentID: "sink", Kind: "status", Status: &portable.NebuStatus{
		State: "working", EventsProcessed: &initial,
	}})
	_, _, first := reporter.snapshot()
	if first.GetEventsPerSecond() != 0 {
		t.Fatal("must not invent throughput from a single sample")
	}
	time.Sleep(3 * time.Millisecond)
	next := uint64(15)
	reporter.Observe(portable.Observation{ComponentID: "sink", Kind: "status", Status: &portable.NebuStatus{
		State: "working", EventsProcessed: &next,
	}})
	values, _, metrics := reporter.snapshot()
	if metrics.GetEventsPerSecond() <= 0 || values["sink"]["events_per_second"] == "" {
		t.Fatalf("expected measured throughput: %#v", values)
	}
	if _, ok := values["jq"]["events_per_second"]; ok {
		t.Fatal("unobserved jq stage must not report throughput")
	}
}
