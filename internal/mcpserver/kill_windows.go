//go:build windows

package mcpserver

import (
	"os/exec"
	"strconv"
)

// killGroup kills cmd and every child process it started (such as a test
// binary started by `go test`) when a call times out or is cancelled.
func killGroup(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if err := exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(cmd.Process.Pid)).Run(); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}
