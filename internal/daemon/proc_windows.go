//go:build windows

package daemon

import (
	"os"
	"os/exec"
)

// setProcessGroup 在 Windows 上暂不设置进程组属性。
// 引擎守护当前仅支持 linux/darwin（契约 10.5），engine.Start 在 Windows 上
// 直接返回未启用，此空实现只为保证交叉编译通过。
func setProcessGroup(cmd *exec.Cmd) {}

// keepStdinOpen 在 Windows 上不设 ExtraFiles（引擎守护当前不支持 Windows）。
func keepStdinOpen(_ *exec.Cmd, _ *os.File) {}

func terminateProcess(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func killProcessGroup(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}

func processAlive(pid int) bool {
	_, err := os.FindProcess(pid)
	return err == nil
}

// listEngineProcesses 在 Windows 上不实现：引擎守护当前不支持 Windows（契约 10.5）。
func listEngineProcesses(_ string) []engineProc { return nil }
