package conntrack

import (
	"net"
	"net/netip"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// Conn is one tracked connection as the agent models it, normalized from
// the kernel's entry: its id, zone and mark, its protocol, and its
// original-direction addresses and ports. It is the one model both the
// collector and the reconciliation pass read (ADR-0024 decision 11): the
// collector reports what it decides is an inbound connection, the pass
// judges the same connections against installed policy, and neither has a
// second idea of what a connection is.
//
// The original direction is the direction of the packet that created the
// entry: Src is the endpoint that spoke first as far as the kernel
// knows, Dst the one it spoke to.
type Conn struct {
	// ID is the kernel's id for the entry, unique among live entries. A
	// delete names it, so the kernel refuses to delete another entry that
	// took the same tuple meanwhile; it is not proof of identity beyond
	// that, since a new entry on a reused tuple may be given the same id.
	ID uint32
	// Zone is the entry's connection-tracking zone; 0 for the default.
	Zone uint16
	// Mark is the whole connection mark; the agent's region is bits 16
	// through 31.
	Mark uint32
	// Proto is the IP protocol number; Protocol is it in the contract's
	// terms, unspecified for any protocol the agent does not model.
	Proto    uint8
	Protocol innerwallv1.Protocol
	// Src and Dst are the original direction's addresses, IPv4 unmapped.
	Src, Dst netip.Addr
	// SrcPort and DstPort are the original direction's ports, for TCP and
	// UDP.
	SrcPort, DstPort uint16
	// ICMPID, ICMPType and ICMPCode identify an ICMP entry in place of
	// ports.
	ICMPID   uint16
	ICMPType uint8
	ICMPCode uint8
	// Translated says the kernel rewrites the connection's addresses or
	// ports: its reply direction is not the mirror of its original one.
	// The chain sees such a connection's packets after the rewrite, or not
	// at all when they are forwarded to another namespace, so the
	// original direction does not say what a rule matched.
	Translated bool
	// Related says the entry was expected by another connection (it has a
	// master): the chain accepts it as related traffic, whatever its own
	// addresses and ports.
	Related bool
}

// Protocol numbers as the kernel reports them.
const (
	protoICMP   = 1
	protoTCP    = 6
	protoUDP    = 17
	protoICMPv6 = 58
)

// protocolOf maps an IP protocol number to the contract's protocol.
func protocolOf(proto uint8) innerwallv1.Protocol {
	switch proto {
	case protoTCP:
		return innerwallv1.Protocol_PROTOCOL_TCP
	case protoUDP:
		return innerwallv1.Protocol_PROTOCOL_UDP
	case protoICMP, protoICMPv6:
		return innerwallv1.Protocol_PROTOCOL_ICMP
	default:
		return innerwallv1.Protocol_PROTOCOL_UNSPECIFIED
	}
}

// Port is the destination port a rule matches: the original destination
// port for TCP and UDP, 0 for ICMP, which has none.
func (c Conn) Port() uint16 {
	if c.Protocol == innerwallv1.Protocol_PROTOCOL_TCP || c.Protocol == innerwallv1.Protocol_PROTOCOL_UDP {
		return c.DstPort
	}
	return 0
}

// Loopback reports whether either original endpoint is a loopback
// address.
func (c Conn) Loopback() bool { return c.Src.IsLoopback() || c.Dst.IsLoopback() }

// Inbound reports whether c is an inbound connection to this host, which
// is what the collector reports (ADR-0010): both addresses valid, neither
// loopback, the original destination one of the host's own addresses
// (isLocal), and a protocol the agent models. Everything else the kernel
// tracks, forwarded, outbound, loopback, is not.
func (c Conn) Inbound(isLocal func(netip.Addr) bool) bool {
	if !c.Src.IsValid() || !c.Dst.IsValid() || c.Loopback() {
		return false
	}
	return isLocal(c.Dst) && c.Protocol != innerwallv1.Protocol_PROTOCOL_UNSPECIFIED
}

// InterfaceAddresses returns every address on the namespace's interfaces,
// IPv4 unmapped: what the collector and the pass take as this host's own
// addresses.
func InterfaceAddresses() []netip.Addr {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []netip.Addr
	for _, a := range addrs {
		if pfx, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, pfx.Addr().Unmap())
		} else if addr, err := netip.ParseAddr(a.String()); err == nil {
			out = append(out, addr.Unmap())
		}
	}
	return out
}
