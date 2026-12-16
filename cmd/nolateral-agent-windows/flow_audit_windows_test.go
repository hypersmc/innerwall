//go:build windows

package main

import (
	"fmt"
	"net/netip"
	"testing"
	"time"

	v1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

func auditFixture(direction, protocol, a, ap, b, bp string) string {
	return fmt.Sprintf(`<Event xmlns="http://schemas.microsoft.com/win/2004/08/events/event">
<System><Provider Name="Microsoft-Windows-Security-Auditing"/><EventID>5156</EventID></System>
<EventData><Data Name="Direction">%s</Data><Data Name="Protocol">%s</Data>
<Data Name="SourceAddress">%s</Data><Data Name="SourcePort">%s</Data>
<Data Name="DestAddress">%s</Data><Data Name="DestPort">%s</Data>
<Data Name="Application">\device\harddiskvolume2\windows\system32\svchost.exe</Data>
</EventData></Event>`, direction, protocol, a, ap, b, bp)
}

func TestParseAuditFlow(t *testing.T) {
	local := map[netip.Addr]bool{
		netip.MustParseAddr("10.0.0.10"): true,
		netip.MustParseAddr("2001:db8::10"): true,
	}
	at := time.Now()
	for _, tc := range []struct {
		name, xml, remote, destination string
		port uint16
		proto v1.Protocol
	}{
		{"remote first", auditFixture("%%14592", "6", "10.0.0.20", "53000", "10.0.0.10", "445"), "10.0.0.20", "10.0.0.10", 445, v1.Protocol_PROTOCOL_TCP},
		{"local first", auditFixture("%%14592", "6", "10.0.0.10", "445", "10.0.0.20", "53000"), "10.0.0.20", "10.0.0.10", 445, v1.Protocol_PROTOCOL_TCP},
		{"IPv6 UDP", auditFixture("%%14592", "17", "2001:db8::20", "53000", "2001:db8::10", "123"), "2001:db8::20", "2001:db8::10", 123, v1.Protocol_PROTOCOL_UDP},
		{"mapped IPv4", auditFixture("%%14592", "6", "::ffff:10.0.0.20", "53000", "::ffff:10.0.0.10", "445"), "10.0.0.20", "10.0.0.10", 445, v1.Protocol_PROTOCOL_TCP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, valid, err := parseAuditFlow(tc.xml, local, at)
			if err != nil || !valid {
				t.Fatalf("parse = %v, %v", valid, err)
			}
			if o.Src.String() != tc.remote || o.Dst.String() != tc.destination || o.DstPort != tc.port ||
				o.Protocol != tc.proto || o.Decision != v1.PolicyDecision_POLICY_DECISION_OBSERVED ||
				o.Connections != 1 || o.Bytes != 0 || !o.At.Equal(at) || o.ProcessName != "svchost.exe" || o.RuleID != "" {
				t.Fatalf("incorrect observation: %+v", o)
			}
		})
	}
}

func TestAuditFlowIgnoresUnsupportedTraffic(t *testing.T) {
	local := map[netip.Addr]bool{netip.MustParseAddr("10.0.0.10"): true}
	for _, raw := range []string{
		auditFixture("%%14593", "6", "10.0.0.10", "53000", "10.0.0.20", "443"),
		auditFixture("%%14592", "1", "10.0.0.20", "0", "10.0.0.10", "0"),
		auditFixture("%%14592", "17", "10.0.0.20", "53000", "224.0.0.251", "5353"),
		auditFixture("%%14592", "6", "127.0.0.1", "53000", "127.0.0.1", "445"),
	} {
		if _, valid, err := parseAuditFlow(raw, local, time.Now()); valid || err != nil {
			t.Fatalf("unexpected observation: %v, %v", valid, err)
		}
	}
}

func TestAuditFlowRejectsInvalidOrUnorientableRecords(t *testing.T) {
	local := map[netip.Addr]bool{netip.MustParseAddr("10.0.0.10"): true}
	for _, raw := range []string{
		"<Event",
		auditFixture("unknown", "6", "10.0.0.20", "53000", "10.0.0.10", "445"),
		auditFixture("%%14592", "6", "10.0.0.20", "53000", "10.0.0.10", "70000"),
		auditFixture("%%14592", "6", "10.0.0.20", "53000", "10.0.0.30", "445"),
	} {
		if _, valid, err := parseAuditFlow(raw, local, time.Now()); valid || err == nil {
			t.Fatalf("expected rejected record: %v, %v", valid, err)
		}
	}
}
