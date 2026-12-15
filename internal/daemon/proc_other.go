//go:build !windows && !linux

package daemon

import "syscall"

// Darwin 等平台没有 Pdeathsig；由进程组终止与部署侧 cgroup 兜底。
func setParentDeathSignal(_ *syscall.SysProcAttr) {}
