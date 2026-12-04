package nft

import (
	"context"

	"github.com/innerwall-dev/innerwall/internal/agent/enforce"
)

// GatedRunner is a Runner whose kernel writes go through only while its
// writer holds the gate (enforce.Gate). Reads pass through: either path
// may read the kernel at any time.
type GatedRunner struct {
	Runner
	Gate   *enforce.Gate
	Writer enforce.Writer
}

// Apply implements Runner.
func (g GatedRunner) Apply(ctx context.Context, script string) error {
	if err := g.Gate.Check(g.Writer); err != nil {
		return err
	}
	return g.Runner.Apply(ctx, script)
}
