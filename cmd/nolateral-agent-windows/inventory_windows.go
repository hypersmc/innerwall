//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"log/slog"
	"path/filepath"
	"sort"
	"unsafe"

	"github.com/nolateral/nolateral/internal/agent/inventory"
	v1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
	"golang.org/x/sys/windows"
)

var (
	iphlpapi = windows.NewLazySystemDLL("iphlpapi.dll")
	getExtendedTCPTable = iphlpapi.NewProc("GetExtendedTcpTable")
	getExtendedUDPTable = iphlpapi.NewProc("GetExtendedUdpTable")
)

const (
	tcpOwnerPIDListener = 3
	udpOwnerPID = 1
	maxTableBytes = 16 * 1024 * 1024
)

type endpointLayout struct {
	name string
	proto v1.Protocol
	family, class uintptr
	size, portOffset, pidOffset int
	stateOffset int // -1 for UDP
}

// All fields in the OWNER_PID rows have at most DWORD alignment.
// See the SDK MIB_TCP[6]ROW_OWNER_PID and MIB_UDP[6]ROW_OWNER_PID.
var endpointLayouts = []endpointLayout{
	{"tcp4", v1.Protocol_PROTOCOL_TCP, windows.AF_INET, tcpOwnerPIDListener, 24, 8, 20, 0},
	{"tcp6", v1.Protocol_PROTOCOL_TCP, windows.AF_INET6, tcpOwnerPIDListener, 56, 20, 52, 48},
	{"udp4", v1.Protocol_PROTOCOL_UDP, windows.AF_INET, udpOwnerPID, 12, 4, 8, -1},
	{"udp6", v1.Protocol_PROTOCOL_UDP, windows.AF_INET6, udpOwnerPID, 28, 20, 24, -1},
}

type endpoint struct {
	proto v1.Protocol
	port uint32
	pid uint32
}

func readEndpointTable(l endpointLayout) ([]byte, error) {
	proc := getExtendedTCPTable
	if l.proto == v1.Protocol_PROTOCOL_UDP {
		proc = getExtendedUDPTable
	}
	if err := proc.Find(); err != nil {
		return nil, err
	}
	// The table can grow between sizing and reading. Retry a bounded number
	// of times and cap allocations even if the native size is unreasonable.
	var size uint32 = 4096
	for attempt := 0; attempt < 5; attempt++ {
		if size < 4 || size > maxTableBytes {
			return nil, fmt.Errorf("invalid table size %d", size)
		}
		buf := make([]byte, int(size))
		status, _, _ := proc.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, l.family, l.class, 0)
		switch status {
		case 0:
			if size < 4 || uint64(size) > uint64(len(buf)) {
				return nil, fmt.Errorf("invalid returned size %d", size)
			}
			return buf[:size], nil
		case uintptr(windows.ERROR_INSUFFICIENT_BUFFER):
			continue
		default:
			return nil, windows.Errno(status)
		}
	}
	return nil, fmt.Errorf("table changed too quickly")
}

func parseEndpointTable(buf []byte, l endpointLayout) ([]endpoint, error) {
	if len(buf) < 4 {
		return nil, fmt.Errorf("missing row count")
	}
	count := uint64(binary.LittleEndian.Uint32(buf[:4]))
	if count > uint64((len(buf)-4)/l.size) {
		return nil, fmt.Errorf("truncated %s table: %d rows", l.name, count)
	}
	out := make([]endpoint, 0, int(count))
	for i := 0; i < int(count); i++ {
		row := buf[4+i*l.size:4+(i+1)*l.size]
		if l.stateOffset >= 0 && binary.LittleEndian.Uint32(row[l.stateOffset:]) != 2 {
			continue // MIB_TCP_STATE_LISTEN
		}
		// Ports occupy the first two bytes of a DWORD in network byte order.
		port := uint32(binary.BigEndian.Uint16(row[l.portOffset:]))
		if port == 0 {
			continue
		}
		out = append(out, endpoint{l.proto, port, binary.LittleEndian.Uint32(row[l.pidOffset:])})
	}
	return out, nil
}

func processImage(pid uint32) string {
	if pid == 0 {
		return ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer func() { _ = windows.CloseHandle(h) }()
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil || size > uint32(len(buf)) {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}

func summarizeEndpoints(endpoints []endpoint, image func(uint32) string) []*v1.ListeningService {
	type key struct {
		proto v1.Protocol
		port uint32
	}
	owners := make(map[key]uint32)
	for _, e := range endpoints {
		k := key{e.proto, e.port}
		if pid, exists := owners[k]; exists && pid != e.pid {
			owners[k] = 0 // The protocol has one row per protocol/port; ambiguous owner.
		} else if !exists {
			owners[k] = e.pid
		}
	}
	cache := make(map[uint32]string)
	out := make([]*v1.ListeningService, 0, len(owners))
	for k, pid := range owners {
		path := ""
		if pid != 0 {
			var exists bool
			path, exists = cache[pid]
			if !exists {
				path = image(pid)
				cache[pid] = path
			}
		}
		svc := &v1.ListeningService{Protocol:k.proto, Port:k.port, ProcessPath:path}
		if path != "" {
			svc.ProcessName = filepath.Base(path)
		}
		out = append(out, svc)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Protocol != out[j].Protocol {
			return out[i].Protocol < out[j].Protocol
		}
		return out[i].Port < out[j].Port
	})
	return out
}

func windowsListeningServices(log *slog.Logger) []*v1.ListeningService {
	var endpoints []endpoint
	for _, layout := range endpointLayouts {
		buf, err := readEndpointTable(layout)
		if err == nil {
			var rows []endpoint
			rows, err = parseEndpointTable(buf, layout)
			endpoints = append(endpoints, rows...)
		}
		if err != nil {
			log.Warn("Windows listening-service inventory incomplete", "table", layout.name, "error", err)
		}
	}
	return summarizeEndpoints(endpoints, processImage)
}

func windowsFacts() *v1.HostFacts {
	facts := inventory.Facts()
	facts.Os.Name = "Windows"
	version := windows.RtlGetVersion()
	if version != nil {
		facts.Os.Version = fmt.Sprintf("%d.%d.%d", version.MajorVersion, version.MinorVersion, version.BuildNumber)
		facts.Os.KernelVersion = facts.Os.Version
	}
	return facts
}
