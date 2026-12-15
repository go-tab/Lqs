//go:build !windows

package daemon

import (
	"os/exec"
	"syscall"
)

// setProcessGroup 让引擎进程自成进程组，便于整体终止。
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
