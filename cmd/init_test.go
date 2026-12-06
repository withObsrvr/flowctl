package cmd

import (
	"bufio"
	"bytes"
	"strings"
	"testing"
)

func TestPromptNetworkDefaultsToTestnet(t *testing.T) {
	previous := wizardOut
	t.Cleanup(func() { wizardOut = previous })
	var output bytes.Buffer
	wizardOut = &output

	if got := promptNetwork(bufio.NewReader(strings.NewReader("\n"))); got != "testnet" {
		t.Fatalf("empty network selection = %q, want testnet", got)
	}
}

func TestResolveInitPreset(t *testing.T) {
	tests := []struct {
		preset      string
		wantNetwork string
		wantDest    string
		wantErr     bool
	}{
		{preset: "testnet-duckdb", wantNetwork: "testnet", wantDest: "duckdb"},
		{preset: "testnet-postgres", wantNetwork: "testnet", wantDest: "postgres"},
		{preset: "mainnet-duckdb", wantNetwork: "mainnet", wantDest: "duckdb"},
		{preset: "mainnet-postgres", wantNetwork: "mainnet", wantDest: "postgres"},
		{preset: "unknown", wantErr: true},
	}

	for _, tt := range tests {
		network, dest, err := resolveInitPreset(tt.preset)
		if tt.wantErr {
			if err == nil {
				t.Fatalf("expected error for preset %q", tt.preset)
			}
			continue
		}
		if err != nil {
			t.Fatalf("unexpected error for preset %q: %v", tt.preset, err)
		}
		if network != tt.wantNetwork || dest != tt.wantDest {
			t.Fatalf("preset %q resolved to %s/%s, want %s/%s", tt.preset, network, dest, tt.wantNetwork, tt.wantDest)
		}
	}
}

func TestGenerateIntentUsesArchiveRPCForMainnet(t *testing.T) {
	intent := generateIntent("stellar-pipeline", "stellar-ledger", "duckdb", "mainnet", "123", "", "stellar")

	spec, ok := intent["spec"].(map[string]interface{})
	if !ok {
		t.Fatalf("spec missing or wrong type")
	}

	sources, ok := spec["sources"].([]map[string]interface{})
	if !ok || len(sources) != 1 {
		t.Fatalf("expected one source, got %#v", spec["sources"])
	}

	config, ok := sources[0]["config"].(map[string]interface{})
	if !ok {
		t.Fatalf("source config missing or wrong type")
	}

	got, _ := config["rpc_endpoint"].(string)
	want := "https://archive-rpc.lightsail.network"
	if got != want {
		t.Fatalf("expected mainnet rpc_endpoint %q, got %q", want, got)
	}
}

func TestGenerateIntentUsesCurrentRawLedgerSource(t *testing.T) {
	intent := generateIntent("stellar-pipeline", "stellar-ledger", "duckdb", "testnet", "123", "", "stellar")
	spec, ok := intent["spec"].(map[string]interface{})
	if !ok {
		t.Fatalf("spec missing or wrong type")
	}
	sources, ok := spec["sources"].([]map[string]interface{})
	if !ok || len(sources) != 1 {
		t.Fatalf("expected one source, got %#v", spec["sources"])
	}
	if got, want := sources[0]["type"], defaultRawLedgerSourceType; got != want {
		t.Fatalf("source type = %v, want %s", got, want)
	}
}

func TestGenerateIntentConfiguresContractEventsProcessorForProcessRunner(t *testing.T) {
	intent := generateIntent("stellar-pipeline", "stellar-ledger", "duckdb", "testnet", "123", "", "stellar")
	spec, ok := intent["spec"].(map[string]interface{})
	if !ok {
		t.Fatalf("spec missing or wrong type")
	}
	processors, ok := spec["processors"].([]map[string]interface{})
	if !ok || len(processors) != 1 {
		t.Fatalf("expected one processor, got %#v", spec["processors"])
	}
	env, ok := processors[0]["env"].(map[string]string)
	if !ok {
		t.Fatalf("processor env missing or wrong type: %#v", processors[0]["env"])
	}
	if env["COMPONENT_ID"] != "contract-events" {
		t.Errorf("COMPONENT_ID = %q, want contract-events", env["COMPONENT_ID"])
	}
	if env["PORT"] != ":50054" {
		t.Errorf("PORT = %q, want :50054", env["PORT"])
	}
}
