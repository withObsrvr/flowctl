package portable

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/withobsrvr/flowctl/internal/model"
)

const (
	deliverySchema  = "flowctl.delivery.v1"
	maxReceiptBytes = 16 << 10
)

var ErrDeliveryReceipt = errors.New("bounded delivery not confirmed")

// deliveryAttempt ties two independent terminal receipts to one bounded run.
type deliveryAttempt struct {
	window    model.DeliveryWindow
	runID     string
	directory string
}

type deliveryReceipt struct {
	Schema      string `json:"_schema"`
	Kind        string `json:"kind"`
	RunID       string `json:"run_id"`
	ComponentID string `json:"component_id"`
	Stream      string `json:"stream"`
	From        uint64 `json:"from"`
	Through     uint64 `json:"through"`
}

func validateDelivery(window *model.DeliveryWindow) error {
	if window == nil {
		return nil
	}
	if !validDeliveryIdentity(window.Stream) {
		return errors.New("delivery.stream must contain 1–200 letters, digits, or ./_:- characters")
	}
	if c := window.Checkpoint; c != nil {
		if strings.TrimSpace(c.Path) == "" || !validDeliveryIdentity(c.Revision) {
			return errors.New("delivery.checkpoint requires a local path and a revision identifier")
		}
	}
	if r := window.Retry; r != nil {
		if window.Checkpoint == nil || !r.ReplaySafeSink || r.Attempts < 2 || r.Attempts > 5 {
			return errors.New("delivery.retry requires a checkpoint, replay_safe_sink: true, and 2–5 attempts")
		}
	}
	if window.From == 0 || window.Through < window.From {
		return errors.New("delivery requires 0 < from <= through")
	}
	return nil
}

func validDeliveryIdentity(value string) bool {
	if value == "" || len(value) > 200 {
		return false
	}
	for _, r := range value {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("./_:-", r)) {
			return false
		}
	}
	return true
}

func newDeliveryAttempt(window model.DeliveryWindow, runID string) (*deliveryAttempt, error) {
	dir, err := os.MkdirTemp("", "flowctl-delivery-")
	if err != nil {
		return nil, fmt.Errorf("create delivery receipt directory: %w", err)
	}
	return &deliveryAttempt{window: window, runID: runID, directory: dir}, nil
}

func (a *deliveryAttempt) close() { _ = os.RemoveAll(a.directory) }

func (a *deliveryAttempt) receiptPath(kind string) string {
	return filepath.Join(a.directory, kind+".json")
}

func (a *deliveryAttempt) endpointEnv(kind string) []string {
	return []string{
		"FLOWCTL_DELIVERY_RUN_ID=" + a.runID,
		"FLOWCTL_DELIVERY_STREAM=" + a.window.Stream,
		"FLOWCTL_DELIVERY_FROM=" + strconv.FormatUint(a.window.From, 10),
		"FLOWCTL_DELIVERY_THROUGH=" + strconv.FormatUint(a.window.Through, 10),
		"FLOWCTL_DELIVERY_RECEIPT=" + a.receiptPath(kind),
	}
}

func stripDeliveryEnv(env []string) []string {
	keep := env[:0]
	for _, e := range env {
		key, _, _ := strings.Cut(e, "=")
		if !strings.HasPrefix(strings.ToUpper(key), "FLOWCTL_DELIVERY_") {
			keep = append(keep, e)
		}
	}
	return keep
}

func (a *deliveryAttempt) verify(kind, componentID string) error {
	fail := func(reason string) error {
		return fmt.Errorf("%w: %q %s receipt %s", ErrDeliveryReceipt, componentID, kind, reason)
	}
	path := a.receiptPath(kind)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return fail("missing or not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return fail("cannot be read")
	}
	defer f.Close() //nolint:errcheck // read-only
	data, err := io.ReadAll(io.LimitReader(f, maxReceiptBytes+1))
	if err != nil || len(data) > maxReceiptBytes {
		return fail("cannot be read within the size limit")
	}
	var r deliveryReceipt
	if err := json.Unmarshal(data, &r); err != nil {
		return fail("is not a single JSON object")
	}
	want := deliveryReceipt{Schema: deliverySchema, Kind: kind, RunID: a.runID, ComponentID: componentID,
		Stream: a.window.Stream, From: a.window.From, Through: a.window.Through}
	if r != want {
		return fail("does not match this component, attempt, and complete source window")
	}
	return nil
}
