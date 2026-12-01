//go:build linux

package supervisor

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"local-ai-runtime/internal/supervisorcontract"
)

func physicalIdentity(pid int, executable string) (supervisorcontract.ProcessIdentity, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return supervisorcontract.ProcessIdentity{}, err
	}
	end := strings.LastIndex(string(data), ")")
	if end < 0 {
		return supervisorcontract.ProcessIdentity{}, fmt.Errorf("invalid process stat")
	}
	fields := strings.Fields(string(data)[end+2:])
	if len(fields) < 20 {
		return supervisorcontract.ProcessIdentity{}, fmt.Errorf("incomplete process stat")
	}
	ppid, _ := strconv.ParseInt(fields[1], 10, 64)
	pgid, _ := strconv.ParseInt(fields[2], 10, 64)
	start := fields[19]
	exe, _ := filepath.EvalSymlinks(fmt.Sprintf("/proc/%d/exe", pid))
	if exe == "" {
		exe = executable
	}
	return supervisorcontract.ProcessIdentity{PID: int64(pid), PGID: pgid, PPIDAtSpawn: ppid, StartIdentity: "linux:" + start, BootIdentity: bootIdentity(), Executable: exe, Verified: true}, nil
}

func bootIdentity() string {
	if data, err := os.ReadFile("/proc/sys/kernel/random/boot_id"); err == nil {
		return "linux:" + strings.TrimSpace(string(data))
	}
	return "UNAVAILABLE"
}

func processGroupMembers(pgid int64) ([]supervisorcontract.ProcessIdentity, error) {
	file, err := os.Open("/proc")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	entries, err := file.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	var result []supervisorcontract.ProcessIdentity
	for _, name := range entries {
		pid, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		id, err := physicalIdentity(pid, "")
		if err != nil || id.PGID != pgid {
			continue
		}
		result = append(result, id)
	}
	return result, nil
}

func verifyPhysicalIdentity(expected supervisorcontract.ProcessIdentity) (supervisorcontract.ProcessIdentity, error) {
	actual, err := physicalIdentity(int(expected.PID), expected.Executable)
	if err != nil {
		return supervisorcontract.ProcessIdentity{}, err
	}
	if actual.StartIdentity != expected.StartIdentity || actual.PGID != expected.PGID {
		return supervisorcontract.ProcessIdentity{}, fmt.Errorf("physical process identity mismatch")
	}
	return actual, nil
}

func executableOwnedByCurrentUser(info os.FileInfo) bool {
	if info == nil || info.Sys() == nil {
		return false
	}
	v := reflect.ValueOf(info.Sys()).Elem().FieldByName("Uid")
	return v.IsValid() && (int(v.Uint()) == os.Geteuid() || int(v.Uint()) == 0)
}
