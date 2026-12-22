//go:build windows

package ports

import (
	"context"
	"encoding/binary"
	"net/netip"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	wsterm "github.com/LunaY77/ello/server/biz/service/workspacert/terminal"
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
	for _, p := range wsterm.SnapshotWindowsProcesses() {
		names[p.PID] = p.Name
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

func scanWinTCPListeners[T any](
	family uint32,
	pidToTerm map[int]*string,
	names map[int]string,
	extract func(row *T) (state, owningPID, localPort uint32, addr netip.Addr),
) []RawListeningSocket {
	buf, ok := callGetExtendedTCPTable(family)
	if !ok || len(buf) < 4 {
		return nil
	}
	count := int(binary.LittleEndian.Uint32(buf[:4]))
	var zero T
	rowSize := int(unsafe.Sizeof(zero))
	if count <= 0 || 4+count*rowSize > len(buf) {
		return nil
	}
	var out []RawListeningSocket
	for i := 0; i < count; i++ {
		offset := 4 + i*rowSize
		row := (*T)(unsafe.Pointer(&buf[offset]))
		state, owningPID, localPort, addr := extract(row)
		if state != winMIBTCPStateListen {
			continue
		}
		pid := int(owningPID)
		if _, owned := pidToTerm[pid]; !owned {
			continue
		}
		port := ntohsPort(localPort)
		if port < 1 || port > 65535 {
			continue
		}
		out = append(out, RawListeningSocket{
			PID:         pid,
			ProcessName: names[pid],
			Host:        addr.String(),
			Port:        port,
		})
	}
	return out
}

func scanWinTCP4Listeners(pidToTerm map[int]*string, names map[int]string) []RawListeningSocket {
	return scanWinTCPListeners(winAFInet, pidToTerm, names, func(row *mibTCPRowOwnerPID) (uint32, uint32, uint32, netip.Addr) {
		return row.State, row.OwningPID, row.LocalPort, netip.AddrFrom4(row.LocalAddr)
	})
}

func scanWinTCP6Listeners(pidToTerm map[int]*string, names map[int]string) []RawListeningSocket {
	return scanWinTCPListeners(winAFInet6, pidToTerm, names, func(row *mibTCP6RowOwnerPID) (uint32, uint32, uint32, netip.Addr) {
		return row.State, row.OwningPID, row.LocalPort, netip.AddrFrom16(row.LocalAddr)
	})
}
