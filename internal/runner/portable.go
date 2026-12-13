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
// Opt-in bounded delivery can verify receipts and resume from a local checkpoint.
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
	reporter, err := newPortableReporter(r)
	if err != nil {
		r.updatePortableStatus(flowctlpb.RunStatus_RUN_STATUS_FAILED, err, nil)
		return err
	}
	defer reporter.Close()
	r.updatePortableStatus(flowctlpb.RunStatus_RUN_STATUS_RUNNING, nil, reporter.Pulse())

	// Keep the control plane's TTL fresh for tools that do not implement
	// nebu.status.v1. The observer handles extra progress when available.
	stopPulse := make(chan struct{})
	pulseDone := make(chan struct{})
	go func() {
		defer close(pulseDone)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopPulse:
				return
			case <-ticker.C:
				metrics := reporter.Pulse()
				r.updatePortableStatus(flowctlpb.RunStatus_RUN_STATUS_RUNNING, nil, metrics)
			}
		}
	}()

	ctx, stop := signal.NotifyContext(r.ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	err = portable.RunObserved(ctx, r.pipeline, r.runID, reporter.Observe)
	close(stopPulse)
	<-pulseDone
	metrics := reporter.Pulse()

	switch {
	case err == nil && ctx.Err() == nil:
		r.updatePortableStatus(flowctlpb.RunStatus_RUN_STATUS_COMPLETED, nil, metrics)
		return nil
	case errors.Is(err, context.Canceled) || ctx.Err() != nil:
		r.updatePortableStatus(flowctlpb.RunStatus_RUN_STATUS_STOPPED, nil, metrics)
		if err != nil {
			return err
		}
		return ctx.Err()
	default:
		r.updatePortableStatus(flowctlpb.RunStatus_RUN_STATUS_FAILED, err, metrics)
		return err
	}
}

// updatePortableStatus deliberately uses an independent bounded context.
// A remote stop cancels r.ctx, but the terminal status must still be persisted.
func (r *PipelineRunner) updatePortableStatus(state flowctlpb.RunStatus, failure error, metrics *flowctlpb.RunMetrics) {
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
		cause := "PROCESS_FAILURE"
		if errors.Is(failure, portable.ErrDeliveryReceipt) {
			cause = "DELIVERY_UNCONFIRMED"
		} else if errors.Is(failure, portable.ErrCheckpoint) {
			cause = "CHECKPOINT_FAILURE"
		}
		record, _ := json.Marshal(map[string]string{
			"driver": "stdio",
			"cause":  cause,
		})
		failureRecord = string(record)
	}
	if metrics == nil {
		metrics = &flowctlpb.RunMetrics{}
	}
	_, err = flowctlpb.NewControlPlaneClient(conn).UpdatePipelineRun(ctx,
		&flowctlpb.UpdatePipelineRunRequest{
			RunId:   r.runID,
			Status:  state,
			Metrics: metrics,
			Error:   failureRecord,
		},
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "stdio: unable to persist run status: %v\n", err)
	}
}
