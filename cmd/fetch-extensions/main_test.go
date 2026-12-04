package main

import "testing"

func TestValidatePlatformIncludesMusl(t *testing.T) {
	for _, platform := range []string{
		"osx_amd64", "osx_arm64", "linux_amd64", "linux_arm64",
		"linux_amd64_musl", "linux_arm64_musl", "windows_amd64",
	} {
		if err := validatePlatform(platform); err != nil {
			t.Errorf("validatePlatform(%q) 应通过: %v", platform, err)
		}
	}
	for _, platform := range []string{"", "linux_amd64_glibc", "linux_riscv64_musl"} {
		if err := validatePlatform(platform); err == nil {
			t.Errorf("validatePlatform(%q) 应被拒绝", platform)
		}
	}
}

func TestCoreURLMuslPlatform(t *testing.T) {
	got := coreURL("excel")("v2.0.1", "linux_amd64_musl")
	want := "https://extensions.duckdb.org/v2.0.1/linux_amd64_musl/excel.duckdb_extension.gz"
	if got != want {
		t.Fatalf("coreURL = %q, want %q", got, want)
	}
}
