//go:build unix

package mcpserver

import (
	"os/exec"
	"syscall"
)

// killGroup makes cmd its own process group and kills the whole group on
// timeout or cancel, so test binaries started by `go test` stop too.
func killGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
