// Package agent holds the agent internals as independent pieces sharing
// local state (ADR-0011): the sync daemon (sync/), which holds the stream,
// sends heartbeats and inventory, and hands each piece of desired state to
// the reconciler (reconcile/), which persists it and converges the owned
// table (enforce/) to it; the credential holder and
// its renewal timer (credential/); and the flow collector and reporter
// (collect/). Keeping the pieces independent keeps the safety properties
// independently testable.
package agent
