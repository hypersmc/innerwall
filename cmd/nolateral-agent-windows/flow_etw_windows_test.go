//go:build windows

package main

import (
	"encoding/binary"
	"net/netip"
	"testing"
	"time"
	"unsafe"

	v1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

func TestETWLayout(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("ETW preview requires Win64")
	}
	if err := validateETWLayout(); err != nil {
		t.Fatal(err)
	}
	p := newETWProperties()
	if p.Properties.LogFileNameOffset != 0 || p.Properties.MaximumBuffers != 64 {
		t.Fatal("expected bounded, real-time-only session")
	}
	if q := etwControlProperties(); q.Properties.LogFileNameOffset <= q.Properties.LoggerNameOffset {
		t.Fatal("control properties must reserve both name buffers")
	}
}

func acceptFixture(a, b string, ap, bp uint16) []byte {
	aa, bb := netip.MustParseAddr(a).AsSlice(), netip.MustParseAddr(b).AsSlice()
	n := len(aa)
	p := make([]byte, 8+2*n+4+24)
	binary.LittleEndian.PutUint32(p, 1234)
	copy(p[8:], aa)
	copy(p[8+n:], bb)
	binary.BigEndian.PutUint16(p[8+2*n:], ap)
	binary.BigEndian.PutUint16(p[10+2*n:], bp)
	return p
}

func TestETWAcceptDirection(t *testing.T) {
	for _, tc := range []struct {
		name, a, b, local, remote string
		ap, bp uint16
		op uint8
	}{
		{"v4 remote first", "10.0.0.20", "10.0.0.10", "10.0.0.10", "10.0.0.20", 53000, 445, 15},
		{"v4 local first", "10.0.0.10", "10.0.0.20", "10.0.0.10", "10.0.0.20", 445, 53000, 15},
		{"v6 remote first", "2001:db8::20", "2001:db8::10", "2001:db8::10", "2001:db8::20", 53000, 445, 31},
		{"v6 local first", "2001:db8::10", "2001:db8::20", "2001:db8::10", "2001:db8::20", 445, 53000, 31},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, ok, err := decodeETWAccept(2, tc.op, acceptFixture(tc.a, tc.b, tc.ap, tc.bp))
			if err != nil || !ok || e.pid != 1234 {
				t.Fatalf("decode: %+v %v %v", e, ok, err)
			}
			at := time.Now()
			o, ok := orientETWAccept(e, map[netip.Addr]bool{netip.MustParseAddr(tc.local):true}, at)
			if !ok || o.Src.String()!=tc.remote || o.Dst.String()!=tc.local || o.DstPort!=445 ||
				o.Protocol!=v1.Protocol_PROTOCOL_TCP || o.Decision!=v1.PolicyDecision_POLICY_DECISION_OBSERVED ||
				o.Connections!=1 || o.Bytes!=0 || !o.At.Equal(at) {
				t.Fatalf("unexpected observation: %+v", o)
			}
		})
	}
}

func TestETWRejectConnectAndInvalidAccept(t *testing.T) {
	p := acceptFixture("10.0.0.10", "10.0.0.20", 53000, 18444)
	for _, opcode := range []uint8{10, 11, 12, 13, 26, 27, 28, 29} {
		if _, ok, err := decodeETWAccept(2, opcode, p); ok || err != nil {
			t.Fatalf("non-Accept opcode %d reported: %v %v", opcode, ok, err)
		}
	}
	if _, ok, err := decodeETWAccept(3, 15, p); ok || err == nil {
		t.Fatal("unsupported version accepted")
	}
	if _, ok, err := decodeETWAccept(2, 31, p[:16]); ok || err == nil {
		t.Fatal("truncated IPv6 accepted")
	}
	e, _, _ := decodeETWAccept(2, 15, p)
	if _, ok := orientETWAccept(e, nil, time.Now()); ok {
		t.Fatal("unknown local endpoint reported")
	}
	if _, ok := orientETWAccept(e, map[netip.Addr]bool{e.a:true,e.b:true}, time.Now()); ok {
		t.Fatal("same-host flow reported")
	}
}

func TestETWConnectOrientation(t *testing.T) {
	for _, tc := range []struct {
		a,b,local,remote string
		ap,bp uint16
		op uint8
	}{
		{"10.0.0.20","10.0.0.10","10.0.0.10","10.0.0.20",443,53000,12},
		{"10.0.0.10","10.0.0.20","10.0.0.10","10.0.0.20",53000,443,12},
		{"2001:db8::20","2001:db8::10","2001:db8::10","2001:db8::20",443,53000,28},
		{"2001:db8::10","2001:db8::20","2001:db8::10","2001:db8::20",53000,443,28},
	} {
		e, ok, err := decodeETWOpen(2, tc.op, acceptFixture(tc.a,tc.b,tc.ap,tc.bp))
		if err != nil || !ok || !e.outbound {
			t.Fatalf("connect decode: %+v %v %v",e,ok,err)
		}
		o, ok := orientETWAccept(e,map[netip.Addr]bool{netip.MustParseAddr(tc.local):true},time.Now())
		if !ok || o.Direction != v1.Direction_DIRECTION_OUTBOUND || o.Src.String()!=tc.local || o.Dst.String()!=tc.remote || o.DstPort!=443 ||
			o.Decision!=v1.PolicyDecision_POLICY_DECISION_OBSERVED || o.RuleID!="" {
			t.Fatalf("outbound observation: %+v",o)
		}
	}
}
