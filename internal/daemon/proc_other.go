//go:build !windows && !linux

package daemon

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// Darwin 等平台没有 Pdeathsig；由进程组终止与部署侧 cgroup 兜底。
func setParentDeathSignal(_ *syscall.SysProcAttr) {}

// listEngineProcesses 用 pgrep -fl 拿全命令行，再按 CLI 原始路径与 quack_serve 启动串识别。
// 平台没有 pgrep 或无匹配（退出码 1）时返回 nil，交由锁内状态兜底，不视为启动失败。
func listEngineProcesses(cliPath string) []engineProc {
	out, err := exec.Command("pgrep", "-fl", "quack_serve").Output()
	if err != nil {
		return nil
	}
	var procs []engineProc
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 {
			continue
		}
		pid, err := strconv.Atoi(parts[0])
		if err != nil || pid <= 0 {
			continue
		}
		// 守护启动的引擎自成进程组（pgid == pid），无需依赖 ps 再查一次。
		if p, ok := parseEngineCmdline(parts[1], cliPath, pid, pid); ok {
			procs = append(procs, p)
		}
	}
	return procs
}
