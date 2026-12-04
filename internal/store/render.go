package store

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"github.com/innerwall-dev/innerwall/internal/compiler"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/store/db"
)

var _ compiler.Store = (*Store)(nil)

// PolicyChannel is the notification channel a render announces changes
// on. A set whose generation advanced is "set <set-id> <generation>", and
// a target whose desired revision advanced is "target <workload-id>
// <revision>" (ADR-0024 decision 7). A directive for one workload's
// stream rides the same channel as "<workload-id> <directive>" (ADR-0018
// as amended); a listener that does not know a payload's form skips it.
const PolicyChannel = "innerwall_policy"

// The first words of the announcement forms.
const (
	setWord    = "set"
	targetWord = "target"
)

func setAnnouncement(id string, generation uint64) string {
	return setWord + " " + id + " " + strconv.FormatUint(generation, 10)
}

func targetAnnouncement(id identity.WorkloadID, revision uint64) string {
	return targetWord + " " + id.String() + " " + strconv.FormatUint(revision, 10)
}

// parseAnnouncement reads an announcement payload, reporting false for a
// payload of another form.
func parseAnnouncement(payload string) (compiler.Announcement, bool) {
	parts := strings.Split(payload, " ")
	if len(parts) != 3 {
		return compiler.Announcement{}, false
	}
	n, err := strconv.ParseUint(parts[2], 10, 64)
	if err != nil {
		return compiler.Announcement{}, false
	}
	switch parts[0] {
	case setWord:
		if parts[1] == "" {
			return compiler.Announcement{}, false
		}
		return compiler.Announcement{Kind: compiler.AnnounceSet, SetID: parts[1], Generation: n}, true
	case targetWord:
		id, err := identity.ParseWorkloadID(parts[1])
		if err != nil {
			return compiler.Announcement{}, false
		}
		return compiler.Announcement{Kind: compiler.AnnounceTarget, ID: id, Revision: n}, true
	}
	return compiler.Announcement{}, false
}

// The payload words of the directives: reconnect asks the replica holding
// a workload's stream to send it a Reconnect directive, and end asks it to
// end the stream of a retired workload (ADR-0023).
const (
	reconnectDirective = "reconnect"
	endDirective       = "end"
)

// renderLockKey is the advisory lock every render transaction takes, so
// that renders in any two processes (the control plane and the command
// line, or two replicas) are serialized (ADR-0017).
const renderLockKey int64 = 0x1_4e4e_4552_5741 // arbitrary, fixed

// RenderTx implements compiler.Store.
func (s *Store) RenderTx(ctx context.Context, fn func(ctx context.Context, tx compiler.Tx) error) error {
	return s.tx(ctx, func(q *db.Queries) error {
		if err := q.AcquireRenderLock(ctx, renderLockKey); err != nil {
			return fmt.Errorf("store: acquiring render lock: %w", err)
		}
		return fn(ctx, &renderTx{q: q})
	})
}

type renderTx struct {
	q *db.Queries
}

// LoadInputs implements compiler.Tx.
func (t *renderTx) LoadInputs(ctx context.Context) (*compiler.Inputs, error) {
	workloads, err := listWorkloads(ctx, t.q)
	if err != nil {
		return nil, err
	}
	rulesets, err := listRulesets(ctx, t.q)
	if err != nil {
		return nil, err
	}
	services, err := listServices(ctx, t.q)
	if err != nil {
		return nil, err
	}
	groups, err := listAddressGroups(ctx, t.q)
	if err != nil {
		return nil, err
	}
	return &compiler.Inputs{Workloads: workloads, Rulesets: rulesets, Services: services, AddressGroups: groups}, nil
}

// DirectReconnect asks the replica holding the stream of id, if any
// replica does, to send it a Reconnect directive. It is published on the
// channel render announcements use and delivered at once. Nothing records
// it and nothing confirms it: no replica knows which replica holds a
// stream, so delivery is best-effort by design, and the outcome is
// observed as the workload's last snapshot instant advancing.
func (s *Store) DirectReconnect(ctx context.Context, id identity.WorkloadID) error {
	if err := s.q.NotifyDirective(ctx, db.NotifyDirectiveParams{Channel: PolicyChannel, Payload: id.String() + " " + reconnectDirective}); err != nil {
		return fmt.Errorf("store: directing reconnect: %w", err)
	}
	return nil
}

