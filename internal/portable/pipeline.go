// Package portable provides an opt-in, process-only NDJSON execution driver.
// It does not replace flowctl's existing gRPC process and container runtimes.
package portable

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/withobsrvr/flowctl/internal/model"
)

// Driver identifies the lightweight, linear stdin/stdout execution mode.
const Driver = "stdio"

// Stage is a standalone executable participating in a pipeline.
type Stage struct {
	ID          string
	Command     []string
	Args        []string
	Env         map[string]string
	InputTypes  []string
	OutputTypes []string
}

// Stages validates an intentionally limited pipeline topology without invoking
// any executables or network services.
func Stages(p *model.Pipeline) ([]Stage, error) {
	if p == nil {
		return nil, errors.New("nil pipeline")
	}
	if p.Spec.Driver != Driver {
		return nil, fmt.Errorf("unsupported portable driver %q", p.Spec.Driver)
	}
	if err := validateDelivery(p.Spec.Delivery); err != nil {
		return nil, err
	}
	if len(p.Spec.Sources) != 1 {
		return nil, fmt.Errorf("stdio driver requires exactly one source; got %d", len(p.Spec.Sources))
	}
	if len(p.Spec.Sinks) != 1 {
		return nil, fmt.Errorf("stdio driver requires exactly one sink; got %d", len(p.Spec.Sinks))
	}
	if len(p.Spec.Pipelines) != 0 {
		return nil, errors.New("stdio driver does not support nested pipelines")
	}
	if p.Spec.RegistrationOnly {
		return nil, errors.New("stdio driver does not support registrationOnly")
	}

	all := make([]model.Component, 0, 2+len(p.Spec.Processors))
	all = append(all, p.Spec.Sources...)
	all = append(all, p.Spec.Processors...)
	all = append(all, p.Spec.Sinks...)
	seen := make(map[string]bool, len(all))
	stages := make([]Stage, 0, len(all))
	for _, c := range all {
		if c.ID == "" || seen[c.ID] {
			return nil, fmt.Errorf("component IDs must be nonempty and unique: %q", c.ID)
		}
		seen[c.ID] = true
		if len(c.Command) == 0 || strings.TrimSpace(c.Command[0]) == "" {
			return nil, fmt.Errorf("component %s requires command (OCI images are not supported by stdio)", c.ID)
		}
		if c.Image != "" {
			return nil, fmt.Errorf("component %s cannot set image with stdio driver", c.ID)
		}
		if c.Replicas > 1 {
			return nil, fmt.Errorf("component %s cannot use replicas with stdio driver", c.ID)
		}
		if len(c.Inputs) > 1 || len(c.DependsOn) > 0 {
			return nil, fmt.Errorf("component %s: stdio supports only a linear chain; no explicit DAG edges", c.ID)
		}
		stages = append(stages, Stage{
			ID: c.ID, Command: c.Command, Args: c.Args, Env: c.Env,
			InputTypes: c.InputEventTypes, OutputTypes: c.OutputEventTypes,
		})
	}
	for i := 1; i < len(stages); i++ {
		if err := checkEdge(stages[i-1].ID, stages[i-1].OutputTypes, stages[i].ID, stages[i].InputTypes); err != nil {
			return nil, err
		}
	}
	return stages, nil
}

// Run executes one source -> zero or more transforms -> one sink.
// All stages are concurrent; bounded OS pipes provide backpressure.
// With delivery enabled, success also requires exact source and sink receipts.
// Otherwise, zero exits do not imply durable delivery.
func Run(ctx context.Context, p *model.Pipeline) error {
	return RunWithIdentity(ctx, p, "")
}

// RunWithIdentity uses the control plane's run ID when one is provided.
// Standalone execution generates its own run identity.
func RunWithIdentity(ctx context.Context, p *model.Pipeline, runID string) error {
	return RunObserved(ctx, p, runID, nil)
}

// RunObserved executes the portable pipeline and emits stage lifecycle plus
// validated nebu.status.v1 observations. It never touches stdout.
func RunObserved(ctx context.Context, p *model.Pipeline, runID string, observe Observer) error {
	return runObserved(ctx, p, runID, observe, os.Stderr)
}

var errStageExited = errors.New("stdio stage exited unsuccessfully")

