package nft

import (
	"context"
	"fmt"
	"slices"
)

// TablePresent reports whether the owned table is in the kernel. The
// local kill switch deletes it without the daemon (ADR-0011), so what the
// agent last applied is not evidence that it is still installed.
func TablePresent(ctx context.Context, runner Runner, table string) (bool, error) {
	if runner == nil {
		runner = ExecRunner{}
	}
	names, err := runner.Tables(ctx)
	if err != nil {
		return false, err
	}
	return slices.Contains(names, Options{Table: table}.table()), nil
}

// Teardown deletes the owned table: the local kill switch. It touches no
// other table and leaves the persisted desired state in place, so the next
// daemon start restores it; stopping enforcement for good means stopping
// the daemon too, and the command that calls this says so (ADR-0011).
func Teardown(ctx context.Context, runner Runner, opts Options) error {
	if runner == nil {
		runner = ExecRunner{}
	}
	if err := runner.Apply(ctx, RenderTeardown(opts)); err != nil {
		return fmt.Errorf("removing the owned table: %w", err)
	}
	return nil
}
