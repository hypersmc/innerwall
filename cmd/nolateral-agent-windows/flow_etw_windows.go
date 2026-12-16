//go:build windows

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/nolateral/nolateral/internal/agent/collect"
	v1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
	"golang.org/x/sys/windows"
)

// Win64 SDK layouts. Keep these assertions near the native entry points.
type etwWnode struct {
	BufferSize, ProviderID uint32
	HistoricalContext, Timestamp uint64
	GUID windows.GUID
	ClientContext, Flags uint32
}

type etwProperties struct {
	Wnode etwWnode
	BufferSize, MinimumBuffers, MaximumBuffers, MaximumFileSize uint32
	LogFileMode, FlushTimer, EnableFlags, AgeLimit uint32
	NumberOfBuffers, FreeBuffers, EventsLost, BuffersWritten uint32
	LogBuffersLost, RealTimeBuffersLost uint32
	LoggerThreadID uintptr
	LogFileNameOffset, LoggerNameOffset uint32
}

type etwPropertiesBuffer struct {
	Properties etwProperties
	Name [1024]uint16
	FileName [1024]uint16
}

type etwLogfile struct {
	LogFileName, LoggerName *uint16
	CurrentTime int64
	BuffersRead, ProcessTraceMode uint32
	CurrentEvent [88]byte // EVENT_TRACE
	LogfileHeader [280]byte // TRACE_LOGFILE_HEADER
	BufferCallback uintptr
	BufferSize, Filled, EventsLost uint32
	EventRecordCallback uintptr
	IsKernelTrace uint32
	Context uintptr
}

type etwEventDescriptor struct {
	ID uint16
	Version, Channel, Level, Opcode uint8
	Task uint16
	Keyword uint64
}

type etwEventRecord struct {
	Size, HeaderType, Flags, EventProperty uint16
	ThreadID, ProcessID uint32
	Timestamp int64
	Provider windows.GUID
	Descriptor etwEventDescriptor
	ProcessorTime uint64
	ActivityID windows.GUID
	BufferContext uint32
	ExtendedDataCount, UserDataLength uint16
	ExtendedData, UserData, UserContext uintptr
}

func validateETWLayout() error {
	if unsafe.Sizeof(uintptr(0)) != 8 ||
		unsafe.Sizeof(etwWnode{}) != 48 ||
		unsafe.Sizeof(etwProperties{}) != 120 ||
		unsafe.Offsetof(etwPropertiesBuffer{}.Name) != 120 ||
		unsafe.Sizeof(etwLogfile{}) != 448 ||
		unsafe.Offsetof(etwLogfile{}.EventRecordCallback) != 424 ||
		unsafe.Sizeof(etwEventRecord{}) != 112 ||
		unsafe.Offsetof(etwEventRecord{}.UserData) != 96 {
		return errors.New("ETW preview requires the supported Win64 ABI")
	}
	return nil
}

var (
	etwDLL = windows.NewLazySystemDLL("advapi32.dll")
	etwStartTrace = etwDLL.NewProc("StartTraceW")
	etwOpenTrace = etwDLL.NewProc("OpenTraceW")
	etwProcessTrace = etwDLL.NewProc("ProcessTrace")
	etwControlTrace = etwDLL.NewProc("ControlTraceW")
	etwCloseTrace = etwDLL.NewProc("CloseTrace")

	etwTCPProvider = windows.GUID{Data1:0x9a280ac0, Data2:0xc8e0, Data3:0x11d1, Data4:[8]byte{0x84,0xe2,0,0xc0,0x4f,0xb9,0x98,0xa2}}
	etwUDPProvider = windows.GUID{Data1:0xbf3a50c5, Data2:0xa9c9, Data3:0x4988, Data4:[8]byte{0xa0,5,0x2d,0xf0,0xb7,0xc8,0x0f,0x80}}
	etwSessionGUID = windows.GUID{Data1:0x4dc11291, Data2:0x92be, Data3:0x4d0b, Data4:[8]byte{0xb3,0x27,0xd1,0x91,0x3e,0x74,0xc4,0x12}}
	activeETW atomic.Pointer[etwRun]
	// NewCallback allocates process-lifetime callback slots. Allocate once,
	// not on every collector restart.
	etwCallback = syscall.NewCallback(etwOnEvent)
)

