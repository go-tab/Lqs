package main

import (
	"os"
	"testing"
)

func TestCLIAsset(t *testing.T) {
	cases := map[string]string{
		"osx_arm64":        "duckdb-cli-osx-arm64.tar.gz",
		"linux_amd64":      "duckdb-cli-linux-amd64.tar.gz",
		"linux_arm64":      "duckdb-cli-linux-arm64.tar.gz",
		"linux_amd64_musl": "duckdb-cli-linux-amd64-musl.tar.gz",
		"linux_arm64_musl": "duckdb-cli-linux-arm64-musl.tar.gz",
		"windows_amd64":    "duckdb-cli-windows-amd64.tar.gz",
	}
	for platform, want := range cases {
		if got := cliAsset(platform); got != want {
			t.Errorf("cliAsset(%q) = %q, want %q", platform, got, want)
		}
	}
}

func TestValidatePlatform(t *testing.T) {
	for _, platform := range []string{
		"osx_amd64", "osx_arm64", "linux_amd64", "linux_arm64",
		"linux_amd64_musl", "linux_arm64_musl", "windows_amd64", "windows_arm64",
	} {
		if err := validatePlatform(platform); err != nil {
			t.Errorf("validatePlatform(%q) 应通过: %v", platform, err)
		}
	}
	for _, platform := range []string{"", "linux_amd64_glibc", "linux_riscv64_musl", "../etc"} {
		if err := validatePlatform(platform); err == nil {
			t.Errorf("validatePlatform(%q) 应被拒绝", platform)
		}
	}
}

func TestLoaderName(t *testing.T) {
	cases := map[string]string{
		"linux_amd64_musl": "ld-musl-x86_64.so.1",
		"linux_arm64_musl": "ld-musl-aarch64.so.1",
		"linux_amd64":      "",
		"osx_arm64":        "",
	}
	for platform, want := range cases {
		if got := loaderName(platform); got != want {
			t.Errorf("loaderName(%q) = %q, want %q", platform, got, want)
		}
	}
}

func TestCopyLoaderRejectsEmptyFile(t *testing.T) {
	source := t.TempDir() + "/empty.so"
	if err := os.WriteFile(source, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := copyLoader(source, t.TempDir()+"/ld.so"); err == nil {
		t.Fatal("空加载器文件应被拒绝")
	}
}

func TestAlpineArch(t *testing.T) {
	cases := map[string]string{
		"linux_amd64_musl": "x86_64",
		"linux_arm64_musl": "aarch64",
		"linux_amd64":      "",
		"osx_arm64":        "",
	}
	for platform, want := range cases {
		if got := alpineArch(platform); got != want {
			t.Errorf("alpineArch(%q) = %q, want %q", platform, got, want)
		}
	}
}

func TestMuslAPKPattern(t *testing.T) {
	index := `<a href="musl-dev-1.2.5-r4.apk">dev</a> <a href="musl-1.2.5-r4.apk">musl</a>`
	got := muslAPKPattern.FindAllString(index, -1)
	if len(got) != 1 || got[0] != "musl-1.2.5-r4.apk" {
		t.Fatalf("索引解析结果 = %v，期望只取 musl 主包", got)
	}
}
