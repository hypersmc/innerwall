package compiler

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/innerwall-dev/innerwall/internal/identity"
)

// Tx is the store's side of one render: everything is read and written
// inside a single transaction that holds the render lock.
type Tx interface {
	LoadInputs(ctx context.Context) (*Inputs, error)
	// LoadEffective returns the persisted effective-state structure: sets
	// with their members and generations, segments, each target's desired
	// state, the label index and the basis they were built from. A
	// database that has none yet returns the empty structure.
	LoadEffective(ctx context.Context) (*Effective, error)
	// SaveEffective persists exactly the rows a render changed, and
	// announces each set whose generation advanced and each target whose
	// desired revision advanced, so the replicas holding streams that
	// reference them send the change once the transaction commits.
	SaveEffective(ctx context.Context, change *EffectiveChange, now time.Time) error
}

// Store runs render transactions.
type Store interface {
	// RenderTx runs fn in one transaction holding the render lock, so two
	// renders in any two processes never interleave. It commits when fn
	// returns nil and rolls back otherwise.
	RenderTx(ctx context.Context, fn func(ctx context.Context, tx Tx) error) error
}

// AnnouncementKind says what an announcement names.
type AnnouncementKind int

// Announcement kinds.
const (
	// AnnounceSet names a set whose generation advanced.
	AnnounceSet AnnouncementKind = iota + 1
	// AnnounceTarget names a target whose desired revision advanced.
	AnnounceTarget
)

// Announcement is what a render publishes for each set whose membership
// changed and each target whose desired state changed: the store delivers
// it over the database's notification channel to every replica, and each
// replica sends the change to those of its streams that reference the set
// or serve the target (ADR-0024 decision 7). It is a hint, never state:
// the replica reads what it sends from Postgres.
type Announcement struct {
	Kind AnnouncementKind
	// SetID and Generation name the set and the generation it reached.
	SetID      string
	Generation uint64
	// ID and Revision name the target and the revision it reached.
	ID       identity.WorkloadID
	Revision uint64
}

// DirectiveKind is what a directive asks of the stream it names.
type DirectiveKind int

// Directive kinds.
const (
	// DirectiveReconnect asks the replica holding the stream to send its
	// agent a Reconnect directive (ADR-0018 as amended).
	DirectiveReconnect DirectiveKind = iota + 1
	// DirectiveEnd asks the replica holding the stream of a retired
	// workload to end it with the refusal every door gives a retired
	// identity (ADR-0023).
	DirectiveEnd
)

// Directive is a request addressed to one workload's live stream, carried
// over the same notification channel as announcements to every replica;
// the one holding that stream acts on it and the others drop it. Delivery
// is best-effort by design: it is a request, not state.
type Directive struct {
	ID   identity.WorkloadID
	Kind DirectiveKind
}

// Change is one target whose desired revision advanced in a render.
type Change struct {
	ID       identity.WorkloadID
	Revision uint64
}

// Report summarizes one render.
type Report struct {
	// Workloads is how many active workloads the estate holds, each a
	// target with a desired state.
	Workloads int
	// Changed lists the targets whose desired state changed, and
	// therefore whose revision advanced and whose streams are sent it.
	Changed []Change
	// SetsChanged lists the sets whose generation advanced.
	SetsChanged []string
}

// Engine renders on demand. Callers invoke Render after every change that
// can affect desired state: authored mutations, enrollment, label and
// mode changes, inventory reports that changed a workload's addresses, and
// a workload's retirement.
type Engine struct {
	Store Store
	Log   *slog.Logger
	// Now is the clock; time.Now if nil.
	Now func() time.Time
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) log() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.Default()
}

// Render renders what changed since the last render and persists the
// result. It is synchronous: when it returns, every changed set and
// desired state is durable and announced.
func (e *Engine) Render(ctx context.Context) (*Report, error) {
	var report *Report
	err := e.Store.RenderTx(ctx, func(ctx context.Context, tx Tx) error {
		var err error
		report, err = e.RenderIn(ctx, tx)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("compiler: render: %w", err)
	}
	return report, nil
}

// RenderIn renders inside a transaction the caller already holds under
// the render lock, for a mutation that must be applied and rendered as
// one unit (a bulk mode change). Changes are announced when the caller's
// transaction commits.
//
// The incremental render (Advance) moves the persisted structure to the
// inputs, and the structure's changed rows are saved, and announced, in
// the same transaction.
func (e *Engine) RenderIn(ctx context.Context, tx Tx) (*Report, error) {
	in, err := tx.LoadInputs(ctx)
	if err != nil {
		return nil, err
	}
	prev, err := tx.LoadEffective(ctx)
	if err != nil {
		return nil, err
	}
	ch, err := Advance(prev, in)
	if err != nil {
		return nil, err
	}
	if !ch.Empty() {
		if err := tx.SaveEffective(ctx, ch, e.now()); err != nil {
			return nil, err
		}
	}
	report := &Report{Workloads: len(ch.Next.Targets), SetsChanged: ch.SetsUpserted}
	for _, id := range ch.TargetsUpserted {
		report.Changed = append(report.Changed, Change{ID: id, Revision: ch.Next.Targets[id].Revision})
	}
	for _, c := range report.Changed {
		e.log().Info("desired state rendered", "workload_id", c.ID, "revision", c.Revision)
	}
	if len(report.SetsChanged) > 0 {
		e.log().Info("sets rendered", "sets_changed", len(report.SetsChanged))
	}
	return report, nil
}