// status is separated from stage/data output so the caller can capture
// checkpoint and retry decisions without intercepting child process pipes.
func runObserved(ctx context.Context, p *model.Pipeline, runID string, observe Observer, status io.Writer) error {
	stages, err := Stages(p)
	if err != nil {
		return err
	}
	if runID == "" {
		runID = uuid.NewString()
	}
	if p.Spec.Delivery == nil {
		return runStages(ctx, stages, runID, observe, nil, runID)
	}
	window := *p.Spec.Delivery
	var checkpoint *checkpointStore
	if window.Checkpoint != nil {
		checkpoint, err = openCheckpoint(p)
		if err != nil {
			return err
		}
		defer checkpoint.close()
		if err := ctx.Err(); err != nil {
			return err
		}
		var work bool
		window, work = checkpoint.resume(window)
		if !work {
			fmt.Fprintf(status, "stdio: already committed through %d; no stages started\n", checkpoint.record.Through)
			return nil
		}
		fmt.Fprintf(status, "stdio: processing source positions %d..%d\n", window.From, window.Through)
	}
	attempts := 1
	if window.Retry != nil {
		attempts = window.Retry.Attempts
	}
	for n := 1; n <= attempts; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		attemptID := runID // preserve receipt compatibility for one-attempt runs
		if attempts > 1 {
			attemptID = uuid.NewString()
			fmt.Fprintf(status, "stdio: delivery attempt %d/%d\n", n, attempts)
		}
		err = runStages(ctx, stages, runID, observe, &window, attemptID)
		if err == nil {
			break
		}
		if n == attempts || !(errors.Is(err, errStageExited) || errors.Is(err, ErrDeliveryReceipt)) {
			return err
		}
		fmt.Fprintln(status, "stdio: delivery attempt failed; retrying uncheckpointed window")
		if err := waitForDeliveryRetry(ctx, n); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if checkpoint != nil {
		if err := checkpoint.commit(window, runID); err != nil {
			return err
		}
		fmt.Fprintf(status, "stdio: committed checkpoint through %d\n", window.Through)
	}
	return nil
}

