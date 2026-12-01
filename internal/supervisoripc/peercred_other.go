//go:build !linux && !(darwin && cgo)

package supervisoripc

import (
	"errors"
	"net"
	"os"
)

func peerUID(net.Conn) (int, error) {
	return 0, errors.New("peer credentials unsupported on this platform")
}
func ownerUID(os.FileInfo) int { return -1 }
