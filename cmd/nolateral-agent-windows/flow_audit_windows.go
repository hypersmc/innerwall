//go:build windows

package main

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/nolateral/nolateral/internal/agent/collect"
	v1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
	"golang.org/x/sys/windows"
)

var (
	winevt = windows.NewLazySystemDLL("wevtapi.dll")
	evtSubscribe = winevt.NewProc("EvtSubscribe")
	evtNext = winevt.NewProc("EvtNext")
	evtRender = winevt.NewProc("EvtRender")
	evtClose = winevt.NewProc("EvtClose")
	auditDLL = windows.NewLazySystemDLL("advapi32.dll")
	auditQuery = auditDLL.NewProc("AuditQuerySystemPolicy")
	auditFree = auditDLL.NewProc("AuditFree")
)

const (
	subscribeFutureStrict = 1 | 0x10000
	renderEventXML = 1
	maxEventXML = 128 * 1024
	auditPollInterval = 10 * time.Second
)

// Filtering Platform Connection: query only; never change audit policy.
var filteringPlatformConnection = windows.GUID{
	Data1: 0x0cce9226, Data2: 0x69ae, Data3: 0x11d9,
	Data4: [8]byte{0xbe, 0xd3, 0x50, 0x50, 0x54, 0x50, 0x30, 0x30},
}

type auditPolicyInfo struct {
	Subcategory windows.GUID
	Flags uint32
	Category windows.GUID
}

func auditSuccessEnabled() (bool, error) {
	var info *auditPolicyInfo
	ok, _, err := auditQuery.Call(uintptr(unsafe.Pointer(&filteringPlatformConnection)), 1, uintptr(unsafe.Pointer(&info)))
	if byte(ok) == 0 || info == nil {
		return false, fmt.Errorf("query Filtering Platform Connection audit policy: %w", err)
	}
	defer auditFree.Call(uintptr(unsafe.Pointer(info)))
	return info.Flags&1 != 0, nil
}

func localAddresses() (map[netip.Addr]bool, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	out := make(map[netip.Addr]bool)
	for _, addr := range addrs {
		p, err := netip.ParsePrefix(addr.String())
		if err == nil {
			out[p.Addr().Unmap().WithZone("")] = true
		}
	}
	return out, nil
}

type auditEvent struct {
	System struct {
		ID uint32 `xml:"EventID"`
		Provider struct { Name string `xml:"Name,attr"` } `xml:"Provider"`
	} `xml:"System"`
	Data []struct {
		Name string `xml:"Name,attr"`
		Value string `xml:",chardata"`
	} `xml:"EventData>Data"`
}

// Event 5156 is a WFP authorization observation, not a NoLateral policy
// verdict or proof of a completed transport handshake. Use the actual host
// addresses to orient endpoints; skip ambiguous/non-unicast observations.
func parseAuditFlow(raw string, local map[netip.Addr]bool, at time.Time) (collect.Observation, bool, error) {
	var event auditEvent
	if err := xml.Unmarshal([]byte(raw), &event); err != nil {
		return collect.Observation{}, false, err
	}
	if event.System.ID != 5156 || event.System.Provider.Name != "Microsoft-Windows-Security-Auditing" {
		return collect.Observation{}, false, nil
	}
	fields := make(map[string]string, len(event.Data))
	for _, d := range event.Data {
		fields[d.Name] = strings.TrimSpace(d.Value)
	}
	switch fields["Direction"] {
	case "%%14592": // inbound
	case "%%14593": // outbound
		return collect.Observation{}, false, nil
	default:
		return collect.Observation{}, false, errors.New("unknown audit direction")
	}
	var protocol v1.Protocol
	switch fields["Protocol"] {
	case "6":
		protocol = v1.Protocol_PROTOCOL_TCP
	case "17":
		protocol = v1.Protocol_PROTOCOL_UDP
	default:
		return collect.Observation{}, false, nil
	}
	a, err := netip.ParseAddr(fields["SourceAddress"])
	if err != nil {
		return collect.Observation{}, false, errors.New("invalid audit source address")
	}
	b, err := netip.ParseAddr(fields["DestAddress"])
	if err != nil {
		return collect.Observation{}, false, errors.New("invalid audit destination address")
	}
	a, b = a.Unmap().WithZone(""), b.Unmap().WithZone("")
	if a.IsLoopback() || b.IsLoopback() || !a.IsGlobalUnicast() || !b.IsGlobalUnicast() {
		return collect.Observation{}, false, nil
	}
	if local[a] && local[b] {
		return collect.Observation{}, false, nil // same-host, deliberately omitted
	}
	if !local[a] && !local[b] {
		return collect.Observation{}, false, errors.New("cannot identify local endpoint")
	}
	// Some WFP audit layers represent local/remote rather than packet
	// source/destination. The local port is the service port for inbound.
	remote, dest, portText := a, b, fields["DestPort"]
	if local[a] {
		remote, dest, portText = b, a, fields["SourcePort"]
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 {
		return collect.Observation{}, false, errors.New("invalid audit local port")
	}
	process := fields["Application"]
	if process != "" && process != "-" {
		process = filepath.Base(process)
	} else {
		process = ""
	}
	return collect.Observation{
		At: at, Src: remote, Dst: dest, DstPort: uint16(port),
		Protocol: protocol, Decision: v1.PolicyDecision_POLICY_DECISION_OBSERVED,
		Connections: 1, ProcessName: process,
	}, true, nil
}

func renderAuditXML(h uintptr) (string, error) {
	var used, count uint32
	ok, _, err := evtRender.Call(0, h, renderEventXML, 0, 0, uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&count)))
	if uint32(ok) == 0 && !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		return "", err
	}
	if used == 0 || used > maxEventXML || used%2 != 0 {
		return "", errors.New("invalid audit XML size")
	}
	buf := make([]uint16, used/2)
	ok, _, err = evtRender.Call(0, h, renderEventXML, uintptr(used), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&count)))
	if uint32(ok) == 0 {
		return "", err
	}
	return windows.UTF16ToString(buf), nil
}

