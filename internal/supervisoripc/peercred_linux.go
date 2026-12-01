//go:build linux

package supervisoripc

import (
	"errors"
	"net"
	"os"
	"reflect"
	"syscall"
)

func peerUID(conn net.Conn) (int, error) {
	s, ok := conn.(syscall.Conn)
	if !ok {
		return 0, errors.New("peer credentials unavailable")
	}
	var cred *syscall.Ucred
	var callErr error
	raw, err := s.SyscallConn()
	if err != nil {
		return 0, err
	}
	if err := raw.Control(func(fd uintptr) {
		cred, callErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if callErr != nil || cred == nil {
		return 0, errors.New("peer credentials unavailable")
	}
	return int(cred.Uid), nil
}
func ownerUID(info os.FileInfo) int {
	if info == nil || info.Sys() == nil {
		return -1
	}
	v := reflect.ValueOf(info.Sys()).Elem().FieldByName("Uid")
	if v.IsValid() {
		return int(v.Uint())
	}
	return -1
}
