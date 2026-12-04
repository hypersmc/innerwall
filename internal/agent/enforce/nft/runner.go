package nft

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Runner executes nft scripts. Apply hands one script to `nft -f`, which
// commits the whole script as a single transaction: on any error the
// kernel's ruleset is exactly what it was before. List returns the owned
// table as nft prints it, for diagnostics and tests. Tables returns the
// names of the inet tables the kernel holds, which is how the agent tells
// whether its own is still there. Inspect reads back what the kernel
// holds of the owned table: whether it exists, its layout marker, its
// chains, the generation of every set its generation map records, and the
// revision, mode and activation instant of every direction its direction
// map records. None
// of the reads changes anything, and none reads another table's content.
type Runner interface {
	Apply(ctx context.Context, script string) error
	List(ctx context.Context, table string) (string, error)
	Tables(ctx context.Context) ([]string, error)
	Inspect(ctx context.Context, table string) (Installed, error)
}

// ExecRunner runs the nft binary.
type ExecRunner struct {
	// Binary is the nft executable; "nft" on PATH when empty.
	Binary string
}

var _ Runner = ExecRunner{}

func (r ExecRunner) binary() string {
	if r.Binary != "" {
		return r.Binary
	}
	return "nft"
}

// Apply implements Runner.
func (r ExecRunner) Apply(ctx context.Context, script string) error {
	cmd := exec.CommandContext(ctx, r.binary(), "-f", "-") //nolint:gosec // the binary is operator configuration, the script is ours
	cmd.Stdin = strings.NewReader(script)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("nft: applying ruleset: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// List implements Runner.
func (r ExecRunner) List(ctx context.Context, table string) (string, error) {
	cmd := exec.CommandContext(ctx, r.binary(), "list", "table", "inet", table) //nolint:gosec // the binary is operator configuration
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("nft: listing table %s: %w: %s", table, err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// Tables implements Runner.
func (r ExecRunner) Tables(ctx context.Context) ([]string, error) {
	cmd := exec.CommandContext(ctx, r.binary(), "list", "tables", "inet") //nolint:gosec // the binary is operator configuration
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("nft: listing tables: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parseTables(stdout.String()), nil
}

// Inspect implements Runner. It reads the inet tables, then the owned
// table's chains, then its generation map and its direction map, each
// with `nft -j`, whose
// output is the stable form to parse. A table that is absent reads as
// absent; one without the map reads as having none, which is also what a
// table deleted between the reads looks like, and either way the next
// apply builds the table whole.
func (r ExecRunner) Inspect(ctx context.Context, table string) (Installed, error) {
	out, err := r.json(ctx, "list", "tables", "inet")
	if err != nil {
		return Installed{}, err
	}
	inst, err := parseTablesJSON(out, table)
	if err != nil || !inst.Present {
		return inst, err
	}
	out, err = r.json(ctx, "list", "chains", "inet")
	if err != nil {
		return Installed{}, err
	}
	if inst.Chains, err = parseChainsJSON(out, table); err != nil {
		return Installed{}, err
	}
	out, err = r.json(ctx, "list", "map", "inet", table, GenerationMap)
	if errors.Is(err, errNoSuchObject) {
		return inst, nil
	}
	if err != nil {
		return Installed{}, err
	}
	inst.HasGenerations = true
	if inst.Generations, err = parseGenerationsJSON(out); err != nil {
		return Installed{}, err
	}
	out, err = r.json(ctx, "list", "map", "inet", table, DirectionMap)
	if errors.Is(err, errNoSuchObject) {
		return inst, nil
	}
	if err != nil {
		return Installed{}, err
	}
	inst.HasDirections = true
	if inst.Directions, err = parseDirectionsJSON(out); err != nil {
		return Installed{}, err
	}
	return inst, nil
}

// errNoSuchObject marks an nft read that named an object the kernel does
// not hold.
var errNoSuchObject = errors.New("nft: no such object")

// json runs `nft -j` with args and returns what it printed.
func (r ExecRunner) json(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, r.binary(), append([]string{"-j"}, args...)...) //nolint:gosec // the binary is operator configuration, the arguments are ours
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if strings.Contains(msg, "No such file or directory") {
			return nil, fmt.Errorf("%w: nft %s: %s", errNoSuchObject, strings.Join(args, " "), msg)
		}
		return nil, fmt.Errorf("nft: %s: %w: %s", strings.Join(args, " "), err, msg)
	}
	return stdout.Bytes(), nil
}

// parseTables reads the names out of `nft list tables inet`, one
// "table inet <name>" per line.
func parseTables(out string) []string {
	var names []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 3 && f[0] == "table" && f[1] == "inet" {
			names = append(names, f[2])
		}
	}
	return names
}