const (
	etwSessionName = "NoLateral-Network-ETW"
	etwSystemRealTime = 0x02000000 | 0x00000100
	etwNetworkFlags = 0x00010000 | 0x10000000
	etwProcessRealTimeRecord = 0x100 | 0x10000000
	etwQueueLimit = 4096
)

func newETWProperties() *etwPropertiesBuffer {
	p := &etwPropertiesBuffer{}
	p.Properties.Wnode = etwWnode{
		BufferSize:uint32(unsafe.Sizeof(*p)), GUID:etwSessionGUID,
		ClientContext:1, Flags:0x00020000,
	}
	p.Properties.LoggerNameOffset = uint32(unsafe.Offsetof(p.Name))
	p.Properties.BufferSize = 64 // KiB
	p.Properties.MinimumBuffers = 4
	p.Properties.MaximumBuffers = 64
	p.Properties.FlushTimer = 1
	p.Properties.LogFileMode = etwSystemRealTime
	p.Properties.EnableFlags = etwNetworkFlags
	return p
}

// Query/stop need space for both returned strings even though the
// session itself never writes an ETL file.
func etwControlProperties() *etwPropertiesBuffer {
	p := &etwPropertiesBuffer{}
	p.Properties.Wnode.BufferSize = uint32(unsafe.Sizeof(*p))
	p.Properties.Wnode.GUID = etwSessionGUID
	p.Properties.Wnode.Flags = 0x00020000
	p.Properties.LoggerNameOffset = uint32(unsafe.Offsetof(p.Name))
	p.Properties.LogFileNameOffset = uint32(unsafe.Offsetof(p.FileName))
	return p
}

