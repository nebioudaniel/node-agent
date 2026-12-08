//go:build windows

package runtime

import "os/exec"

// Windows has no POSIX process groups. llama-server is a single process, so
// terminating that process is enough. These helpers keep the supervisor source
// platform-neutral.
func configureProcessGroup(cmd *exec.Cmd) {}

func interruptProcessGroup(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
