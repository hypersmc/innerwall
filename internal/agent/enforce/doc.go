// Package enforce holds the agent's installed-policy boundary. PolicyStore
// is what the sync loop installs each complete rendered policy into, as
// one kernel transaction, so a host runs the state before it or the state
// after it and never a mixture (ADR-0003). The production implementation
// is the nftables backend in enforce/nft, which persists each policy
// durably here (PolicyFile, WriteDurable) before it changes the owned
// table in place, builds that table whole only when it is absent or of
// another layout, and never touches state outside it (ADR-0020,
// ADR-0024). MemoryStore is the in-memory implementation the sync loop's
// tests run against. The local kill switch drops the owned table without
// control-plane involvement (ADR-0011).
//
// The agent has a second path into the same table, the desired-state path
// of agent/reconcile (ADR-0024). Gate decides which of the two writes the
// kernel: exactly one holds it, and it changes hands only at a start, to
// the path whose state is persisted, and when a full snapshot of the
// other path is accepted.
package enforce