type windowsAuditSource struct {
	log *slog.Logger
	gaps *collect.Gaps
}

var _ collect.Source = (*windowsAuditSource)(nil)
var _ collect.Gapped = (*windowsAuditSource)(nil)

func (s *windowsAuditSource) EvidenceGaps() (*collect.Gaps, collect.GapSource) {
	return s.gaps, collect.GapWindowsAudit
}

func (s *windowsAuditSource) Run(ctx context.Context, emit func(collect.Observation)) error {
	// Keep subscription creation, enumeration, rendering and disposal on
	// one native thread for the entire handle lifetime. Go may otherwise
	// migrate this goroutine between Win32 calls.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	enabled, err := auditSuccessEnabled()
	if err != nil {
		return err
	}
	if !enabled {
		return errors.New("Filtering Platform Connection success auditing is disabled; Windows flow evidence unavailable")
	}
	local, err := localAddresses()
	if err != nil {
		return err
	}
	signal, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(signal)
	channel, err := windows.UTF16PtrFromString("Security")
	if err != nil {
		return err
	}
	query, err := windows.UTF16PtrFromString("*[System[Provider[@Name='Microsoft-Windows-Security-Auditing'] and EventID=5156]]")
	if err != nil {
		return err
	}
	sub, _, err := evtSubscribe.Call(0, uintptr(signal), uintptr(unsafe.Pointer(channel)), uintptr(unsafe.Pointer(query)), 0, 0, 0, subscribeFutureStrict)
	if sub == 0 {
		return fmt.Errorf("subscribe to Security event 5156: %w", err)
	}
	defer evtClose.Call(sub)
	s.gaps.Close(collect.GapWindowsAudit, time.Now())
	s.log.Info("Windows WFP audit flow source subscribed", "event_id", 5156, "direction", "inbound", "bytes_available", false)
	nextCheck := time.Now().Add(auditPollInterval)
	lastCheck := time.Now()
	lastRead := lastCheck
	draining := false
	var readCount, emittedCount uint64
	for ctx.Err() == nil {
		now := time.Now()
		if !now.Before(nextCheck) {
			enabled, err := auditSuccessEnabled()
			if err != nil || !enabled {
				s.gaps.Open(collect.GapWindowsAudit, collect.GapSourceRestart, lastCheck)
				if err != nil {
					return err
				}
				return errors.New("Filtering Platform Connection success auditing became disabled")
			}
			local, err = localAddresses()
			if err != nil {
				return err
			}
			s.log.Info("Windows WFP audit source progress", "events_read", readCount, "observations", emittedCount)
			lastCheck, nextCheck = now, now.Add(auditPollInterval)
		}
		// Only enumerate after the native event is signaled. A wait timeout
		// is not a notification. Drain successive batches without waiting
		// again, checking cancellation and policy between batches.
		if !draining {
			wait, err := windows.WaitForSingleObject(signal, 1000)
			if err != nil {
				return fmt.Errorf("wait for Security events: %w", err)
			}
			switch wait {
			case uint32(windows.WAIT_TIMEOUT):
				continue
			case uint32(windows.WAIT_OBJECT_0):
				// Reset before draining so a notification arriving during
				// enumeration remains signaled for the next wait.
				if err := windows.ResetEvent(signal); err != nil {
					return fmt.Errorf("reset Security event signal: %w", err)
				}
				draining = true
			default:
				return fmt.Errorf("unexpected Security event wait result %#x", wait)
			}
		}
		var handles [32]uintptr
		var returned uint32
		ok, _, err := evtNext.Call(sub, uintptr(len(handles)), uintptr(unsafe.Pointer(&handles[0])), 1000, 0, uintptr(unsafe.Pointer(&returned)))
		if uint32(ok) == 0 {
			if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) || errors.Is(err, windows.ERROR_TIMEOUT) {
				draining = false
				lastRead = time.Now()
				continue
			}
			// Record loss and resubscribe; an invalid handle is not an
			// empty result and must not be silently ignored.
			s.gaps.Overrun()
			s.gaps.Record(collect.Gap{Kind: collect.GapSourceOverrun, Source: collect.GapWindowsAudit, From:lastRead, To:time.Now()})
			s.log.Warn("EvtNext failed", "win32_error", err, "events_read", readCount, "observations", emittedCount)
			return fmt.Errorf("read Security events (EvtNext): %w", err)
		}
		if returned > uint32(len(handles)) {
			for _, h := range handles {
				if h != 0 {
					evtClose.Call(h)
				}
			}
			return errors.New("EvtNext returned an invalid event count")
		}
		if returned == 0 {
			draining = false
			continue
		}
		lastRead = time.Now()
		readCount += uint64(returned)
		for _, h := range handles[:returned] {
			raw, err := renderAuditXML(h)
			evtClose.Call(h)
			if err == nil {
				var o collect.Observation
				var valid bool
				o, valid, err = parseAuditFlow(raw, local, time.Now())
				if valid {
					emittedCount++
					emit(o)
				}
			}
			if err != nil {
				s.gaps.Record(collect.Gap{Kind:collect.GapSourceOverrun, Source:collect.GapWindowsAudit, From:lastCheck, To:time.Now()})
			}
		}
	}
	return nil
}
