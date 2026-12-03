package compiler_test

import (
	"context"
	"log/slog"
	"time"

	"github.com/innerwall-dev/innerwall/internal/compiler"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
)

// memStore is a lean in-memory render store: the inputs a test holds, the
// persisted structure and the persisted policies, with no copying beyond
// what the contract needs, so a benchmark through it measures render and
// plan compute.
type memStore struct {
	in        *compiler.Inputs
	effective *compiler.Effective
	policies  map[identity.WorkloadID]*innerwallv1.WorkloadPolicy
	// last is the structural change the last render saved, nil when it
	// saved none.
	last *compiler.EffectiveChange
}

func newMemStore(in *compiler.Inputs) *memStore {
	return &memStore{in: in, effective: compiler.NewEffective(), policies: map[identity.WorkloadID]*innerwallv1.WorkloadPolicy{}}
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

func (m *memStore) LoadPolicies(context.Context) (map[identity.WorkloadID]*innerwallv1.WorkloadPolicy, error) {
	return m.policies, nil
}

func (m *memStore) LoadPoliciesOf(_ context.Context, ids []identity.WorkloadID) (map[identity.WorkloadID]*innerwallv1.WorkloadPolicy, error) {
	out := make(map[identity.WorkloadID]*innerwallv1.WorkloadPolicy, len(ids))
	for _, id := range ids {
		if p, ok := m.policies[id]; ok {
			out[id] = p
		}
	}
	return out, nil
}

func (m *memStore) PolicyVersions(context.Context) (map[identity.WorkloadID]uint64, error) {
	out := make(map[identity.WorkloadID]uint64, len(m.policies))
	for id, p := range m.policies {
		out[id] = p.GetVersion()
	}
	return out, nil
}

func (m *memStore) SavePolicy(_ context.Context, id identity.WorkloadID, p *innerwallv1.WorkloadPolicy, _ time.Time) error {
	m.policies[id] = p
	return nil
}

// quiet discards the engine's per-workload log lines.
var quiet = slog.New(slog.DiscardHandler)
