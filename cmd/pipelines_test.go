package cmd

import (
	"context"
	"fmt"
	"testing"

	"github.com/withobsrvr/flowctl/internal/application"
	"github.com/withobsrvr/flowctl/internal/exitcode"
	flowctlpb "github.com/withobsrvr/flowctl/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type pipelineRunsStub struct {
	getErr  error
	listErr error
	runs    []*flowctlpb.PipelineRun
}

func (s pipelineRunsStub) GetPipelineRun(context.Context, string) (*flowctlpb.PipelineRun, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	return nil, status.Error(codes.NotFound, "missing")
}
func (s pipelineRunsStub) ListPipelineRuns(context.Context, string, flowctlpb.RunStatus, int32) ([]*flowctlpb.PipelineRun, error) {
	return s.runs, s.listErr
}
func (pipelineRunsStub) ListPipelineRunEvents(context.Context, string, uint64, int32) ([]*flowctlpb.PipelineRunEvent, error) {
	return nil, nil
}
func (pipelineRunsStub) StopPipelineRun(context.Context, string) (*flowctlpb.PipelineRun, error) {
	return nil, nil
}

var _ application.PipelineRuns = pipelineRunsStub{}

func TestResolveRunIDPreservesNotFoundClassification(t *testing.T) {
	_, err := resolveRunID(context.Background(), pipelineRunsStub{}, "missing")
	if got := exitcode.Of(err); got != exitcode.NotFound {
		t.Fatalf("exit code = %d, want %d (%v)", got, exitcode.NotFound, err)
	}
}

func TestResolveRunIDPreservesDependencyAndTimeoutErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{name: "dependency unavailable", err: status.Error(codes.Unavailable, "control plane unavailable"), want: exitcode.Unavailable},
		{name: "deadline", err: context.DeadlineExceeded, want: exitcode.Timeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := resolveRunID(context.Background(), pipelineRunsStub{getErr: tc.err, listErr: fmt.Errorf("list runs: %w", tc.err)}, "abc")
			if got := exitcode.Of(err); got != tc.want {
				t.Fatalf("exit code = %d, want %d (%v)", got, tc.want, err)
			}
		})
	}
}
