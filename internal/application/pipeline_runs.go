// Package application contains operations shared by CLI and future clients.
// Adapters should parse input and render results; lifecycle query semantics live here.
package application

import (
	"context"
	"fmt"
	"time"

	flowctlpb "github.com/withobsrvr/flowctl/proto"
)

// PipelineRunReader is the minimal run-query boundary used by clients.
type PipelineRunReader interface {
	GetPipelineRun(context.Context, string) (*flowctlpb.PipelineRun, error)
}

// PipelineRuns is the shared query/mutation surface currently needed by the CLI.
type PipelineRuns interface {
	PipelineRunReader
	ListPipelineRuns(context.Context, string, flowctlpb.RunStatus, int32) ([]*flowctlpb.PipelineRun, error)
	ListPipelineRunEvents(context.Context, string, uint64, int32) ([]*flowctlpb.PipelineRunEvent, error)
	StopPipelineRun(context.Context, string) (*flowctlpb.PipelineRun, error)
}

// GRPCPipelineRunReader adapts the existing control-plane client so callers use
// run operations rather than constructing request messages.
type GRPCPipelineRunReader struct{ Client flowctlpb.ControlPlaneClient }

func (r GRPCPipelineRunReader) GetPipelineRun(ctx context.Context, id string) (*flowctlpb.PipelineRun, error) {
	if r.Client == nil {
		return nil, fmt.Errorf("pipeline run client is not configured")
	}
	return r.Client.GetPipelineRun(ctx, &flowctlpb.GetPipelineRunRequest{RunId: id})
}

// GRPCPipelineRuns adapts run queries and commands for CLI or future clients.
type GRPCPipelineRuns struct{ Client flowctlpb.ControlPlaneClient }

func (r GRPCPipelineRuns) GetPipelineRun(ctx context.Context, id string) (*flowctlpb.PipelineRun, error) {
	return GRPCPipelineRunReader{Client: r.Client}.GetPipelineRun(ctx, id)
}

func (r GRPCPipelineRuns) ListPipelineRuns(ctx context.Context, name string, status flowctlpb.RunStatus, limit int32) ([]*flowctlpb.PipelineRun, error) {
	if r.Client == nil {
		return nil, fmt.Errorf("pipeline run client is not configured")
	}
	resp, err := r.Client.ListPipelineRuns(ctx, &flowctlpb.ListPipelineRunsRequest{PipelineName: name, Status: status, Limit: limit})
	if err != nil {
		return nil, err
	}
	return resp.GetRuns(), nil
}

func (r GRPCPipelineRuns) ListPipelineRunEvents(ctx context.Context, id string, after uint64, limit int32) ([]*flowctlpb.PipelineRunEvent, error) {
	if r.Client == nil {
		return nil, fmt.Errorf("pipeline run client is not configured")
	}
	resp, err := r.Client.ListPipelineRunEvents(ctx, &flowctlpb.ListPipelineRunEventsRequest{RunId: id, AfterSequence: after, Limit: limit})
	if err != nil {
		return nil, err
	}
	return resp.GetEvents(), nil
}

func (r GRPCPipelineRuns) StopPipelineRun(ctx context.Context, id string) (*flowctlpb.PipelineRun, error) {
	if r.Client == nil {
		return nil, fmt.Errorf("pipeline run client is not configured")
	}
	return r.Client.StopPipelineRun(ctx, &flowctlpb.StopPipelineRunRequest{RunId: id})
}

type RunCondition string

const (
	RunConditionTerminal  RunCondition = "terminal"
	RunConditionRunning   RunCondition = "running"
	RunConditionCompleted RunCondition = "completed"
	RunConditionFailed    RunCondition = "failed"
	RunConditionStopped   RunCondition = "stopped"
)

// WaitForPipelineRun polls the authoritative run record until condition is
// satisfied or ctx expires. Polling is bounded and context-aware for remote
// control planes and works identically with the embedded control plane.
func WaitForPipelineRun(ctx context.Context, reader PipelineRunReader, id string, condition RunCondition, interval time.Duration) (*flowctlpb.PipelineRun, error) {
	if condition == "" {
		condition = RunConditionTerminal
	}
	if !validRunCondition(condition) {
		return nil, fmt.Errorf("unsupported run condition %q", condition)
	}
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	for {
		run, err := reader.GetPipelineRun(ctx, id)
		if err != nil {
			return nil, err
		}
		if run == nil {
			return nil, fmt.Errorf("control plane returned an empty pipeline run")
		}
		if runMatchesCondition(run.Status, condition) {
			return run, nil
		}
		if isTerminal(run.Status) {
			return nil, fmt.Errorf("pipeline run %q reached %s before condition %q", id, run.Status.String(), condition)
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func isTerminal(s flowctlpb.RunStatus) bool {
	return s == flowctlpb.RunStatus_RUN_STATUS_COMPLETED || s == flowctlpb.RunStatus_RUN_STATUS_FAILED || s == flowctlpb.RunStatus_RUN_STATUS_STOPPED
}

func validRunCondition(c RunCondition) bool {
	switch c {
	case RunConditionTerminal, RunConditionRunning, RunConditionCompleted, RunConditionFailed, RunConditionStopped:
		return true
	}
	return false
}

// ValidRunCondition reports whether c is one of the supported wait targets.
func ValidRunCondition(c RunCondition) bool { return validRunCondition(c) }

func runMatchesCondition(s flowctlpb.RunStatus, c RunCondition) bool {
	switch c {
	case RunConditionTerminal:
		return s == flowctlpb.RunStatus_RUN_STATUS_COMPLETED || s == flowctlpb.RunStatus_RUN_STATUS_FAILED || s == flowctlpb.RunStatus_RUN_STATUS_STOPPED
	case RunConditionRunning:
		return s == flowctlpb.RunStatus_RUN_STATUS_RUNNING
	case RunConditionCompleted:
		return s == flowctlpb.RunStatus_RUN_STATUS_COMPLETED
	case RunConditionFailed:
		return s == flowctlpb.RunStatus_RUN_STATUS_FAILED
	case RunConditionStopped:
		return s == flowctlpb.RunStatus_RUN_STATUS_STOPPED
	default:
		return false
	}
}
