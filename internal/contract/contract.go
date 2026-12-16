// Package contract holds the agent wire contract's version: the integer
// each end of a sync stream announces when the stream opens, the agent in
// Hello and the control plane in HelloAck (ADR-0024 decision 14).
//
// Both binaries link this package, so it depends on nothing: the agent
// never links a control-plane package (ADR-0017), and the version is
// defined in this one place so the two ends of one release cannot
// disagree about it.
package contract

// Version is the contract version this release speaks. It changes once per
// release that breaks the wire, and only then; control plane and agents of
// different versions do not synchronize, so both ends upgrade together
// (ADR-0024 decision 15).
const Version uint32 = 1

// Unannounced is the version read from a peer that announces none: the
// zero a field absent from the wire decodes to, which no release speaks.
const Unannounced uint32 = 0

// OutboundObservationHeader is an additive gRPC capability. Missing
// metadata (including an older controller) means unsupported. It does
// not change the desired-state contract or authorize outbound policy.
const OutboundObservationHeader = "nolateral-outbound-observation"
