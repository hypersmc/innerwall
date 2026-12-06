//go:build linux

package conntrack

import (
	"context"
	"errors"
	"fmt"
	"sync"

	ct "github.com/ti-mo/conntrack"
	"github.com/ti-mo/netfilter"
)

// Table reads and writes the network namespace's connection-tracking
// table for the reconciliation pass (ADR-0024 decision 11): it lists the
// tracked connections in the shared model (Conn), writes a value into
// part of one connection's mark, and deletes one connection by its id.
//
// The connection-tracking library reads the table and sends updates, but
// sends neither a mark mask nor a connection id, so the two writes are
// netlink messages of this package's own, sent on a netfilter socket the
// Table holds until Close.
type Table struct {
	mu   sync.Mutex
	conn *netfilter.Conn
}

// The kernel's connection-tracking netlink vocabulary
// (linux/netfilter/nfnetlink_conntrack.h) for the two messages sent here.
const (
	msgCTNew    = 0 // IPCTNL_MSG_CT_NEW: an update of an entry that exists
	msgCTDelete = 2 // IPCTNL_MSG_CT_DELETE

	ctaTupleOrig = 1  // CTA_TUPLE_ORIG
	ctaMark      = 8  // CTA_MARK
	ctaID        = 12 // CTA_ID
	ctaZone      = 18 // CTA_ZONE
	ctaMarkMask  = 21 // CTA_MARK_MASK

	ctaTupleIP    = 1 // CTA_TUPLE_IP
	ctaTupleProto = 2 // CTA_TUPLE_PROTO
	ctaTupleZone  = 3 // CTA_TUPLE_ZONE

	ctaIPv4Src = 1 // CTA_IP_V4_SRC
	ctaIPv4Dst = 2 // CTA_IP_V4_DST
	ctaIPv6Src = 3 // CTA_IP_V6_SRC
	ctaIPv6Dst = 4 // CTA_IP_V6_DST

	ctaProtoNum        = 1 // CTA_PROTO_NUM
	ctaProtoSrcPort    = 2 // CTA_PROTO_SRC_PORT
	ctaProtoDstPort    = 3 // CTA_PROTO_DST_PORT
	ctaProtoICMPID     = 4 // CTA_PROTO_ICMP_ID
	ctaProtoICMPType   = 5 // CTA_PROTO_ICMP_TYPE
	ctaProtoICMPCode   = 6 // CTA_PROTO_ICMP_CODE
	ctaProtoICMPv6ID   = 7 // CTA_PROTO_ICMPV6_ID
	ctaProtoICMPv6Type = 8 // CTA_PROTO_ICMPV6_TYPE
	ctaProtoICMPv6Code = 9 // CTA_PROTO_ICMPV6_CODE

	// The netlink header flags a request that wants an acknowledgement
	// sets: NLM_F_REQUEST | NLM_F_ACK. Neither NLM_F_CREATE nor
	// NLM_F_EXCL is set, so the update message changes an entry that
	// exists and never creates one.
	flagsRequestAck = 0x1 | 0x4
)

// errBadTuple is returned for a connection whose addresses are not one
// family.
var errBadTuple = errors.New("conntrack: connection addresses are not of one family")

// List returns the tracked connections, every one when mask is 0, and
// otherwise those whose mark, under mask, equals mark: the kernel filters,
// so a list of the few revoked connections does not read the whole table.
func (t *Table) List(_ context.Context, mark, mask uint32) ([]Conn, error) {
	c, err := ct.Dial(nil)
	if err != nil {
		return nil, fmt.Errorf("conntrack: opening netlink: %w", err)
	}
	defer func() { _ = c.Close() }()
	var flows []ct.Flow
	if mask == 0 {
		flows, err = c.Dump(nil)
	} else {
		flows, err = c.DumpFilter(ct.NewFilter().Mark(mark).MarkMask(mask), nil)
	}
	if err != nil {
		return nil, fmt.Errorf("conntrack: dumping the table: %w", err)
	}
	out := make([]Conn, len(flows))
	for i := range flows {
		out[i] = ConnFrom(&flows[i])
	}
	return out, nil
}

// SetMark writes value into the bits of c's mark that mask selects and
// leaves the others as they were. The kernel's update is not conditional
// on the connection id: an entry that took c's tuple meanwhile is the
// one written.
func (t *Table) SetMark(_ context.Context, c Conn, value, mask uint32) error {
	tuple, err := origTuple(c)
	if err != nil {
		return err
	}
	attrs := []netfilter.Attribute{tuple,
		{Type: ctaMark, Data: netfilter.Uint32Bytes(value & mask)},
		{Type: ctaMarkMask, Data: netfilter.Uint32Bytes(mask)},
	}
	return t.send(msgCTNew, c, withZone(attrs, c.Zone))
}

