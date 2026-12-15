//go:build windows

package main

import (
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"

	v1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

func TestEndpointLayouts(t *testing.T) {
	// Independent SDK offsets for the four OWNER_PID row layouts.
	for i, fixture := range []struct{ size, port, pid, state int }{
		{24, 8, 20, 0}, {56, 20, 52, 48},
		{12, 4, 8, -1}, {28, 20, 24, -1},
	} {
		l := endpointLayouts[i]
		t.Run(l.name, func(t *testing.T) {
			buf := make([]byte, 4+2*fixture.size)
			binary.LittleEndian.PutUint32(buf, 2)
			for j := 0; j < 2; j++ {
				row := buf[4+j*fixture.size:]
				binary.BigEndian.PutUint16(row[fixture.port:], 8443)
				binary.LittleEndian.PutUint32(row[fixture.pid:], 1234)
				if fixture.state >= 0 {
					binary.LittleEndian.PutUint32(row[fixture.state:], uint32(2+j))
				}
			}
			got, err := parseEndpointTable(buf, l)
			want := 2
			if fixture.state >= 0 {
				want = 1
			}
			if err != nil || len(got) != want || got[0].port != 8443 || got[0].pid != 1234 || got[0].proto != l.proto {
				t.Fatalf("unexpected endpoints: %v, %v", got, err)
			}
			if _, err := parseEndpointTable(buf[:len(buf)-1], l); err == nil {
				t.Fatal("accepted truncated table")
			}
			binary.LittleEndian.PutUint32(buf, ^uint32(0))
			if _, err := parseEndpointTable(buf, l); err == nil {
				t.Fatal("accepted unbounded row count")
			}
		})
	}
}

func TestSummarizeEndpoints(t *testing.T) {
	tcp, udp := v1.Protocol_PROTOCOL_TCP, v1.Protocol_PROTOCOL_UDP
	calls := 0
	got := summarizeEndpoints([]endpoint{
		{tcp, 443, 7}, {tcp, 443, 7}, {tcp, 445, 7},
		{udp, 443, 8}, {udp, 443, 9},
	}, func(pid uint32) string {
		calls++
		if pid != 7 {
			t.Fatalf("unexpected lookup of PID %d", pid)
		}
		return filepath.Join("C:\\", "lab", "demo.exe")
	})
	if len(got) != 3 || calls != 1 {
		t.Fatalf("unexpected summary: %v, lookups %d", got, calls)
	}
	for _, svc := range got {
		if svc.Protocol == tcp && svc.ProcessName != "demo.exe" {
			t.Fatalf("missing process name: %v", svc)
		}
		if svc.Protocol == udp && svc.ProcessPath != "" {
			t.Fatalf("ambiguous owner was attributed: %v", svc)
		}
	}
}

func TestNativeListeningServices(t *testing.T) {
	for _, family := range []string{"4", "6"} {
		t.Run("IPv"+family, func(t *testing.T) {
			host := "127.0.0.1:0"
			if family == "6" {
				host = "[::1]:0"
			}
			listener, err := net.Listen("tcp"+family, host)
			if err != nil {
				if family == "6" {
					t.Skipf("IPv6 unavailable: %v", err)
				}
				t.Fatal(err)
			}
			defer listener.Close()
			packet, err := net.ListenPacket("udp"+family, host)
			if err != nil {
				t.Fatal(err)
			}
			defer packet.Close()
			tcpPort := uint32(listener.Addr().(*net.TCPAddr).Port)
			udpPort := uint32(packet.LocalAddr().(*net.UDPAddr).Port)
			if processImage(uint32(os.Getpid())) == "" {
				t.Fatal("could not resolve own process")
			}
			log := slog.New(slog.NewTextHandler(io.Discard, nil))
			services := windowsListeningServices(log)
			tcpFound, udpFound := false, false
			for _, svc := range services {
				if svc.Protocol == v1.Protocol_PROTOCOL_TCP && svc.Port == tcpPort && svc.ProcessPath != "" {
					tcpFound = true
				}
				if svc.Protocol == v1.Protocol_PROTOCOL_UDP && svc.Port == udpPort && svc.ProcessPath != "" {
					udpFound = true
				}
			}
			if !tcpFound || !udpFound {
				t.Fatalf("own listeners not found with process path: TCP=%v UDP=%v", tcpFound, udpFound)
			}
		})
	}
}
