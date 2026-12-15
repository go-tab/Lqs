//go:build !windows

package daemon

import (
	"os"
	"os/exec"
	"syscall"
)

// keepStdinOpen 把 stdin 管道的写端作为额外 FD 交给引擎进程持有，
// 同时让 cmd 保持强引用，避免 GC finalizer 关闭写端导致 stdin EOF、CLI 自行退出。
func keepStdinOpen(cmd *exec.Cmd, w *os.File) {
	cmd.ExtraFiles = []*os.File{w}
}

// setProcessGroup 让引擎进程自成进程组，便于整体终止。
func setProcessGroup(cmd *exec.Cmd) {
	attr := &syscall.SysProcAttr{Setpgid: true}
	setParentDeathSignal(attr)
	cmd.SysProcAttr = attr
}

// terminateProcess 对整个进程组发 SIGKILL（引擎自成进程组，pgid == pid），
// 避免只杀主进程而留下子进程；组终止失败时退回单进程终止。
func terminateProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}

// killProcessGroup 按进程组 ID 终止整组；取不到组时按单个 PID 兜底。
// 引擎自成进程组（Setpgid），通常 pgid 就是引擎 PID。
func killProcessGroup(pgid int) error {
	if pgid <= 0 {
		return nil
	}
	if err := syscall.Kill(-pgid, syscall.SIGKILL); err == nil {
		return nil
	}
	return syscall.Kill(pgid, syscall.SIGKILL)
}

// processAlive 判断 PID 是否仍存在；EPERM 表示进程存在但无权发信号。
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
