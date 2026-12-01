//go:build !linux && !(darwin && cgo)

package supervisor

import (
	"errors"
	"local-ai-runtime/internal/supervisorcontract"
	"os"
)

func physicalIdentity(int, string) (supervisorcontract.ProcessIdentity, error) {
	return supervisorcontract.ProcessIdentity{}, errors.New("process identity unsupported on this platform")
}
func processGroupMembers(int64) ([]supervisorcontract.ProcessIdentity, error) {
	return nil, errors.New("process enumeration unsupported on this platform")
}
func verifyPhysicalIdentity(supervisorcontract.ProcessIdentity) (supervisorcontract.ProcessIdentity, error) {
	return supervisorcontract.ProcessIdentity{}, errors.New("process identity unsupported on this platform")
}
func executableOwnedByCurrentUser(os.FileInfo) bool { return false }
