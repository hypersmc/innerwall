// Package sync maintains the agent's single persistent stream to the
// control plane (ADR-0002, ADR-0015) and carries desired state per target
// over it (ADR-0024). Every stream starts with Hello and a contract
// version check, then receives a snapshot of each target; segments, sets,
// set changes and desired states follow on the same stream, and an
// incremental piece before the stream's snapshot ends the stream. Pieces
// go to the DesiredPath, which persists them before anything acts on them
// and converges each target; every piece is answered with effective state
// read back from the kernel, and so is every heartbeat at which the
// read-back changed. Reconnects use exponential backoff with full jitter.
// The persisted desired state, restored before anything is dialed, is
// what makes the agent fail static across restarts (ADR-0011).
package sync
