package main

import (
	"reflect"
	"runtime/debug"
	"testing"
)

func TestValidateToolchainAllowsMinimumAndOptionalOverride(t *testing.T) {
	cases := []struct {
		name       string
		runtimeVer string
		goEnvVer   string
		override   string
		want       string
		wantErr    bool
	}{
		{name: "exact-minimum", runtimeVer: "go1.26.10", goEnvVer: "go1.26.10", want: "go1.26.10"},
		{name: "newer-patch", runtimeVer: "go1.27.4", goEnvVer: "go1.27.4", want: "go1.27.4"},
		{name: "newer-minor", runtimeVer: "go1.28.0", goEnvVer: "go1.28.0", want: "go1.28.0"},
		{name: "override-with-prefix", runtimeVer: "go1.27.4", goEnvVer: "go1.27.4", override: "go1.27.4", want: "go1.27.4"},
		{name: "override-without-prefix", runtimeVer: "go1.27.4", goEnvVer: "go1.27.4", override: "1.27.4", want: "go1.27.4"},
		{name: "below-minimum", runtimeVer: "go1.26.9", goEnvVer: "go1.26.9", wantErr: true},
		{name: "older-minor", runtimeVer: "go1.25.5", goEnvVer: "go1.25.5", wantErr: true},
		{name: "invalid-version", runtimeVer: "devel", goEnvVer: "devel", wantErr: true},
		{name: "runtime-env-mismatch", runtimeVer: "go1.27.3", goEnvVer: "go1.27.4", wantErr: true},
		{name: "override-mismatch", runtimeVer: "go1.27.4", goEnvVer: "go1.27.4", override: "go1.27.3", wantErr: true},
		{name: "override-below-minimum", runtimeVer: "go1.27.4", goEnvVer: "go1.27.4", override: "1.26.9", wantErr: true},
		{name: "override-invalid", runtimeVer: "go1.27.4", goEnvVer: "go1.27.4", override: "not-a-version", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := validateToolchain(tc.runtimeVer, tc.goEnvVer, tc.override)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("预期失败但通过：got=%q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("预期通过但失败：%v", err)
			}
			if got != tc.want {
				t.Fatalf("工具链版本不符：got=%q want=%q", got, tc.want)
			}
		})
	}
}

func TestAllowedCoreCGOOnlyPermitsDarwinDaemon(t *testing.T) {
	cases := []struct {
		goos    string
		program string
		want    []string
	}{
		{"darwin", "displaykvmd", []string{"0", "1"}},
		{"darwin", "displaykvm", []string{"0"}},
		{"linux", "displaykvmd", []string{"0"}},
		{"linux", "displaykvm", []string{"0"}},
		{"windows", "displaykvmd", []string{"0"}},
		{"windows", "displaykvm", []string{"0"}},
	}
	for _, tc := range cases {
		t.Run(tc.goos+"-"+tc.program, func(t *testing.T) {
			got := allowedCoreCGO(tc.goos, tc.program)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("allowedCoreCGO(%q, %q) = %v, want %v", tc.goos, tc.program, got, tc.want)
			}
		})
	}
}

