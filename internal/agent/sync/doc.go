// Package sync maintains the agent's single persistent stream to the
// control plane and applies versioned desired-state updates in order
// (ADR-0002, ADR-0015). Every stream starts with Hello and receives a
// snapshot; deltas follow on the same stream. Each update is applied
// atomically through the enforce.PolicyStore and acknowledged; a failed
// apply leaves the last good policy installed and is acknowledged FAILED,
// after which the control plane sends a fresh snapshot. Reconnects use
// exponential backoff with full jitter. Persistence of the last applied
// policy to disk, which makes the agent fail static across restarts
// (ADR-0011), lands with enforcement behind the same store interface.
//
// A stream may instead carry desired state per target (ADR-0024): the
// control plane's first snapshot on the stream decides which. Pieces of
// desired state go to the DesiredPath, which persists them before
// anything acts on them and converges each target; every piece is
// answered with effective state read back from the kernel, and so is
// every heartbeat at which the read-back changed. Which of the two paths
// writes the kernel is decided by one enforce.Gate, handed over only when
// a full snapshot of the other path is accepted, so the two never both
// write the kernel without a snapshot in between.
package sync
