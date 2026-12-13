package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/withobsrvr/flowctl/internal/portable"
	flowctlpb "github.com/withobsrvr/flowctl/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// RunPortable runs a linear process pipeline with flowctl's persistent
// pipeline-run control plane, without requiring gRPC per data processor.
//
// This currently records run-level lifecycle. Per-component health, automatic
// restarts, source checkpoints and durable sink acknowledgments remain future
// extensions to the lightweight driver.
func (r *PipelineRunner) RunPortable() error {
	if _, err := portable.Stages(r.pipeline); err != nil {
		return err
	}
	if r.controlPlane == nil {
		return errors.New("stdio driver requires the embedded control plane")
	}
	// Keep the control plane alive long enough to record a remote stop after
	// the pipeline execution context has been cancelled.
	if err := r.controlPlane.Start(context.Background()); err != nil {
		return fmt.Errorf("start portable control plane: %w", err)
	}
	defer r.controlPlane.Stop()
	if err := r.syncEmbeddedControlPlaneEndpoint(); err != nil {
		return fmt.Errorf("sync portable control plane endpoint: %w", err)
	}
	if err := r.waitForControlPlaneReady(); err != nil {
		return fmt.Errorf("portable control plane not ready: %w", err)
	}
	r.createPipelineRun()
	r.updatePortableStatus(flowctlpb.RunStatus_RUN_STATUS_RUNNING, nil)

	ctx, stop := signal.NotifyContext(r.ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := portable.RunWithIdentity(ctx, r.pipeline, r.runID)

	switch {
	case err == nil && ctx.Err() == nil:
		r.updatePortableStatus(flowctlpb.RunStatus_RUN_STATUS_COMPLETED, nil)
		return nil
	case errors.Is(err, context.Canceled) || ctx.Err() != nil:
		r.updatePortableStatus(flowctlpb.RunStatus_RUN_STATUS_STOPPED, nil)
		if err != nil {
			return err
		}
		return ctx.Err()
	default:
		r.updatePortableStatus(flowctlpb.RunStatus_RUN_STATUS_FAILED, err)
		return err
	}
}

// updatePortableStatus deliberately uses an independent bounded context.
// A remote stop cancels r.ctx, but the terminal status must still be persisted.
func (r *PipelineRunner) updatePortableStatus(state flowctlpb.RunStatus, failure error) {
	if r.runID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(ctx, r.controlPlaneEndpoint(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithBlock(),
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "stdio: unable to persist run status: %v\n", err)
		return
	}
	defer conn.Close()

	// Keep raw command output (which may contain secrets) out of the durable
	// run record. The operator receives full diagnostics through stderr.
	var failureRecord string
	if failure != nil {
		record, _ := json.Marshal(map[string]string{
			"driver": "stdio",
			"cause":  "PROCESS_FAILURE",
		})
		failureRecord = string(record)
	}
	_, err = flowctlpb.NewControlPlaneClient(conn).UpdatePipelineRun(ctx,
		&flowctlpb.UpdatePipelineRunRequest{
			RunId:   r.runID,
			Status:  state,
			Metrics: &flowctlpb.RunMetrics{},
			Error:   failureRecord,
		},
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "stdio: unable to persist run status: %v\n", err)
	}
}