// DirectEnd asks the replica holding the stream of id, if any replica
// does, to end it: the workload was retired (ADR-0023). Called inside the
// retirement's transaction, which Postgres delivers notifications of only
// on commit, so no replica ends a stream for a retirement that rolled
// back. Best-effort like every directive; the stream's next heartbeat
// write is the bound that does not depend on it.
func (s *Store) DirectEnd(ctx context.Context, id identity.WorkloadID) error {
	return directEnd(ctx, s.q, id)
}

func directEnd(ctx context.Context, q *db.Queries, id identity.WorkloadID) error {
	if err := q.NotifyDirective(ctx, db.NotifyDirectiveParams{Channel: PolicyChannel, Payload: id.String() + " " + endDirective}); err != nil {
		return fmt.Errorf("store: directing stream end: %w", err)
	}
	return nil
}

// ListenPolicyChanges delivers every render announcement to fn and every
// directive to directed until ctx ends; a nil directed skips directives. It holds one dedicated connection outside the pool; if that
// connection fails it reconnects with jittered backoff and calls onReady
// again, because announcements made while it was down are gone and the
// caller must reconcile against persisted state. A directive made while
// it was down is gone too, and nothing reconciles it: a directive is a
// request, not state. onReady is also called once the first LISTEN is in
// place, so a caller can register streams only after it can hear about
// their changes.
func (s *Store) ListenPolicyChanges(ctx context.Context, log *slog.Logger, onReady func(), fn func(compiler.Announcement), directed func(compiler.Directive)) error {
	if log == nil {
		log = slog.Default()
	}
	attempt := 0
	for {
		err := s.listenOnce(ctx, onReady, fn, directed)
		if ctx.Err() != nil {
			return nil
		}
		attempt++
		wait := backoff(attempt)
		log.Error("policy listener lost; reconnecting", "error", err, "retry_in", wait)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

func (s *Store) listenOnce(ctx context.Context, onReady func(), fn func(compiler.Announcement), directed func(compiler.Directive)) error {
	pooled, err := s.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("store: acquiring listener connection: %w", err)
	}
	conn := pooled.Hijack()
	defer func() { _ = conn.Close(context.Background()) }()
	// LISTEN takes an identifier, not a parameter, so this one statement
	// is not sqlc input: it is fixed text, a compile-time constant
	// appended to a literal, with no runtime value in it. Every other
	// statement, NOTIFY included, is a hand-written query under queries/
	// (ADR-0006).
	if _, err := conn.Exec(ctx, "LISTEN "+PolicyChannel); err != nil {
		return fmt.Errorf("store: listen: %w", err)
	}
	if onReady != nil {
		onReady()
	}
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return fmt.Errorf("store: waiting for notification: %w", err)
		}
		if a, ok := parseAnnouncement(n.Payload); ok {
			fn(a)
			continue
		}
		idText, word, ok := strings.Cut(n.Payload, " ")
		if !ok {
			continue
		}
		id, err := identity.ParseWorkloadID(idText)
		if err != nil {
			continue
		}
		switch word {
		case reconnectDirective:
			if directed != nil {
				directed(compiler.Directive{ID: id, Kind: compiler.DirectiveReconnect})
			}
			continue
		case endDirective:
			if directed != nil {
				directed(compiler.Directive{ID: id, Kind: compiler.DirectiveEnd})
			}
			continue
		}
	}
}

// backoff is exponential with full jitter (ADR-0002): random in
// [0, min(cap, base × 2^attempt)].
func backoff(attempt int) time.Duration {
	const base, limit = 500 * time.Millisecond, 30 * time.Second
	ceiling := base << uint(min(attempt, 10)) //nolint:gosec // bounded
	if ceiling > limit || ceiling <= 0 {
		ceiling = limit
	}
	return time.Duration(rand.Int64N(int64(ceiling))) //nolint:gosec // jitter, not secrecy
}