func waitForDeliveryRetry(ctx context.Context, failedAttempt int) error {
	timer := time.NewTimer(time.Duration(failedAttempt) * 250 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func runStages(ctx context.Context, stages []Stage, runID string, observe Observer, window *model.DeliveryWindow, attemptID string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var delivery *deliveryAttempt
	if window != nil {
		var err error
		delivery, err = newDeliveryAttempt(*window, attemptID)
		if err != nil {
			return err
		}
		defer delivery.close()
	}
	var statusFiles []statusFile
	if observe != nil {
		statusDir, err := os.MkdirTemp("", "flowctl-status-")
		if err != nil {
			return fmt.Errorf("create processor status directory: %w", err)
		}
		defer os.RemoveAll(statusDir)
		statusFiles = make([]statusFile, len(stages))
		for i, stage := range stages {
			statusFiles[i] = statusFile{
				componentID: stage.ID,
				path:        filepath.Join(statusDir, fmt.Sprintf("stage-%d.ndjson", i)),
			}
		}
	}
	cmds := make([]*exec.Cmd, len(stages))
	readers := make([]*os.File, 0, len(stages)-1)
	writers := make([]*os.File, 0, len(stages)-1)
	closePipes := func() {
		for _, f := range readers {
			_ = f.Close()
		}
		for _, f := range writers {
			_ = f.Close()
		}
	}
	defer closePipes()

	for i, s := range stages {
		args := append(append([]string{}, s.Command[1:]...), s.Args...)
		cmd := exec.CommandContext(ctx, s.Command[0], args...)
		cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
		cmd.WaitDelay = 3 * time.Second
		cmd.Stderr = os.Stderr
		cmd.Env = os.Environ()
		for k, v := range s.Env {
			if !validEnvName(k) {
				return fmt.Errorf("invalid environment key for %s: %q", s.ID, k)
			}
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		// Runtime-managed identity must take precedence over user configuration.
		cmd.Env = append(cmd.Env,
			"FLOWCTL_RUN_ID="+runID,
			"NEBU_RUN_ID="+runID,
			"FLOWCTL_COMPONENT_ID="+s.ID,
			"NEBU_COMPONENT_ID="+s.ID,
		)
		if observe != nil {
			// This opt-in nebu environment convention is ignored by ordinary
			// Unix tools. Status is separate from the data stream.
			cmd.Env = append(cmd.Env, "NEBU_STATUS_FILE="+statusFiles[i].path)
		}
		if delivery != nil {
			cmd.Env = stripDeliveryEnv(cmd.Env)
			switch i {
			case 0:
				cmd.Env = append(cmd.Env, delivery.endpointEnv("source_complete")...)
			case len(stages) - 1:
				cmd.Env = append(cmd.Env, delivery.endpointEnv("sink_committed")...)
			}
		}
		cmds[i] = cmd
	}

	for i := 0; i < len(stages)-1; i++ {
		r, w, err := os.Pipe()
		if err != nil {
			return fmt.Errorf("create pipe %d: %w", i, err)
		}
		readers = append(readers, r)
		writers = append(writers, w)
		cmds[i].Stdout = w
		cmds[i+1].Stdin = r
	}
	// The sink's output is not part of the flowctl CLI's output protocol.
	cmds[len(cmds)-1].Stdout = io.Discard

	// Start consumers first so their inputs are ready when upstream starts.
	started := make([]bool, len(cmds))
	for i := len(cmds) - 1; i >= 0; i-- {
		if err := cmds[i].Start(); err != nil {
			cancel()
			if observe != nil {
				observe(Observation{ComponentID: stages[i].ID, Kind: "exited", Err: err})
			}
			for j, yes := range started {
				if yes {
					waitErr := cmds[j].Wait()
					if observe != nil {
						observe(Observation{ComponentID: stages[j].ID, Kind: "cancelled", Err: waitErr})
					}
				}
			}
			return fmt.Errorf("start component %s: %w", stages[i].ID, err)
		}
		started[i] = true
		if observe != nil {
			observe(Observation{ComponentID: stages[i].ID, Kind: "started", PID: cmds[i].Process.Pid})
		}
		fmt.Fprintf(os.Stderr, "stdio: started %s (pid %d)\n", stages[i].ID, cmds[i].Process.Pid)
	}

	// The parent must not keep pipe handles open: otherwise EOF never arrives.
	closePipes()

	var stopPolling chan struct{}
	var pollingDone chan struct{}
	if observe != nil {
		stopPolling = make(chan struct{})
		pollingDone = make(chan struct{})
		go func() {
			defer close(pollingDone)
			ticker := time.NewTicker(300 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-stopPolling:
					for i := range statusFiles {
						if err := statusFiles[i].pollStatus(runID, observe); err != nil {
							observe(Observation{ComponentID: statusFiles[i].componentID, Kind: "status_error", Err: err})
						}
					}
					return
				case <-ticker.C:
					for i := range statusFiles {
						if err := statusFiles[i].pollStatus(runID, observe); err != nil {
							observe(Observation{ComponentID: statusFiles[i].componentID, Kind: "status_error", Err: err})
						}
					}
				}
			}
		}()
	}
	type result struct {
		id  string
		err error
	}
	results := make(chan result, len(cmds))
	for i, c := range cmds {
		go func(id string, cmd *exec.Cmd) {
			results <- result{id, cmd.Wait()}
		}(stages[i].ID, c)
	}
	var first error
	exits := make([]result, 0, len(cmds))
	for range cmds {
		res := <-results
		exits = append(exits, res)
		if res.err != nil && first == nil {
			if ctx.Err() != nil {
				first = fmt.Errorf("component %s interrupted: %w", res.id, ctx.Err())
			} else {
				var exit *exec.ExitError
				if errors.As(res.err, &exit) {
					first = fmt.Errorf("%w: component %s failed: %w", errStageExited, res.id, res.err)
				} else {
					first = fmt.Errorf("component %s failed: %w", res.id, res.err)
				}
			}
			cancel()
		}
	}
	if observe != nil {
		close(stopPolling)
		<-pollingDone
		for _, res := range exits {
			kind := "exited"
			if ctx.Err() != nil {
				kind = "cancelled"
			}
			observe(Observation{ComponentID: res.id, Kind: kind, Err: res.err})
		}
	}
	if first != nil {
		return first
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if delivery != nil {
		if err := delivery.verify("source_complete", stages[0].ID); err != nil {
			return err
		}
		if err := delivery.verify("sink_committed", stages[len(stages)-1].ID); err != nil {
			return err
		}
	}
	return nil
}

func validEnvName(s string) bool {
	if s == "" {
		return false
	}
	for i, c := range s {
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') ||
			c == '_' || (i > 0 && c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}