// Delete deletes c by its original tuple and its id: the kernel refuses
// to delete an entry on the same tuple whose id differs.
func (t *Table) Delete(_ context.Context, c Conn) error {
	tuple, err := origTuple(c)
	if err != nil {
		return err
	}
	attrs := []netfilter.Attribute{tuple, {Type: ctaID, Data: netfilter.Uint32Bytes(c.ID)}}
	return t.send(msgCTDelete, c, withZone(attrs, c.Zone))
}

// Close releases the socket the writes use.
func (t *Table) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conn == nil {
		return nil
	}
	err := t.conn.Close()
	t.conn = nil
	return err
}

func (t *Table) send(msgType uint8, c Conn, attrs []netfilter.Attribute) error {
	family := netfilter.ProtoIPv4
	if c.Src.Is6() {
		family = netfilter.ProtoIPv6
	}
	req, err := netfilter.MarshalNetlink(netfilter.Header{
		SubsystemID: netfilter.NFSubsysCTNetlink,
		MessageType: netfilter.MessageType(msgType),
		Family:      family,
		Flags:       flagsRequestAck,
	}, attrs)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conn == nil {
		if t.conn, err = netfilter.Dial(nil); err != nil {
			t.conn = nil
			return fmt.Errorf("conntrack: opening netlink: %w", err)
		}
	}
	_, err = t.conn.Query(req)
	return err
}

func withZone(attrs []netfilter.Attribute, zone uint16) []netfilter.Attribute {
	if zone == 0 {
		return attrs
	}
	return append(attrs, netfilter.Attribute{Type: ctaZone, Data: netfilter.Uint16Bytes(zone)})
}

// origTuple is c's original tuple as the kernel looks an entry up by it.
func origTuple(c Conn) (netfilter.Attribute, error) {
	ip := netfilter.Attribute{Type: ctaTupleIP, Nested: true}
	switch {
	case c.Src.Is4() && c.Dst.Is4():
		ip.Children = []netfilter.Attribute{{Type: ctaIPv4Src, Data: c.Src.AsSlice()}, {Type: ctaIPv4Dst, Data: c.Dst.AsSlice()}}
	case c.Src.Is6() && c.Dst.Is6():
		ip.Children = []netfilter.Attribute{{Type: ctaIPv6Src, Data: c.Src.AsSlice()}, {Type: ctaIPv6Dst, Data: c.Dst.AsSlice()}}
	default:
		return netfilter.Attribute{}, errBadTuple
	}
	proto := netfilter.Attribute{Type: ctaTupleProto, Nested: true, Children: []netfilter.Attribute{{Type: ctaProtoNum, Data: []byte{c.Proto}}}}
	switch c.Proto {
	case protoICMP:
		proto.Children = append(proto.Children,
			netfilter.Attribute{Type: ctaProtoICMPID, Data: netfilter.Uint16Bytes(c.ICMPID)},
			netfilter.Attribute{Type: ctaProtoICMPType, Data: []byte{c.ICMPType}},
			netfilter.Attribute{Type: ctaProtoICMPCode, Data: []byte{c.ICMPCode}})
	case protoICMPv6:
		proto.Children = append(proto.Children,
			netfilter.Attribute{Type: ctaProtoICMPv6ID, Data: netfilter.Uint16Bytes(c.ICMPID)},
			netfilter.Attribute{Type: ctaProtoICMPv6Type, Data: []byte{c.ICMPType}},
			netfilter.Attribute{Type: ctaProtoICMPv6Code, Data: []byte{c.ICMPCode}})
	default:
		proto.Children = append(proto.Children,
			netfilter.Attribute{Type: ctaProtoSrcPort, Data: netfilter.Uint16Bytes(c.SrcPort)},
			netfilter.Attribute{Type: ctaProtoDstPort, Data: netfilter.Uint16Bytes(c.DstPort)})
	}
	tuple := netfilter.Attribute{Type: ctaTupleOrig, Nested: true, Children: []netfilter.Attribute{ip, proto}}
	if c.Zone != 0 {
		tuple.Children = append(tuple.Children, netfilter.Attribute{Type: ctaTupleZone, Data: netfilter.Uint16Bytes(c.Zone)})
	}
	return tuple, nil
}
