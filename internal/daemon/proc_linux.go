//go:build linux

package daemon

import "syscall"

// setParentDeathSignal 让内核在父进程（守护所在主进程）被强杀时终止引擎进程，
// 补上 Go 层 ctx 取消无法执行的场景（SIGKILL / OOM）。
func setParentDeathSignal(attr *syscall.SysProcAttr) {
	attr.Pdeathsig = syscall.SIGKILL
}
