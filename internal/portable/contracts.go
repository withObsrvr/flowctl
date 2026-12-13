package portable

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"
)

const maxDescriptionBytes = 1 << 20

// Description summarizes the stable fields in a Nebu --describe-json envelope.
type Description struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Type         string `json:"type"`
	Version      string `json:"version"`
	OutputSchema string `json:"output_schema,omitempty"`
}

// Discover runs metadata probes only for explicitly selected, trusted stages.
// Runtime flags and env overrides are intentionally not supplied to the probes.
func Discover(ctx context.Context, stages []Stage, ids []string) ([]Description, error) {
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || selected[id] {
			return nil, fmt.Errorf("discovery stage IDs must be nonempty and unique: %q", id)
		}
		selected[id] = true
	}
	known := make(map[string]bool, len(stages))
	for _, s := range stages {
		known[s.ID] = true
	}
	for _, id := range ids {
		if !known[id] {
			return nil, fmt.Errorf("unknown discovery stage %q", id)
		}
	}
	outputs := make([][]string, len(stages))
	out := make([]Description, 0, len(ids))
	for i, s := range stages {
		outputs[i] = s.OutputTypes
		if !selected[s.ID] {
			continue
		}
		if len(s.Command) != 1 {
			return nil, fmt.Errorf("stage %q discovery requires a direct executable as its only command element", s.ID)
		}
		want := "transform"
		if i == 0 {
			want = "origin"
		} else if i == len(stages)-1 {
			want = "sink"
		}
		d, err := describe(ctx, s.ID, s.Command[0], want)
		if err != nil {
			return nil, err
		}
		if d.OutputSchema != "" && want != "sink" {
			if len(s.OutputTypes) != 0 && !slices.Contains(s.OutputTypes, d.OutputSchema) {
				return nil, fmt.Errorf("stage %q reports schema %q outside its declared outputs", s.ID, d.OutputSchema)
			}
			// A matching description confirms at least this one output. Preserve
			// additional configured types so they are still checked downstream.
			if len(s.OutputTypes) == 0 {
				outputs[i] = []string{d.OutputSchema}
			}
		}
		out = append(out, d)
	}
	for i := 1; i < len(stages); i++ {
		if err := checkEdge(stages[i-1].ID, outputs[i-1], stages[i].ID, stages[i].InputTypes); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func describe(parent context.Context, id, executable, want string) (Description, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "--describe-json")
	cmd.Env = []string{}
	cmd.WaitDelay = time.Second
	var w limitedDescription
	cmd.Stdout = &w
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return Description{}, fmt.Errorf("stage %q description interrupted: %w", id, ctx.Err())
		}
		if w.overflow {
			return Description{}, fmt.Errorf("stage %q description exceeds %d bytes", id, maxDescriptionBytes)
		}
		return Description{}, fmt.Errorf("stage %q --describe-json failed: %w", id, err)
	}
	return parseDescription(id, want, w.data)
}

type limitedDescription struct {
	data     []byte
	overflow bool
}

func (w *limitedDescription) Write(p []byte) (int, error) {
	if len(p) > maxDescriptionBytes-len(w.data) {
		w.overflow = true
		return 0, errors.New("processor description too large")
	}
	w.data = append(w.data, p...)
	return len(p), nil
}

func parseDescription(id, want string, data []byte) (Description, error) {
	var wire struct {
		Name        string
		Type        string
		Version     string
		Description string
		Schema      struct {
			ID string `json:"id"`
		}
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return Description{}, fmt.Errorf("stage %q did not return a single JSON description", id)
	}
	if strings.TrimSpace(wire.Name) == "" || strings.TrimSpace(wire.Version) == "" || strings.TrimSpace(wire.Description) == "" {
		return Description{}, fmt.Errorf("stage %q description requires name, version, and description", id)
	}
	if wire.Type != want {
		return Description{}, fmt.Errorf("stage %q description type %q does not match pipeline role %q", id, wire.Type, want)
	}
	return Description{ID: id, Name: wire.Name, Type: wire.Type, Version: wire.Version, OutputSchema: wire.Schema.ID}, nil
}

func checkEdge(from string, outputs []string, to string, inputs []string) error {
	if len(inputs) == 0 {
		return nil // unspecified, not proven compatible
	}
	for _, output := range outputs {
		if !slices.Contains(inputs, output) {
			return fmt.Errorf("stdio stages %q -> %q: output schema %q is not accepted", from, to, output)
		}
	}
	return nil
}
