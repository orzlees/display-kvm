package buildinfo

import (
	"crypto/ed25519"
	"encoding/hex"
	"reflect"
	"testing"
)

func TestIsDevBuild(t *testing.T) {
	orig := Version
	t.Cleanup(func() { Version = orig })

	cases := []struct {
		ver  string
		want bool
	}{
		{"", true},
		{"   ", true},
		{"dev", true},
		{"DEV", true},
		{"(devel)", true},
		{"0.0.0-dev", true},
		{"v26.01.05-dev", true},
		{"v26.01.05-dev.1", true},
		{"v26.01.05-DEV+abc", true},
		{"v26.01.05", false},
		{"v26.01.05-rc.1", false},
		{"1.2.3-beta.2", false},
	}
	for _, tc := range cases {
		Version = tc.ver
		if got := IsDevBuild(); got != tc.want {
			t.Errorf("IsDevBuild(%q) = %v, want %v", tc.ver, got, tc.want)
		}
	}
}

func TestTrustedUpdatePublicKeys_MergeCopyAndIgnoreInvalid(t *testing.T) {
	origExtra := ExtraTrustedKeysJSON
	origDefaults := defaultTrustedUpdatePublicKeys
	t.Cleanup(func() {
		ExtraTrustedKeysJSON = origExtra
		defaultTrustedUpdatePublicKeys = origDefaults
	})

	pubA, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pubB, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pubOverride, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var arrA, arrB [32]byte
	copy(arrA[:], pubA)
	copy(arrB[:], pubB)

	// 1) 默认空表返回空 map 与空 slice。
	defaultTrustedUpdatePublicKeys = map[string][32]byte{}
	ExtraTrustedKeysJSON = ""
	if got := TrustedUpdatePublicKeys(); len(got) != 0 {
		t.Fatalf("默认信任表应为空，实际 %d", len(got))
	}
	if ids := TrustedKeyIDs(); len(ids) != 0 {
		t.Fatalf("默认 key IDs 应为空，实际 %v", ids)
	}

	// 2) 非法 JSON 静默忽略不 panic。
	ExtraTrustedKeysJSON = "{not-valid-json"
	if got := TrustedUpdatePublicKeys(); len(got) != 0 {
		t.Fatalf("非法 JSON 应被忽略，实际 %v", got)
	}

	// 3) 合法 + 非法混合：内置公钥不可被 ExtraTrustedKeysJSON 覆盖；非法条目跳过；字典序输出。
	defaultTrustedUpdatePublicKeys = map[string][32]byte{"prod-2026-01": arrA}
	ExtraTrustedKeysJSON = `{
		"prod-2026-01": "` + hex.EncodeToString(pubOverride) + `",
		"alpha-test": "` + hex.EncodeToString(pubB) + `",
		"BAD_UPPER": "` + hex.EncodeToString(pubB) + `",
		"short-hex": "abcd",
		"bad-hex": "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"
	}`

	got := TrustedUpdatePublicKeys()
	if len(got) != 2 {
		t.Fatalf("期望 2 个合法公钥，实际 %d: %v", len(got), got)
	}
	if got["prod-2026-01"] != arrA {
		t.Fatal("内置默认公钥不应被 ExtraTrustedKeysJSON 覆盖")
	}
	if got["alpha-test"] != arrB {
		t.Fatal("ExtraTrustedKeysJSON 合法公钥未生效")
	}
	wantIDs := []string{"alpha-test", "prod-2026-01"}
	if ids := TrustedKeyIDs(); !reflect.DeepEqual(ids, wantIDs) {
		t.Fatalf("TrustedKeyIDs() = %v, want %v", ids, wantIDs)
	}

	// 4) 外部修改返回的 map 不得污染内部状态。
	delete(got, "prod-2026-01")
	got["injected"] = arrB
	fresh := TrustedUpdatePublicKeys()
	if len(fresh) != 2 || fresh["prod-2026-01"] != arrA {
		t.Fatal("TrustedUpdatePublicKeys 必须返回深拷贝")
	}
}

func TestCurrentSnapshot(t *testing.T) {
	origVer, origCommit, origDate, origExtra := Version, Commit, BuildDate, ExtraTrustedKeysJSON
	t.Cleanup(func() {
		Version, Commit, BuildDate, ExtraTrustedKeysJSON = origVer, origCommit, origDate, origExtra
	})

	Version = "v26.01.05"
	Commit = "0123456789abcdef0123456789abcdef01234567"
	BuildDate = "2026-01-05T12:00:00Z"
	ExtraTrustedKeysJSON = ""

	info := Current()
	if info.Version != Version || info.Commit != Commit || info.BuildDate != BuildDate {
		t.Fatalf("快照字段不匹配: %+v", info)
	}
	if info.IsDev {
		t.Fatal("正式版本 IsDev 应为 false")
	}
	if info.UpdaterSchemaVersion != UpdaterSchemaVersion || info.ReleaseRepo != ReleaseRepo {
		t.Fatalf("常量快照不匹配: %+v", info)
	}
	if info.TrustedKeyIDs == nil {
		t.Fatal("TrustedKeyIDs 应为非 nil 空切片以便 JSON 序列化为 []")
	}
}
