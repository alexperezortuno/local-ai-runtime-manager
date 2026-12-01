//go:build darwin && cgo

package supervisoripc

/*
#include <sys/socket.h>
#include <unistd.h>
static int larm_uid(int fd, uid_t *uid) { gid_t gid; return getpeereid(fd, uid, &gid); }
*/
import "C"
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
	var uid C.uid_t
	var callErr error
	raw, err := s.SyscallConn()
	if err != nil {
		return 0, err
	}
	if err := raw.Control(func(fd uintptr) {
		if C.larm_uid(C.int(fd), &uid) != 0 {
			callErr = errors.New("getpeereid failed")
		}
	}); err != nil {
		return 0, err
	}
	if callErr != nil {
		return 0, callErr
	}
	return int(uid), nil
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
