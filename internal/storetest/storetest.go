// Package storetest opens the Postgres-backed store for tests. Tests that
// need a database skip unless NOLATERAL_TEST_DATABASE_URL is set; CI sets it
// to a service container, and the local loop sets it to whatever Postgres
// the developer has.
package storetest

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/nolateral/nolateral/internal/store"
)

// EnvDatabaseURL names the environment variable that points tests at a
// database. The database is migrated and every table emptied before each
// test that opens it, so it must be disposable.
const EnvDatabaseURL = "NOLATERAL_TEST_DATABASE_URL"

// testLockKey is the session-level advisory lock every database test holds
// for its duration. Test packages run in parallel processes against the one
// configured database; the lock serializes them so one package's reset
// never lands in the middle of another package's test.
const testLockKey = 0x1_4e4e_4552_5445

// resetStatement empties every table in one statement, so that foreign
// keys between them never order the work. It stays one literal statement,
// reviewable as written (ADR-0006), and ResetTables reads the list back
// out of it for the test that holds it to the migrated schema.
const resetStatement = "TRUNCATE policy_template_draft_assignments, policy_template_rulesets, policy_templates, external_operator_audit, external_operator_sessions, external_operators, target_effective_states, render_counters, render_basis_authored, render_basis_workloads, label_selector_index, target_desired_states, segments, peer_set_members, peer_sets, mode_change_workloads, mode_changes, operator_tokens, operator_sessions, operators, flow_gaps, flow_totals, flow_windows, workload_listening_services, workload_addresses, rule_service_entries, rule_service_refs, rule_peer_matches, rule_peers, rules, ruleset_scope_matches, rulesets, address_group_cidrs, address_groups, service_entries, services, workload_labels, workloads, provisioning_token_labels, provisioning_tokens"

// ResetTables returns the tables Reset empties, as its statement names
// them. They must be every table the migrations create apart from goose's
// own version table: TestResetTablesAreTheMigratedSchema in
// internal/store holds the list there, so a migration that adds a table
// adds it to the statement too.
func ResetTables() []string {
	return strings.Split(strings.TrimPrefix(resetStatement, "TRUNCATE "), ", ")
}

// Reset migrates the database at url and empties every table, so what
// follows starts from nothing. It is a fixture, not a production query,
// and the database must be disposable: the test loop and the development
// seed and reset commands are its only callers.
func Reset(ctx context.Context, url string) error {
	if err := store.Migrate(ctx, url); err != nil {
		return fmt.Errorf("migrating database: %w", err)
	}
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return fmt.Errorf("connecting to database: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, resetStatement); err != nil {
		return fmt.Errorf("resetting database: %w", err)
	}
	return nil
}

// Open migrates the test database, empties every table, and
// returns an open store. It skips the test when no database is configured.
// The database is held exclusively until the test ends.
func Open(t *testing.T) *store.Store {
	t.Helper()
	url := os.Getenv(EnvDatabaseURL)
	if url == "" {
		t.Skipf("%s not set", EnvDatabaseURL)
	}
	ctx := context.Background()
	lockConn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connecting to test database: %v", err)
	}
	if _, err := lockConn.Exec(ctx, "SELECT pg_advisory_lock($1)", testLockKey); err != nil {
		t.Fatalf("locking test database: %v", err)
	}
	t.Cleanup(func() {
		_, _ = lockConn.Exec(ctx, "SELECT pg_advisory_unlock($1)", testLockKey)
		_ = lockConn.Close(ctx)
	})
	if err := Reset(ctx, url); err != nil {
		t.Fatal(err)
	}

	s, err := store.Open(ctx, url)
	if err != nil {
		t.Fatalf("opening store: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}
