package discovery

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExpandPorts(t *testing.T) {
	// 9495（内嵌服务端口）始终排最前
	ports := expandPorts([]int{9500, 9495, 9499}, [2]int{})
	if len(ports) != 3 {
		t.Fatalf("expected 3 ports, got %d: %v", len(ports), ports)
	}
	if ports[0] != 9495 {
		t.Errorf("expected 9495 first, got %d", ports[0])
	}
}

func TestExpandPortsRange(t *testing.T) {
	ports := expandPorts(nil, [2]int{9490, 9496})
	// 9495 排最前，其余按范围顺序
	if ports[0] != 9495 {
		t.Errorf("expected 9495 first, got %d", ports[0])
	}
	// 应有 7 个端口：9495, 9490, 9491, 9492, 9493, 9494, 9496
	if len(ports) != 7 {
		t.Errorf("expected 7 ports, got %d: %v", len(ports), ports)
	}
}

func TestExpandPortsDedup(t *testing.T) {
	ports := expandPorts([]int{9495, 9495, 9500}, [2]int{9495, 9500})
	count := 0
	for _, p := range ports {
		if p == 9495 {
			count++
		}
	}
	if count != 1 {
		t.Errorf("expected 9495 to appear once, got %d times: %v", count, ports)
	}
}

func TestExpandPortsInvalid(t *testing.T) {
	ports := expandPorts([]int{0, -1, 70000}, [2]int{})
	if len(ports) != 0 {
		t.Errorf("expected 0 valid ports, got %v", ports)
	}
}

func TestIsQuackResponse(t *testing.T) {
	cases := []struct {
		body string
		want bool
	}{
		{"This is a DuckDB Quack RPC endpoint. Use ATTACH 'quack:...' to connect here.", true},
		{"hello world", false},
		{"", false},
		{"DuckDB Quack RPC endpoint", true},
	}
	for _, c := range cases {
		if got := isQuackResponse(c.body); got != c.want {
			t.Errorf("isQuackResponse(%q) = %v, want %v", c.body, got, c.want)
		}
	}
}

func TestScanPaths(t *testing.T) {
	tmp := t.TempDir()

	// 创建一个有效的 lqs.env + duckdb 二进制
	cliDir := filepath.Join(tmp, "bin", "duckdb", "v2.0.1", "osx_arm64")
	if err := os.MkdirAll(cliDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliDir, "duckdb"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	envContent := `LQS_PLATFORM=osx_arm64
LQS_DUCKDB_VERSION=v2.0.1
LQS_CLI=bin/duckdb/v2.0.1/osx_arm64/duckdb
LQS_EXT_DIR=extensions/duckdb
`
	envPath := filepath.Join(tmp, "lqs.env")
	if err := os.WriteFile(envPath, []byte(envContent), 0600); err != nil {
		t.Fatal(err)
	}

	// 创建一个无效的 lqs.env（CLI 不存在）
	badDir := filepath.Join(tmp, "bad")
	if err := os.MkdirAll(badDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "lqs.env"), []byte("LQS_CLI=missing/duckdb\n"), 0600); err != nil {
		t.Fatal(err)
	}

	results, err := scanPaths(context.Background(), []string{tmp}, 3)
	if err != nil {
		t.Fatalf("scanPaths failed: %v", err)
	}

	// 应该找到 2 个：一个有效，一个无效
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}

	var valid, invalid int
	for _, r := range results {
		if r.Type != ServerPotential {
			t.Errorf("expected potential type, got %s", r.Type)
		}
		if r.Error != "" {
			invalid++
			if r.Reachable {
				t.Error("invalid server should not be reachable")
			}
		} else {
			valid++
			if r.DuckDBVersion != "v2.0.1" {
				t.Errorf("expected version v2.0.1, got %s", r.DuckDBVersion)
			}
			if r.Platform != "osx_arm64" {
				t.Errorf("expected platform osx_arm64, got %s", r.Platform)
			}
		}
	}
	if valid != 1 || invalid != 1 {
		t.Errorf("expected 1 valid and 1 invalid, got %d valid and %d invalid", valid, invalid)
	}
}

func TestScanPathsDepthLimit(t *testing.T) {
	tmp := t.TempDir()

	// 深度 4 的 lqs.env
	deepDir := filepath.Join(tmp, "a", "b", "c", "d")
	if err := os.MkdirAll(deepDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deepDir, "lqs.env"), []byte("LQS_CLI=x\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// 深度 1 应该找不到深度 4 的文件
	results, err := scanPaths(context.Background(), []string{tmp}, 1)
	if err != nil {
		t.Fatalf("scanPaths failed: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("expected 0 results at depth 1, got %d", len(results))
	}

	// 深度 5 应该能找到
	results, err = scanPaths(context.Background(), []string{tmp}, 5)
	if err != nil {
		t.Fatalf("scanPaths failed: %v", err)
	}
	if len(results) != 1 {
		t.Errorf("expected 1 result at depth 5, got %d", len(results))
	}
}

func TestDiscoverIntegration(t *testing.T) {
	// 集成测试：扫描当前目录找 lqs.env（dist/lqs.env 存在）
	// 不依赖运行中的 Quack 服务
	results, err := Discover(context.Background(), Options{
		Ports:     []int{9494},
		ScanPaths: []string{"."},
		ScanDepth: 5,
		Timeout:   200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Discover failed: %v", err)
	}

	// dist/lqs.env 应该被发现
	var foundBundle bool
	for _, r := range results {
		if r.Type == ServerPotential && r.EnvPath != "" {
			foundBundle = true
			break
		}
	}
	if !foundBundle {
		t.Log("no lqs.env found in scan paths (may not exist in this environment)")
	}

	// 所有结果都应有 ID 和 Type
	for _, r := range results {
		if r.ID == "" {
			t.Error("result has empty ID")
		}
		if r.Type != ServerRunning && r.Type != ServerPotential {
			t.Errorf("unexpected type: %s", r.Type)
		}
	}
}
