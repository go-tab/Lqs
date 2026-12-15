//go:build linux

package daemon

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// setParentDeathSignal 让内核在父进程（守护所在主进程）被强杀时终止引擎进程，
// 补上 Go 层 ctx 取消无法执行的场景（SIGKILL / OOM）。
func setParentDeathSignal(attr *syscall.SysProcAttr) {
	attr.Pdeathsig = syscall.SIGKILL
}

// listEngineProcesses 从 /proc 枚举进程，按 CLI 原始路径与 quack_serve 启动串识别遗留引擎。
// /proc 不可读或单个进程消失时跳过该项，不影响其余枚举（检测容错优先）。
func listEngineProcesses(cliPath string) []engineProc {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []engineProc
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil {
			continue
		}
		cmd := strings.ReplaceAll(string(data), "\x00", " ")
		pgid := processGroupID(pid)
		if p, ok := parseEngineCmdline(cmd, cliPath, pid, pgid); ok {
			out = append(out, p)
		}
	}
	return out
}

// processGroupID 从 /proc/<pid>/stat 取 pgrp；comm 可能含括号与空格，故先跳到最后一个 ')'。
// 其后字段依次为 state / ppid / pgrp。取不到时返回 0，由 parseEngineCmdline 用 PID 兜底。
func processGroupID(pid int) int {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0
	}
	idx := strings.LastIndex(string(data), ")")
	if idx < 0 {
		return 0
	}
	fields := strings.Fields(string(data)[idx+1:])
	if len(fields) < 3 {
		return 0
	}
	pgid, _ := strconv.Atoi(fields[2])
	return pgid
}
