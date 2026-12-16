//go:build windows

package main

import (
	"net/netip"
	"testing"
	"time"

	v1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

func TestUDPDecodeAndConversation(t *testing.T) {
	now:=time.Now()
	local:=map[netip.Addr]bool{netip.MustParseAddr("10.0.0.10"):true}
	tr:=newUDPTracker(now,map[uint16]bool{53535:true},8)
	p:=acceptFixture("10.0.0.20","10.0.0.10",53,54000)
	send,ok:=decodeETWUDP(2,10,p)
	if !ok || !send.send || send.pid!=1234 { t.Fatal("send decode",send,ok) }
	recv,ok:=decodeETWUDP(2,11,acceptFixture("10.0.0.10","10.0.0.20",54000,53))
	if !ok || recv.send { t.Fatal("recv decode",recv,ok) }
	o,d:=tr.observe(send,local,now.Add(udpWarmup))
	if d!=udpNewObservation || o.Direction!=v1.Direction_DIRECTION_OUTBOUND || o.DstPort!=53 ||
		o.Protocol!=v1.Protocol_PROTOCOL_UDP || o.Connections!=1 || o.Dst.String()!="10.0.0.20" || o.Bytes!=0 {
		t.Fatal("outbound",o,d)
	}
	if _,d=tr.observe(recv,local,now.Add(udpWarmup+time.Second));d!=udpIgnored { t.Fatal("reply counted",d) }
	in,ok:=decodeETWUDP(2,11,acceptFixture("10.0.0.10","10.0.0.20",53535,55000))
	if !ok { t.Fatal("inbound decode") }
	o,d=tr.observe(in,local,now.Add(udpWarmup))
	if d!=udpNewObservation || o.Direction!=v1.Direction_DIRECTION_INBOUND || o.DstPort!=53535 || o.Src.String()!="10.0.0.20" { t.Fatal("inbound",o,d) }
	reply:=in;reply.send=true
	if _,d=tr.observe(reply,local,now.Add(udpWarmup+time.Second));d!=udpIgnored { t.Fatal("server reply counted",d) }
	if _,ok:=decodeETWUDP(1,10,p);ok { t.Fatal("unknown version accepted") }
	if _,ok:=decodeETWUDP(2,27,p[:12]);ok { t.Fatal("truncated IPv6 accepted") }
}

func TestUDPUnknownWarmupAndBound(t *testing.T) {
	now:=time.Now()
	local:=map[netip.Addr]bool{netip.MustParseAddr("2001:db8::10"):true}
	tr:=newUDPTracker(now,nil,2)
	e,ok:=decodeETWUDP(2,26,acceptFixture("2001:db8::20","2001:db8::10",443,54000))
	if !ok { t.Fatal("IPv6 decode") }
	if _,d:=tr.observe(e,local,now);d!=udpUnknownDirection { t.Fatal("warmup emitted",d) }
	if _,d:=tr.observe(e,local,now.Add(udpWarmup));d!=udpIgnored { t.Fatal("warmup tuple reclassified",d) }
	r:=e;r.bp=54001;r.send=false
	if _,d:=tr.observe(r,local,now.Add(udpWarmup));d!=udpUnknownDirection { t.Fatal("unknown receive emitted",d) }
	r.send=true
	if _,d:=tr.observe(r,local,now.Add(udpWarmup+time.Second));d!=udpIgnored { t.Fatal("unknown reply emitted",d) }
	e.bp=54002
	if _,d:=tr.observe(e,local,now.Add(udpWarmup));d!=udpTableFull { t.Fatal("cap not enforced",d) }
	at:=now.Add(udpWarmup+udpIdle+2*time.Second)
	tr.expire(at)
	if len(tr.entries)!=0 { t.Fatal("idle entries not expired") }
	o,d:=tr.observe(e,local,at)
	if d!=udpNewObservation || o.DstPort!=443 || o.Dst.String()!="2001:db8::20" { t.Fatal("new IPv6 tuple",o,d) }
	tr.reset(at)
	if _,d:=tr.observe(e,local,at);d!=udpUnknownDirection { t.Fatal("reset failed to warm up",d) }
}

func TestUDPPortOptions(t *testing.T) {
	ports,err:=parseUDPPorts("53, 53535")
	if err!=nil || !ports[53] || !ports[53535] || len(ports)!=2 { t.Fatal(ports,err) }
	for _,s:=range []string{"0","65536","53,","abc"} {
		if _,err:=parseUDPPorts(s);err==nil { t.Fatal("accepted invalid port",s) }
	}
}
