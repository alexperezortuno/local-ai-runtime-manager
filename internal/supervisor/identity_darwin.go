//go:build darwin && cgo

package supervisor

/*
#cgo LDFLAGS: -lproc
#include <libproc.h>
#include <sys/types.h>
static int larm_identity(pid_t pid, unsigned long long *sec, unsigned long long *usec, pid_t *ppid, pid_t *pgid, char *path, int pathlen) {
	struct proc_bsdinfo info;
	if (proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, &info, sizeof(info)) != sizeof(info)) return 0;
	*sec = info.pbi_start_tvsec; *usec = info.pbi_start_tvusec; *ppid = info.pbi_ppid; *pgid = info.pbi_pgid;
	if (proc_pidpath(pid, path, (uint32_t)pathlen) <= 0) path[0] = '\0';
	return info.pbi_pid == pid;
}
*/
import "C"

import (
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"

	"local-ai-runtime/internal/supervisorcontract"
)

func physicalIdentity(pid int, executable string) (supervisorcontract.ProcessIdentity, error) {
	var sec, usec C.ulonglong
	var ppid, pgid C.pid_t
	var path [C.PROC_PIDPATHINFO_MAXSIZE]C.char
	if C.larm_identity(C.pid_t(pid), &sec, &usec, &ppid, &pgid, &path[0], C.int(len(path))) == 0 {
		return supervisorcontract.ProcessIdentity{}, fmt.Errorf("process identity unavailable")
	}
	exe := C.GoString(&path[0])
	if exe == "" {
		exe = executable
	}
	return supervisorcontract.ProcessIdentity{PID: int64(pid), PGID: int64(pgid), PPIDAtSpawn: int64(ppid), StartIdentity: fmt.Sprintf("darwin:%d:%d:%d", uint64(sec), uint64(usec), pid), BootIdentity: "darwin:boot-unavailable", Executable: exe, Verified: true}, nil
}

func processGroupMembers(pgid int64) ([]supervisorcontract.ProcessIdentity, error) {
	out, err := exec.Command("/bin/ps", "-axo", "pid=,pgid=").Output()
	if err != nil {
		return nil, err
	}
	var result []supervisorcontract.ProcessIdentity
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		pid, e1 := strconv.Atoi(fields[0])
		group, e2 := strconv.ParseInt(fields[1], 10, 64)
		if e1 != nil || e2 != nil || group != pgid {
			continue
		}
		if id, err := physicalIdentity(pid, ""); err == nil {
			result = append(result, id)
		}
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
