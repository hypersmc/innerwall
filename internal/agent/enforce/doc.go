// Package enforce holds what the agent's enforcement shares below the
// desired-state path of agent/reconcile: the durable write every piece of
// persisted state goes through (WriteDurable: a temporary file synced,
// renamed, the directory synced), and the presence check that every
// heartbeat carries, which reads whether the owned table is in the kernel
// and records the interval it was gone (Presence). The nftables backend in
// enforce/nft changes the owned table in place, builds it whole only when
// it is absent or of another layout, and never touches state outside it
// (ADR-0003 as amended, ADR-0024). The local kill switch drops the owned
// table without control-plane involvement and leaves the persisted desired
// state in place (ADR-0011).
package enforce
