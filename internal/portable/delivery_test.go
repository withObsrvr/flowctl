package portable

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/withobsrvr/flowctl/internal/model"
)

func TestBoundedDeliveryPipeline(t *testing.T) {
	for _, tc := range []struct {
		name             string
		source           string
		sink             string
		wantReceiptError bool
	}{
		{name: "committed", source: "source", sink: "sink"},
		{name: "zero-output committed", source: "empty", sink: "sink"},
		{name: "exit zero without sink receipt", source: "source", sink: "no-receipt", wantReceiptError: true},
		{name: "exit zero without source receipt", source: "no-source-receipt", sink: "sink", wantReceiptError: true},
		{name: "stale attempt", source: "source", sink: "stale", wantReceiptError: true},
		{name: "wrong stream", source: "source", sink: "wrong-stream", wantReceiptError: true},
		{name: "partial range", source: "source", sink: "partial", wantReceiptError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "durable-sink.ndjson")
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			component := func(id, mode string) model.Component {
				return model.Component{ID: id, Command: []string{exe}, Args: []string{"-test.run=^TestDeliveryHelper$"}, Env: map[string]string{
					"FLOWCTL_TEST_DELIVERY_MODE": mode, "FLOWCTL_TEST_DELIVERY_OUT": dst,
					"FLOWCTL_DELIVERY_STREAM": "must-not-override",
				}}
			}
			p := &model.Pipeline{Spec: model.Spec{
				Driver: Driver, Delivery: &model.DeliveryWindow{Stream: "testnet:fixture", From: 3, Through: 6},
				Sources: []model.Component{component("fixture", tc.source)},
				Sinks:   []model.Component{component("store", tc.sink)},
			}}
			err = RunWithIdentity(context.Background(), p, "attempt-test")
			if tc.wantReceiptError {
				if !errors.Is(err, ErrDeliveryReceipt) {
					t.Fatalf("expected receipt failure, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(dst)
			if err != nil {
				t.Fatal(err)
			}
			want := "{\"key\":3}\n{\"key\":4}\n"
			if tc.source == "empty" {
				want = ""
			}
			if string(data) != want {
				t.Fatalf("committed records = %q, want %q", data, want)
			}
		})
	}
}

func TestDeliveryHelper(t *testing.T) {
	mode := os.Getenv("FLOWCTL_TEST_DELIVERY_MODE")
	if mode == "" {
		return
	}
	// Exiting explicitly keeps the test runner's PASS banner out of data stdout.
	if err := deliveryFixture(mode); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func deliveryFixture(mode string) error {
	from, err := strconv.ParseUint(os.Getenv("FLOWCTL_DELIVERY_FROM"), 10, 64)
	if err != nil {
		return err
	}
	through, err := strconv.ParseUint(os.Getenv("FLOWCTL_DELIVERY_THROUGH"), 10, 64)
	if err != nil {
		return err
	}
	if os.Getenv("FLOWCTL_DELIVERY_STREAM") != "testnet:fixture" {
		return errors.New("injected stream is wrong")
	}
	r := deliveryReceipt{Schema: deliverySchema, Kind: "source_complete",
		RunID: os.Getenv("FLOWCTL_RUN_ID"), ComponentID: os.Getenv("FLOWCTL_COMPONENT_ID"),
		Stream: "testnet:fixture", From: from, Through: through}
	switch mode {
	case "source", "no-source-receipt":
		if _, err := fmt.Fprint(os.Stdout, "{\"key\":3}\n{\"key\":4}\n"); err != nil {
			return err
		}
		if mode == "no-source-receipt" {
			return nil
		}
	case "empty":
		// Successful end of a window where every event was filtered.
	default:
		r.Kind = "sink_committed"
		f, err := os.Create(os.Getenv("FLOWCTL_TEST_DELIVERY_OUT"))
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(f, os.Stdin)
		err = errors.Join(copyErr, f.Sync(), f.Close())
		if err != nil {
			return err
		}
		switch mode {
		case "no-receipt":
			return nil
		case "stale":
			r.RunID = "earlier-attempt"
		case "wrong-stream":
			r.Stream = "pubnet:fixture"
		case "partial":
			r.Through--
		}
	}
	payload, err := json.Marshal(r)
	if err != nil {
		return err
	}
	path := os.Getenv("FLOWCTL_DELIVERY_RECEIPT")
	if err := os.WriteFile(path+".tmp", payload, 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
