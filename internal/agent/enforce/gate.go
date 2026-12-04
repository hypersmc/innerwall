package enforce

import (
	"errors"
	"fmt"
	"sync"
)

// Writer names one of the agent's two paths that can write the kernel:
// the per-workload policy path (PolicyUpdate) and the desired-state path
// (DesiredUpdate, ADR-0024).
type Writer uint8

// The writers.
const (
	// WriterNone holds the gate before either path has restored or
	// received anything.
	WriterNone Writer = iota
	// WriterPolicy is the per-workload policy path.
	WriterPolicy
	// WriterDesired is the desired-state path.
	WriterDesired
)

// String names the writer.
func (w Writer) String() string {
	switch w {
	case WriterNone:
		return "none"
	case WriterPolicy:
		return "policy"
	case WriterDesired:
		return "desired-state"
	default:
		return fmt.Sprintf("writer-%d", uint8(w))
	}
}

// ErrNotKernelWriter is returned for a kernel write by a path that does not
// hold the gate. Nothing reaches the kernel.
var ErrNotKernelWriter = errors.New("enforce: this path does not hold the kernel")

// Gate decides which of the two paths may write the kernel. Exactly one
// holds it at a time, and it changes hands only at a start, to the path
// whose persisted state is restored, and when a full snapshot of the other
// path arrives: every kernel write of either path goes through a runner
// that asks the gate first, so the two paths can never both write the
// kernel in one process lifetime without a full snapshot in between.
type Gate struct {
	mu     sync.Mutex
	holder Writer
}

// Hand gives the gate to w and returns the writer that held it.
func (g *Gate) Hand(w Writer) Writer {
	g.mu.Lock()
	defer g.mu.Unlock()
	prev := g.holder
	g.holder = w
	return prev
}

// Holder returns the writer that holds the gate.
func (g *Gate) Holder() Writer {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.holder
}

// Check returns nil when w holds the gate and ErrNotKernelWriter
// otherwise. A nil gate lets every writer through, which is the agent
// with one path only.
func (g *Gate) Check(w Writer) error {
	if g == nil {
		return nil
	}
	if h := g.Holder(); h != w {
		return fmt.Errorf("%w: the %s path holds it, not the %s path", ErrNotKernelWriter, h, w)
	}
	return nil
}
