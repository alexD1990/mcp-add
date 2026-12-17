//go:build unix

package mcpserver

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// killGroup makes cmd its own process group and kills the whole group on
// timeout or cancel, so test binaries started by `go test` stop too.
func killGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		} else {
			return err
		}
	}
}
