package portable

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/withobsrvr/flowctl/internal/model"
)

func recoveryPipeline(t *testing.T, dir string) *model.Pipeline {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	component := func(id, mode string) model.Component {
		return model.Component{ID: id, Command: []string{exe}, Args: []string{"-test.run=^TestDeliveryHelper$"}, Env: map[string]string{
			"FLOWCTL_TEST_DELIVERY_MODE": mode,
			"FLOWCTL_TEST_DELIVERY_OUT":  filepath.Join(dir, "sink.ndjson"),
		}}
	}
	return &model.Pipeline{
		Metadata: model.Metadata{Name: "post-commit-kill"},
		Spec: model.Spec{Driver: Driver, Delivery: &model.DeliveryWindow{
			Stream: "testnet:fixture", From: 3, Through: 6,
			Checkpoint: &model.DeliveryCheckpoint{Path: filepath.Join(dir, "checkpoint.db"), Revision: "v1"},
		}, Sources: []model.Component{component("source", "source")}, Sinks: []model.Component{component("sink", "sink")}},
	}
}

func TestRecoveryWorker(t *testing.T) {
	dir := os.Getenv("FLOWCTL_TEST_POST_COMMIT")
	if dir == "" {
		return
	}
	writer := commitBarrier{path: filepath.Join(dir, "committed")}
	err := runObserved(context.Background(), recoveryPipeline(t, dir), "killed-run", nil, writer)
	t.Fatalf("expected process to be killed after checkpoint, got %v", err)
}

type commitBarrier struct{ path string }

func (b commitBarrier) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "committed checkpoint through 6") {
		if err := os.WriteFile(b.path, nil, 0600); err != nil {
			return 0, err
		}
		// Sleep, rather than blocking the Go scheduler indefinitely if the
		// coordinator disappears. The test kills this subprocess at the marker.
		time.Sleep(30 * time.Second)
	}
	return len(p), nil
}

func TestRecoveryAfterCheckpointCommit(t *testing.T) {
	if testing.Short() {
		t.Skip("hard-kill subprocess test")
	}
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	log, err := os.Create(filepath.Join(dir, "worker.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close() //nolint:errcheck // diagnostics file
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestRecoveryWorker$")
	cmd.Env = append(os.Environ(), "FLOWCTL_TEST_POST_COMMIT="+dir)
	cmd.Stderr, cmd.Stdout = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var waited bool
	defer func() {
		if !waited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(filepath.Join(dir, "committed")); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			data, _ := os.ReadFile(log.Name())
			t.Fatalf("checkpoint barrier was not reached: %s", data)
		case <-ticker.C:
		}
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var exited *exec.ExitError
	err = cmd.Wait()
	waited = true
	if !errors.As(err, &exited) || exited.Success() {
		t.Fatalf("expected a hard termination, got %v", err)
	}
	p := recoveryPipeline(t, dir)
	s, err := openCheckpoint(p)
	if err != nil {
		t.Fatal(err)
	}
	record := s.record
	s.close()
	if record.Through != 6 || record.RunID != "killed-run" {
		t.Fatalf("reopened checkpoint: %+v", record)
	}
	data, err := os.ReadFile(filepath.Join(dir, "sink.ndjson"))
	if err != nil || string(data) != "{\"key\":3}\n{\"key\":4}\n" {
		t.Fatalf("committed sink contents %q, error %v", data, err)
	}
	for _, component := range []*model.Component{&p.Spec.Sources[0], &p.Spec.Sinks[0]} {
		component.Command = []string{"flowctl-nonexistent-test-stage"}
	}
	if err := RunWithIdentity(context.Background(), p, "covered-rerun"); err != nil {
		t.Fatalf("already-covered window must not start any stage: %v", err)
	}
}

func TestRetryRequiresCheckpointAndReplaySafeSink(t *testing.T) {
	p := checkpointPipeline(t)
	d := p.Spec.Delivery
	d.Retry = &model.DeliveryRetry{Attempts: 2}
	if err := validateDelivery(d); err == nil {
		t.Fatal("retry accepted without replay safety")
	}
	d.Retry.ReplaySafeSink = true
	if err := validateDelivery(d); err != nil {
		t.Fatal(err)
	}
	d.Checkpoint = nil
	if err := validateDelivery(d); err == nil {
		t.Fatal("retry accepted without checkpoint")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitForDeliveryRetry(ctx, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled backoff: %v", err)
	}
}
