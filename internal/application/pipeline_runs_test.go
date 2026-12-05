package application

import (
	"context"
	"errors"
	"testing"
	"time"

	flowctlpb "github.com/withobsrvr/flowctl/proto"
)

type runSequenceReader struct {
	runs  []*flowctlpb.PipelineRun
	calls int
}

func (r *runSequenceReader) GetPipelineRun(context.Context, string) (*flowctlpb.PipelineRun, error) {
	if r.calls >= len(r.runs) {
		return r.runs[len(r.runs)-1], nil
	}
	run := r.runs[r.calls]
	r.calls++
	return run, nil
}

func TestWaitForPipelineRunWaitsForTargetState(t *testing.T) {
	reader := &runSequenceReader{runs: []*flowctlpb.PipelineRun{
		{RunId: "r1", Status: flowctlpb.RunStatus_RUN_STATUS_STARTING},
		{RunId: "r1", Status: flowctlpb.RunStatus_RUN_STATUS_RUNNING},
	}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	run, err := WaitForPipelineRun(ctx, reader, "r1", RunConditionRunning, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if run.GetStatus() != flowctlpb.RunStatus_RUN_STATUS_RUNNING || reader.calls != 2 {
		t.Fatalf("got status %s after %d calls", run.GetStatus(), reader.calls)
	}
}

func TestWaitForPipelineRunReturnsWhenConditionBecomesImpossible(t *testing.T) {
	reader := &runSequenceReader{runs: []*flowctlpb.PipelineRun{{RunId: "r1", Status: flowctlpb.RunStatus_RUN_STATUS_FAILED}}}
	_, err := WaitForPipelineRun(context.Background(), reader, "r1", RunConditionRunning, time.Millisecond)
	if err == nil {
		t.Fatal("expected impossible condition error")
	}
}

func TestWaitForPipelineRunHonorsCancellation(t *testing.T) {
	reader := &runSequenceReader{runs: []*flowctlpb.PipelineRun{{RunId: "r1", Status: flowctlpb.RunStatus_RUN_STATUS_STARTING}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := WaitForPipelineRun(ctx, reader, "r1", RunConditionTerminal, time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context cancellation", err)
	}
}
