package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/forgeplex/appkit/internal/archcheck"
	"go.yaml.in/yaml/v3"
)

// input describes evidence, never a project accepted for generation. The
// original CLI interprets historical declarations in an isolated checkout.
type input struct {
	Version  int
	Kind     string
	Postgres bool
}

func readInput(dir string) (input, error) {
	data, err := os.ReadFile(filepath.Join(dir, ".appkit.yml"))
	if err != nil {
		return input{}, err
	}
	var h struct {
		Version int
		Kind    string
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&h); err != nil {
		return input{}, err
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return input{}, fmt.Errorf("expected one project declaration")
	}
	if h.Version == 1 {
		if h.Kind == "" {
			h.Kind = archcheck.KindDomain
		}
		if h.Kind != archcheck.KindDomain && h.Kind != archcheck.KindSystem {
			return input{}, fmt.Errorf("invalid historical project kind %q", h.Kind)
		}
		return input{Version: 1, Kind: h.Kind}, nil
	}
	cfg, err := archcheck.LoadConfig(dir)
	if err != nil {
		return input{}, err
	}
	return input{Version: cfg.Version, Kind: cfg.Kind, Postgres: cfg.Project.Postgres}, nil
}
