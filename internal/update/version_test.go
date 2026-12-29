package update

import "testing"

func TestParseVersionValidAndNormalized(t *testing.T) {
	cases := []struct {
		raw      string
		norm     string
		isPre    bool
		build    string
		maj, min uint64
		pat      uint64
	}{
		{"v26.01.05", "26.1.5", false, "", 26, 1, 5},
		{"V26.1.5", "26.1.5", false, "", 26, 1, 5},
		{"0.0.0", "0.0.0", false, "", 0, 0, 0},
		{"v26.01.05-rc.20261107.4", "26.1.5-rc.20261107.4", true, "", 26, 1, 5},
		{"1.2.3-alpha-1.0+build.sha.5114f85", "1.2.3-alpha-1.0", true, "build.sha.5114f85", 1, 2, 3},
		{"18446744073709551615.0.0", "18446744073709551615.0.0", false, "", ^uint64(0), 0, 0},
	}
	for _, tc := range cases {
		v, err := ParseVersion(tc.raw)
		if err != nil {
			t.Fatalf("ParseVersion(%q) 意外失败: %v", tc.raw, err)
		}
		if v.Major != tc.maj || v.Minor != tc.min || v.Patch != tc.pat {
			t.Errorf("ParseVersion(%q) 核心段 = (%d,%d,%d), want (%d,%d,%d)", tc.raw, v.Major, v.Minor, v.Patch, tc.maj, tc.min, tc.pat)
		}
		if v.IsPrerelease() != tc.isPre {
			t.Errorf("IsPrerelease(%q) = %v, want %v", tc.raw, v.IsPrerelease(), tc.isPre)
		}
		if v.Normalized() != tc.norm {
			t.Errorf("Normalized(%q) = %q, want %q", tc.raw, v.Normalized(), tc.norm)
		}
		if v.BuildMeta != tc.build {
			t.Errorf("BuildMeta(%q) = %q, want %q", tc.raw, v.BuildMeta, tc.build)
		}
	}
}

func TestParseVersionRejectsInvalid(t *testing.T) {
	bad := []string{
		"", "v", "V", "vv1.2.3", "1.2", "1.2.3.4", "1..3", ".1.2", "1.2.",
		"-1.2.3", "1.-2.3", "1.2.-3", "+1.2.3",
		" 1.2.3", "1.2.3 ", "1.2.3\n", "1.2.3\t", "1.2.3\x00",
		"1.2.3-", "1.2.3-rc.", "1.2.3-.rc", "1.2.3-rc..1", "1.2.3-rc_1", "1.2.3-中文",
		"1.2.3+", "1.2.3+a+b", "1.2.3+a_b", "1.2.3+a/b", "1.2.3+a..b", "1.2.3+.a", "1.2.3+a.",
		"18446744073709551616.0.0",             // uint64 溢出
		"1.0.0-rc.18446744073709551616",        // 预发布纯数字 uint64 溢出
		"1.2.٣",                                // 非 ASCII 数字
		"dev", "(devel)",
	}
	for _, raw := range bad {
		if v, err := ParseVersion(raw); err == nil {
			t.Errorf("ParseVersion(%q) 应当拒绝，却解析为 %+v", raw, v)
		}
	}
}

func TestCompareVersionMatrix(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v26.01.05", "v26.1.5", 0},
		{"V26.01.05+build.1", "26.1.5+build.2", 0},
		{"v26.1.5-rc.2", "v26.1.5-rc.10", -1},
		{"v26.1.5-rc.20261107.4", "v26.1.5-rc.20261107.10", -1},
		{"v26.1.5-rc.1", "v26.1.5", -1},
		{"v26.1.5", "v26.1.5-rc.1", 1},
		{"1.0.0-1", "1.0.0-alpha", -1},       // 纯数字 < 非纯数字
		{"1.0.0-alpha", "1.0.0-1", 1},        // 非纯数字 > 纯数字
		{"1.0.0-alpha", "1.0.0-beta", -1},    // ASCII 字典序
		{"1.0.0-Beta", "1.0.0-alpha", -1},    // ASCII 'B' < 'a'
		{"1.0.0-alpha", "1.0.0-alpha.1", -1}, // 前缀相等较长者大
		{"1.0.0-alpha.1", "1.0.0-alpha", 1},
		{"1.2.3", "1.2.4", -1},
		{"1.3.0", "1.2.99", 1},
		{"2.0.0", "1.99.99", 1},
		{"1.0.0-rc.02", "1.0.0-rc.2", 0},
	}
	for _, tc := range cases {
		got, err := CompareVersion(tc.a, tc.b)
		if err != nil {
			t.Fatalf("CompareVersion(%q, %q) 失败: %v", tc.a, tc.b, err)
		}
		if got != tc.want {
			t.Errorf("CompareVersion(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
		// 对称性校验
		rev, err := CompareVersion(tc.b, tc.a)
		if err != nil || rev != -tc.want {
			t.Errorf("对称性失败 CompareVersion(%q, %q) = (%d, %v), want %d", tc.b, tc.a, rev, err, -tc.want)
		}
	}
}
