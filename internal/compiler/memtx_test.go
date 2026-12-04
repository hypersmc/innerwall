package compiler_test

import (
	"context"
	"log/slog"
	"time"

	"github.com/innerwall-dev/innerwall/internal/compiler"
)

// memStore is a lean in-memory render store: the inputs a test holds and
// the persisted structure, with no copying beyond what the contract
// needs, so a benchmark through it measures render compute.
type memStore struct {
	in        *compiler.Inputs
	effective *compiler.Effective
	// last is the structural change the last render saved, nil when it
	// saved none.
	last *compiler.EffectiveChange
}

func newMemStore(in *compiler.Inputs) *memStore {
	return &memStore{in: in, effective: compiler.NewEffective()}
}

func (m *memStore) RenderTx(ctx context.Context, fn func(ctx context.Context, tx compiler.Tx) error) error {
	m.last = nil
	return fn(ctx, m)
}

func (m *memStore) LoadInputs(context.Context) (*compiler.Inputs, error) { return m.in, nil }

func (m *memStore) LoadEffective(context.Context) (*compiler.Effective, error) {
	return m.effective, nil
}

func (m *memStore) SaveEffective(_ context.Context, ch *compiler.EffectiveChange, _ time.Time) error {
	m.effective = ch.Next
	m.last = ch
	return nil
}

// quiet discards the engine's per-workload log lines.
var quiet = slog.New(slog.DiscardHandler)
