//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/nolateral/nolateral/internal/agent/collect"
	v1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

const (
	udpTrackLimit = 16384
	udpIdle = 2*time.Minute
	udpWarmup = 30*time.Second
)

type etwUDPEvent struct {
	a, b netip.Addr
	ap, bp uint16
	pid uint32
	send bool
}

// Classic UdpIp version 2 TypeGroup1/2: PID, size, destination
// address, source address, destination port, source port, sequence,
// connection identifier. Only decode the fixed prefix; do not retain
// event payloads or assume a native pointer width for the trailing id.
func decodeETWUDP(version, opcode uint8, data []byte) (etwUDPEvent, bool) {
	if version != 2 || (opcode != 10 && opcode != 11 && opcode != 26 && opcode != 27) {
		return etwUDPEvent{}, false
	}
	n := 4
	if opcode == 26 || opcode == 27 { n = 16 }
	if len(data) < 8+2*n+4 { return etwUDPEvent{}, false }
	a, ok := netip.AddrFromSlice(data[8:8+n])
	if !ok { return etwUDPEvent{}, false }
	b, ok := netip.AddrFromSlice(data[8+n:8+2*n])
	if !ok { return etwUDPEvent{}, false }
	return etwUDPEvent{a:a.Unmap(), b:b.Unmap(), ap:binary.BigEndian.Uint16(data[8+2*n:]),
		bp:binary.BigEndian.Uint16(data[10+2*n:]), pid:binary.LittleEndian.Uint32(data),
		send:opcode==10 || opcode==26}, true
}

func parseUDPPorts(raw string) (map[uint16]bool, error) {
	out := map[uint16]bool{}
	if raw == "" { return out, nil }
	for _, part := range strings.Split(raw,",") {
		n,err := strconv.ParseUint(strings.TrimSpace(part),10,16)
		if err != nil || n == 0 { return nil, fmt.Errorf("invalid UDP inbound service port %q",part) }
		out[uint16(n)] = true
	}
	return out,nil
}

type udpTuple struct { local, remote netip.AddrPort }
type udpEntry struct { last time.Time }
type udpDisposition uint8
const (
	udpIgnored udpDisposition = iota
	udpUnknownDirection
	udpTableFull
	udpNewObservation
)

type udpTracker struct {
	entries map[udpTuple]udpEntry
	inboundPorts map[uint16]bool
	max int
	warmUntil time.Time
}

func newUDPTracker(now time.Time, ports map[uint16]bool, max int) *udpTracker {
	t := &udpTracker{inboundPorts:ports,max:max}
	t.reset(now)
	return t
}
func (t *udpTracker) reset(now time.Time) {
	t.entries = make(map[udpTuple]udpEntry)
	t.warmUntil = now.Add(udpWarmup)
}
func (t *udpTracker) expire(now time.Time) {
	for k,e := range t.entries {
		if now.Sub(e.last) >= udpIdle { delete(t.entries,k) }
	}
}

// A tuple seen in either packet direction is remembered, including
// unclassified tuples and ones observed during warmup. A reply is never
// a second conversation while that tuple is active. Without a UDP handshake
// this is explicitly first-observed inference, not proof of initiation.
func (t *udpTracker) observe(e etwUDPEvent, local map[netip.Addr]bool, now time.Time) (collect.Observation,udpDisposition) {
	if local[e.a] == local[e.b] || !e.a.IsGlobalUnicast() || !e.b.IsGlobalUnicast() || e.ap==0 || e.bp==0 {
		return collect.Observation{},udpIgnored
	}
	k := udpTuple{local:netip.AddrPortFrom(e.a,e.ap),remote:netip.AddrPortFrom(e.b,e.bp)}
	if !local[e.a] { k.local,k.remote=k.remote,k.local }
	if prev,ok:=t.entries[k]; ok {
		if now.Sub(prev.last)<udpIdle {
			t.entries[k]=udpEntry{last:now}
			return collect.Observation{},udpIgnored
		}
		delete(t.entries,k)
	}
	if len(t.entries)>=t.max { return collect.Observation{},udpTableFull }
	t.entries[k]=udpEntry{last:now}
	if now.Before(t.warmUntil) { return collect.Observation{},udpUnknownDirection }
	service := t.inboundPorts[k.local.Port()]
	direction := v1.Direction_DIRECTION_OUTBOUND
	src,dst := k.local,k.remote
	switch {
	case e.send && !service:
		// First observed send on a non-designated service endpoint.
	case !e.send && service:
		direction=v1.Direction_DIRECTION_INBOUND
		src,dst=dst,src
	default:
		// Unknown receive-first tuple or send-first from a designated
		// server port: do not infer a new connection from a possible reply.
		return collect.Observation{},udpUnknownDirection
	}
	return collect.Observation{At:now,Src:src.Addr(),Dst:dst.Addr(),DstPort:dst.Port(),
		Protocol:v1.Protocol_PROTOCOL_UDP,Direction:direction,
		Decision:v1.PolicyDecision_POLICY_DECISION_OBSERVED,Connections:1},udpNewObservation
}
