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
package enforce