func TestValidateBinaryBuildInfoDarwinDaemonCGOAndStrictOthers(t *testing.T) {
	origToolchain := toolchain
	toolchain = "go1.27.4"
	t.Cleanup(func() { toolchain = origToolchain })

	makeInfo := func(goVer, entry, goos, goarch, cgo string, extra ...debug.BuildSetting) *debug.BuildInfo {
		settings := []debug.BuildSetting{
			{Key: "GOOS", Value: goos},
			{Key: "GOARCH", Value: goarch},
			{Key: "CGO_ENABLED", Value: cgo},
			{Key: "-trimpath", Value: "true"},
		}
		settings = append(settings, extra...)
		return &debug.BuildInfo{
			GoVersion: goVer,
			Path:      entry,
			Main:      debug.Module{Path: projectModule, Version: "(devel)"},
			Settings:  settings,
		}
	}

	t.Run("darwin-daemon-cgo-1-valid", func(t *testing.T) {
		info := makeInfo("go1.27.4", projectModule+"/cmd/displaykvmd", "darwin", "arm64", "1",
			debug.BuildSetting{Key: "CGO_CFLAGS", Value: "-mmacosx-version-min=13.0"},
			debug.BuildSetting{Key: "CGO_LDFLAGS", Value: "-mmacosx-version-min=13.0"},
		)
		cgo, _, err := validateBinaryBuildInfo(info, projectModule+"/cmd/displaykvmd", "darwin", "arm64", allowedCoreCGO("darwin", "displaykvmd"), "")
		if err != nil || cgo != "1" {
			t.Fatalf("darwin displaykvmd CGO=1 应通过：cgo=%q err=%v", cgo, err)
		}
	})

	t.Run("darwin-daemon-cgo-0-cross-valid", func(t *testing.T) {
		info := makeInfo("go1.27.4", projectModule+"/cmd/displaykvmd", "darwin", "amd64", "0")
		cgo, _, err := validateBinaryBuildInfo(info, projectModule+"/cmd/displaykvmd", "darwin", "amd64", allowedCoreCGO("darwin", "displaykvmd"), "")
		if err != nil || cgo != "0" {
			t.Fatalf("darwin displaykvmd 交叉编译 CGO=0 应通过：cgo=%q err=%v", cgo, err)
		}
	})

	t.Run("darwin-daemon-cgo-1-wrong-deployment-target-rejected", func(t *testing.T) {
		info := makeInfo("go1.27.4", projectModule+"/cmd/displaykvmd", "darwin", "arm64", "1",
			debug.BuildSetting{Key: "CGO_CFLAGS", Value: "-mmacosx-version-min=12.0"},
			debug.BuildSetting{Key: "CGO_LDFLAGS", Value: "-mmacosx-version-min=13.0"},
		)
		if _, _, err := validateBinaryBuildInfo(info, projectModule+"/cmd/displaykvmd", "darwin", "arm64", allowedCoreCGO("darwin", "displaykvmd"), ""); err == nil {
			t.Fatal("错误的 macOS 部署目标 CGO_CFLAGS 被接受")
		}
	})

	t.Run("darwin-cli-cgo-1-rejected", func(t *testing.T) {
		info := makeInfo("go1.27.4", projectModule+"/cmd/displaykvm", "darwin", "arm64", "1")
		if _, _, err := validateBinaryBuildInfo(info, projectModule+"/cmd/displaykvm", "darwin", "arm64", allowedCoreCGO("darwin", "displaykvm"), ""); err == nil {
			t.Fatal("darwin displaykvm CLI 启用 CGO 被接受")
		}
	})

	t.Run("linux-daemon-cgo-1-rejected", func(t *testing.T) {
		info := makeInfo("go1.27.4", projectModule+"/cmd/displaykvmd", "linux", "amd64", "1")
		if _, _, err := validateBinaryBuildInfo(info, projectModule+"/cmd/displaykvmd", "linux", "amd64", allowedCoreCGO("linux", "displaykvmd"), ""); err == nil {
			t.Fatal("linux displaykvmd 启用 CGO 被接受")
		}
	})

	t.Run("windows-daemon-cgo-1-rejected", func(t *testing.T) {
		info := makeInfo("go1.27.4", projectModule+"/cmd/displaykvmd", "windows", "amd64", "1")
		if _, _, err := validateBinaryBuildInfo(info, projectModule+"/cmd/displaykvmd", "windows", "amd64", allowedCoreCGO("windows", "displaykvmd"), ""); err == nil {
			t.Fatal("windows displaykvmd 启用 CGO 被接受")
		}
	})

	t.Run("toolchain-mismatch-rejected", func(t *testing.T) {
		info := makeInfo("go1.27.3", projectModule+"/cmd/displaykvmd", "darwin", "arm64", "0")
		if _, _, err := validateBinaryBuildInfo(info, projectModule+"/cmd/displaykvmd", "darwin", "arm64", allowedCoreCGO("darwin", "displaykvmd"), ""); err == nil {
			t.Fatal("与当前工具链不一致的二进制被接受")
		}
	})
}
