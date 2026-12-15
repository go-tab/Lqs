//go:build windows

package daemon

import "os/exec"

// setProcessGroup 在 Windows 上暂不设置进程组属性。
// 引擎守护当前仅支持 linux/darwin（契约 10.5），engine.Start 在 Windows 上
// 直接返回未启用，此空实现只为保证交叉编译通过。
func setProcessGroup(cmd *exec.Cmd) {}