func etwLocalAddresses() (map[netip.Addr]bool, error) {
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

type etwAccept struct {
	a, b netip.Addr
	ap, bp uint16
	pid uint32
	outbound bool
}

// Classic TcpIp version 2 Accept events share the prefix of the documented
// IPv4/IPv6 payloads. Do not decode unknown event versions on a guess.
func decodeETWAccept(version, opcode uint8, data []byte) (etwAccept, bool, error) {
	if opcode != 15 && opcode != 31 {
		return etwAccept{}, false, nil
	}
	return decodeETWOpen(version, opcode, data)
}

func decodeETWOpen(version, opcode uint8, data []byte) (etwAccept, bool, error) {
	if opcode != 15 && opcode != 31 && opcode != 12 && opcode != 28 {
		return etwAccept{}, false, nil
	}
	if version != 2 {
		return etwAccept{}, false, fmt.Errorf("unsupported TCP open version %d", version)
	}
	n := 4
	if opcode == 31 || opcode == 28 {
		n = 16
	}
	if len(data) < 8+2*n+4 {
		return etwAccept{}, false, errors.New("truncated TCP open event")
	}
	a, ok := netip.AddrFromSlice(data[8:8+n])
	if !ok {
		return etwAccept{}, false, errors.New("invalid ETW address")
	}
	b, ok := netip.AddrFromSlice(data[8+n:8+2*n])
	if !ok {
		return etwAccept{}, false, errors.New("invalid ETW address")
	}
	return etwAccept{
		a:a.Unmap(), b:b.Unmap(), pid:binary.LittleEndian.Uint32(data), outbound:opcode==12 || opcode==28,
		ap:binary.BigEndian.Uint16(data[8+2*n:]), bp:binary.BigEndian.Uint16(data[10+2*n:]),
	}, true, nil
}

func orientETWAccept(e etwAccept, local map[netip.Addr]bool, at time.Time) (collect.Observation, bool) {
	// Accept is a passive open. Orient by the local endpoint rather than
	// assuming the source/destination ordering of a particular stack build.
	if local[e.a] == local[e.b] || !e.a.IsGlobalUnicast() || !e.b.IsGlobalUnicast() {
		return collect.Observation{}, false
	}
	src, dst, port := e.a, e.b, e.bp
	if local[e.a] {
		src, dst, port = e.b, e.a, e.ap
	}
	direction := v1.Direction_DIRECTION_INBOUND
	if e.outbound {
		// Connect is an active open: the local endpoint is the initiator,
		// and the service port belongs to the remote responder.
		direction = v1.Direction_DIRECTION_OUTBOUND
		src, dst = dst, src
		port = e.ap
		if local[e.a] { port = e.bp }
	}
	if port == 0 {
		return collect.Observation{}, false
	}
	return collect.Observation{
		At:at, Src:src, Dst:dst, DstPort:port,
		Protocol:v1.Protocol_PROTOCOL_TCP, Direction:direction, Decision:v1.PolicyDecision_POLICY_DECISION_OBSERVED,
		Connections:1,
	}, true
}

type etwRun struct {
	queue chan etwAccept
	udpQueue chan etwUDPEvent
	udpDropped, udpInvalid atomic.Uint64
	tcp, udp, accepts, connects, dropped, invalid atomic.Uint64
	outboundEnabled *atomic.Bool
}

// The callback must not block, retain native memory or perform process
// lookups. Copy only a decoded Accept tuple into a bounded Go queue.
func etwOnEvent(ptr uintptr) uintptr {
	run := activeETW.Load()
	if run == nil || ptr == 0 {
		return 0
	}
	event := (*etwEventRecord)(unsafe.Pointer(ptr))
	if event.Provider == etwUDPProvider {
		run.udp.Add(1)
		if run.udpQueue == nil { return 0 }
		op := event.Descriptor.Opcode
		if op != 10 && op != 11 && op != 26 && op != 27 { return 0 }
		if event.UserData == 0 { run.udpInvalid.Add(1); return 0 }
		data := unsafe.Slice((*byte)(unsafe.Pointer(event.UserData)), int(event.UserDataLength))
		e, ok := decodeETWUDP(event.Descriptor.Version, op, data)
		if !ok { run.udpInvalid.Add(1); return 0 }
		select {
		case run.udpQueue <- e:
		default: run.udpDropped.Add(1)
		}
		return 0
	}
	if event.Provider != etwTCPProvider {
		return 0
	}
	run.tcp.Add(1)
	op := event.Descriptor.Opcode
	switch op {
	case 15, 31:
		run.accepts.Add(1)
	case 12, 28:
		run.connects.Add(1)
		if run.outboundEnabled == nil || !run.outboundEnabled.Load() {
			return 0
		}
	default:
		return 0
	}
	if event.UserData == 0 {
		run.invalid.Add(1)
		return 0
	}
	data := unsafe.Slice((*byte)(unsafe.Pointer(event.UserData)), int(event.UserDataLength))
	e, ok, err := decodeETWOpen(event.Descriptor.Version, op, data)
	if err != nil || !ok {
		run.invalid.Add(1)
		return 0
	}
	select {
	case run.queue <- e:
	default:
		run.dropped.Add(1)
	}
	return 0
}

type windowsETWSource struct {
	log *slog.Logger
	gaps *collect.Gaps
	outboundEnabled *atomic.Bool
	udpEnabled bool
	udpInboundPorts map[uint16]bool
}

func (s *windowsETWSource) EvidenceGaps() (*collect.Gaps, collect.GapSource) {
	return s.gaps, collect.GapWindowsETW
}

func (s *windowsETWSource) Run(ctx context.Context, emit func(collect.Observation)) error {
	if err := validateETWLayout(); err != nil {
		return err
	}
	for _, proc := range []*windows.LazyProc{etwStartTrace, etwOpenTrace, etwProcessTrace, etwControlTrace, etwCloseTrace} {
		if err := proc.Find(); err != nil {
			return err
		}
	}
	local, err := etwLocalAddresses()
	if err != nil {
		return err
	}
	run := &etwRun{queue:make(chan etwAccept, etwQueueLimit), outboundEnabled:s.outboundEnabled}
	if s.udpEnabled { run.udpQueue = make(chan etwUDPEvent, etwQueueLimit) }
	if !activeETW.CompareAndSwap(nil, run) {
		return errors.New("another NoLateral ETW consumer is active in this process")
	}
	defer activeETW.CompareAndSwap(run, nil)
	name, err := windows.UTF16PtrFromString(etwSessionName)
	if err != nil {
		return err
	}
	props := newETWProperties()
	var session uint64
	status, _, _ := etwStartTrace.Call(uintptr(unsafe.Pointer(&session)), uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(props)))
	if status != 0 {
		// In particular, never attach to or stop an existing named session.
		return fmt.Errorf("StartTraceW %s: %w", etwSessionName, syscall.Errno(status))
	}
	stopSession := func() {
		p := etwControlProperties()
		rc, _, _ := etwControlTrace.Call(uintptr(session), 0, uintptr(unsafe.Pointer(p)), 1)
		if rc != 0 {
			s.log.Warn("ETW session stop failed", "win32_error", syscall.Errno(rc))
		}
	}
	logfile := &etwLogfile{LoggerName:name, ProcessTraceMode:etwProcessRealTimeRecord, EventRecordCallback:etwCallback}
	trace, _, openErr := etwOpenTrace.Call(uintptr(unsafe.Pointer(logfile)))
	if trace == ^uintptr(0) {
		stopSession()
		return fmt.Errorf("OpenTraceW: %w", openErr)
	}
	done := make(chan uintptr, 1)
	go func() {
		h := uint64(trace)
		rc, _, _ := etwProcessTrace.Call(uintptr(unsafe.Pointer(&h)), 1, 0, 0)
		runtime.KeepAlive(logfile)
		runtime.KeepAlive(name)
		done <- rc
	}()
	finished := false
	defer func() {
		stopSession()
		rc, _, _ := etwCloseTrace.Call(trace)
		// ERROR_CTX_CLOSE_PENDING is expected if ProcessTrace is active.
		if rc != 0 && rc != 7007 {
			s.log.Warn("CloseTrace failed", "win32_error", syscall.Errno(rc))
		}
		if !finished {
			<-done
		}
	}()
	last := time.Now()
	s.gaps.Close(collect.GapWindowsETW, last)
	s.log.Info("Windows ETW network source started", "session", etwSessionName, "scope", "TCP accept and negotiated connect", "udp_preview", s.udpEnabled, "audit_required", false)
	udp := newUDPTracker(last, s.udpInboundPorts, udpTrackLimit)
	var udpInbound, udpOutbound, udpUnknown, udpCapacityDrops, prevUDPCapacity, prevUDPDrop, prevUDPInvalid, checkedUDPDrop, checkedUDPInvalid uint64
	ticker := time.NewTicker(5*time.Second)
	defer ticker.Stop()
	var prevEvents, prevBuffers uint32
	var prevDropped, prevInvalid, emitted, outboundEmitted, unoriented, prevUnoriented uint64
	for {
		select {
		case <-ctx.Done():
			return nil
		case rc := <-done:
			finished = true
			return fmt.Errorf("ProcessTrace ended unexpectedly: status %d", rc)
		case e := <-run.queue:
			if e.outbound && (s.outboundEnabled == nil || !s.outboundEnabled.Load()) { continue }
			o, ok := orientETWAccept(e, local, time.Now())
			if !ok {
				if e.a.IsGlobalUnicast() && e.b.IsGlobalUnicast() && !local[e.a] && !local[e.b] {
					unoriented++
				}
				continue
			}
			if path := processImage(e.pid); path != "" {
				o.ProcessName = filepath.Base(path)
			}
			emit(o)
			if e.outbound { outboundEmitted++ } else { emitted++ }
		case e := <-run.udpQueue:
			now := time.Now()
			// A loss makes first-observed packet direction unreliable. Reset
			// before classifying another queued event and warm up again.
			drop, invalid := run.udpDropped.Load(), run.udpInvalid.Load()
			if drop != checkedUDPDrop || invalid != checkedUDPInvalid {
				udp.reset(now)
				checkedUDPDrop, checkedUDPInvalid = drop, invalid
			}
			o, disposition := udp.observe(e, local, now)
			switch disposition {
			case udpUnknownDirection:
				udpUnknown++
			case udpTableFull:
				udpCapacityDrops++
			case udpNewObservation:
				if o.Direction == v1.Direction_DIRECTION_OUTBOUND && (s.outboundEnabled == nil || !s.outboundEnabled.Load()) {
					continue
				}
				if path := processImage(e.pid); path != "" { o.ProcessName = filepath.Base(path) }
				emit(o)
				if o.Direction == v1.Direction_DIRECTION_OUTBOUND { udpOutbound++ } else { udpInbound++ }
			}
		case <-ticker.C:
			now := time.Now()
			if s.udpEnabled { udp.expire(now) }
			if updated, err := etwLocalAddresses(); err == nil {
				local = updated
			} else {
				s.log.Warn("ETW local address refresh failed", "error", err)
				s.gaps.Record(collect.Gap{Kind:collect.GapSourceOverrun, Source:collect.GapWindowsETW, From:last, To:now})
			}
			p := etwControlProperties()
			rc, _, _ := etwControlTrace.Call(uintptr(session), 0, uintptr(unsafe.Pointer(p)), 0)
			if rc != 0 {
				return fmt.Errorf("ControlTraceW query: %w", syscall.Errno(rc))
			}
			dropped, invalid := run.dropped.Load(), run.invalid.Load()
			udpDrop, udpInvalid := run.udpDropped.Load(), run.udpInvalid.Load()
			if s.udpEnabled && (p.Properties.EventsLost != prevEvents || p.Properties.RealTimeBuffersLost != prevBuffers ||
				udpDrop != checkedUDPDrop || udpInvalid != checkedUDPInvalid || udpCapacityDrops != prevUDPCapacity) {
				udp.reset(now)
				checkedUDPDrop, checkedUDPInvalid = udpDrop, udpInvalid
			}
			if p.Properties.EventsLost != prevEvents || p.Properties.RealTimeBuffersLost != prevBuffers ||
				dropped != prevDropped || invalid != prevInvalid || unoriented != prevUnoriented ||
				udpDrop != prevUDPDrop || udpInvalid != prevUDPInvalid || udpCapacityDrops != prevUDPCapacity {
				s.gaps.Overrun()
				s.gaps.Record(collect.Gap{Kind:collect.GapSourceOverrun, Source:collect.GapWindowsETW, From:last, To:now})
			}
			prevUDPDrop, prevUDPInvalid, prevUDPCapacity = udpDrop, udpInvalid, udpCapacityDrops
			prevEvents, prevBuffers = p.Properties.EventsLost, p.Properties.RealTimeBuffersLost
			prevDropped, prevInvalid, prevUnoriented = dropped, invalid, unoriented
			s.log.Info("Windows ETW network progress", "tcp_events",run.tcp.Load(), "udp_events",run.udp.Load(),
				"tcp_accepts",run.accepts.Load(), "tcp_connects",run.connects.Load(), "observations",emitted, "outbound_observations",outboundEmitted, "queue_dropped",dropped,
				"unsupported_events",invalid, "unoriented",unoriented, "etw_events_lost",prevEvents,
				"etw_buffers_lost",prevBuffers,
				"udp_inbound_observations",udpInbound, "udp_outbound_observations",udpOutbound,
				"udp_unknown_direction",udpUnknown, "udp_queue_dropped",udpDrop, "udp_unsupported_events",udpInvalid,
				"udp_capacity_dropped",udpCapacityDrops, "udp_tracked",len(udp.entries))
			last = now
		}
	}
}
