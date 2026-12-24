//go:build linux || darwin

package plugins

import (
	"os/exec"
	"runtime"

	"golang.org/x/sys/unix"
)

func configureCommand(*exec.Cmd) {}
func workerLimits() error {
	for resource, cap := range map[int]uint64{unix.RLIMIT_CPU: 6, unix.RLIMIT_CORE: 0, unix.RLIMIT_FSIZE: 0} {
		var limit unix.Rlimit
		if err := unix.Getrlimit(resource, &limit); err != nil {
			return err
		}
		limit.Max = min(limit.Max, cap)
		limit.Cur = min(limit.Cur, limit.Max)
		if err := unix.Setrlimit(resource, &limit); err != nil {
			return err
		}
	}
	if runtime.GOOS == "linux" && !raceBuild() {
		// Leave room for the Go runtime's reserved (not committed) arenas.
		var limit unix.Rlimit
		if err := unix.Getrlimit(unix.RLIMIT_AS, &limit); err != nil {
			return err
		}
		limit.Max = min(limit.Max, 2<<30)
		limit.Cur = min(limit.Cur, limit.Max)
		if err := unix.Setrlimit(unix.RLIMIT_AS, &limit); err != nil {
			return err
		}
	}
	return nil
}
