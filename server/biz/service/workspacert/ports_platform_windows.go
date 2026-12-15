//go:build windows

package workspacert

import (
	"context"
	"encoding/binary"
	"net/netip"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winAFInet                 = 2
	winAFInet6                = 23
	winTCPTableOwnerPIDListen = 3
	winMIBTCPStateListen      = 2
)

var (
	modIPHlpAPI             = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable = modIPHlpAPI.NewProc("GetExtendedTcpTable")
)

type mibTCPRowOwnerPID struct {
	State      uint32
	LocalAddr  [4]byte
	LocalPort  uint32
	RemoteAddr [4]byte
	RemotePort uint32
	OwningPID  uint32
}

type mibTCP6RowOwnerPID struct {
	LocalAddr     [16]byte
	LocalScopeID  uint32
	LocalPort     uint32
	RemoteAddr    [16]byte
	RemoteScopeID uint32
	RemotePort    uint32
	State         uint32
	OwningPID     uint32
}

func scanPlatformListeningSockets(
	_ context.Context,
	_ string,
	_ int,
	_ time.Duration,
	pidToTerm map[int]*string,
) []RawListeningSocket {
	if len(pidToTerm) == 0 {
		return nil
	}
	names := make(map[int]string, 64)
	for _, p := range snapshotWindowsProcesses() {
		names[p.pid] = p.name
	}
	var out []RawListeningSocket
	out = append(out, scanWinTCP4Listeners(pidToTerm, names)...)
	out = append(out, scanWinTCP6Listeners(pidToTerm, names)...)
	return out
}

func callGetExtendedTCPTable(family uint32) ([]byte, bool) {
	var size uint32
	r1, _, _ := procGetExtendedTcpTable.Call(
		0,
		uintptr(unsafe.Pointer(&size)),
		0,
		uintptr(family),
		winTCPTableOwnerPIDListen,
		0,
	)
	if r1 != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) || size < 4 {
		return nil, false
	}
	buf := make([]byte, size)
	r2, _, _ := procGetExtendedTcpTable.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
		0,
		uintptr(family),
		winTCPTableOwnerPIDListen,
		0,
	)
	if r2 != 0 {
		return nil, false
	}
	return buf[:size], true
}

func ntohsPort(raw uint32) int {
	return int(((raw & 0xFF) << 8) | ((raw >> 8) & 0xFF))
}

func scanWinTCP4Listeners(pidToTerm map[int]*string, names map[int]string) []RawListeningSocket {
	buf, ok := callGetExtendedTCPTable(winAFInet)
	if !ok || len(buf) < 4 {
		return nil
	}
	count := int(binary.LittleEndian.Uint32(buf[:4]))
	rowSize := int(unsafe.Sizeof(mibTCPRowOwnerPID{}))
	if count <= 0 || 4+count*rowSize > len(buf) {
		return nil
	}
	var out []RawListeningSocket
	for i := 0; i < count; i++ {
		offset := 4 + i*rowSize
		row := (*mibTCPRowOwnerPID)(unsafe.Pointer(&buf[offset]))
		pid := int(row.OwningPID)
		if row.State != winMIBTCPStateListen {
			continue
		}
		if _, owned := pidToTerm[pid]; !owned {
			continue
		}
		port := ntohsPort(row.LocalPort)
		if port < 1 || port > 65535 {
			continue
		}
		addr := netip.AddrFrom4(row.LocalAddr)
		out = append(out, RawListeningSocket{
			PID:         pid,
			ProcessName: names[pid],
			Host:        addr.String(),
			Port:        port,
		})
	}
	return out
}

func scanWinTCP6Listeners(pidToTerm map[int]*string, names map[int]string) []RawListeningSocket {
	buf, ok := callGetExtendedTCPTable(winAFInet6)
	if !ok || len(buf) < 4 {
		return nil
	}
	count := int(binary.LittleEndian.Uint32(buf[:4]))
	rowSize := int(unsafe.Sizeof(mibTCP6RowOwnerPID{}))
	if count <= 0 || 4+count*rowSize > len(buf) {
		return nil
	}
	var out []RawListeningSocket
	for i := 0; i < count; i++ {
		offset := 4 + i*rowSize
		row := (*mibTCP6RowOwnerPID)(unsafe.Pointer(&buf[offset]))
		pid := int(row.OwningPID)
		if row.State != winMIBTCPStateListen {
			continue
		}
		if _, owned := pidToTerm[pid]; !owned {
			continue
		}
		port := ntohsPort(row.LocalPort)
		if port < 1 || port > 65535 {
			continue
		}
		addr := netip.AddrFrom16(row.LocalAddr)
		out = append(out, RawListeningSocket{
			PID:         pid,
			ProcessName: names[pid],
			Host:        addr.String(),
			Port:        port,
		})
	}
	return out
}
