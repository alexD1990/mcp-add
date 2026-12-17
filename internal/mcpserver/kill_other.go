//go:build !unix && !windows

package mcpserver

import "os/exec"

// killGroup does nothing here: exec.CommandContext kills the command itself,
// and WaitDelay stops us from waiting on anything it started.
func killGroup(*exec.Cmd) {}
