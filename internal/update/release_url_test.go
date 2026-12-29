package update

import "testing"

func TestValidateReleaseURL(t *testing.T) {
	valid := []struct {
		name string
		url  string
	}{
		{"官方仓库根路径无尾斜杠", "https://github.com/orzlees/display-kvm"},
		{"官方仓库根路径带尾斜杠", "https://github.com/orzlees/display-kvm/"},
		{"合法发布列表页", "https://github.com/orzlees/display-kvm/releases"},
		{"合法标签发布页", "https://github.com/orzlees/display-kvm/releases/tag/v26.02.01"},
		{"合法预发布标签页", "https://github.com/orzlees/display-kvm/releases/tag/v26.02.01-rc.1"},
		{"大写主机名规范兼容", "https://GitHub.com/orzlees/display-kvm/releases/tag/v1.0.0"},
	}
	for _, tc := range valid {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			if err := ValidateReleaseURL(tc.url); err != nil {
				t.Fatalf("期望放行合法链接 %q，实际报错: %v", tc.url, err)
			}
		})
	}

	invalid := []struct {
		name string
		url  string
	}{
		{"空字符串", ""},
		{"首尾空格", " https://github.com/orzlees/display-kvm/releases "},
		{"明文HTTP协议", "http://github.com/orzlees/display-kvm/releases"},
		{"非HTTP协议", "javascript:alert(1)"},
		{"Opaque格式", "https:github.com/orzlees/display-kvm/releases"},
		{"错误主机", "https://evil.example/orzlees/display-kvm/releases"},
		{"同后缀伪造主机", "https://evilgithub.com/orzlees/display-kvm/releases"},
		{"显式端口443", "https://github.com:443/orzlees/display-kvm/releases"},
		{"显式非标端口", "https://github.com:8443/orzlees/display-kvm/releases"},
		{"携带userinfo", "https://user:pass@github.com/orzlees/display-kvm/releases"},
		{"错误仓库", "https://github.com/other/repo/releases"},
		{"同前缀恶意仓库", "https://github.com/orzlees/display-kvm-evil/releases"},
		{"同前缀点号仓库", "https://github.com/orzlees/display-kvm.evil/releases"},
		{"明文点点穿越", "https://github.com/orzlees/display-kvm/../other/releases"},
		{"明文单点段", "https://github.com/orzlees/display-kvm/./releases"},
		{"小写编码点穿越", "https://github.com/orzlees/display-kvm/%2e%2e/other"},
		{"大写编码点穿越", "https://github.com/orzlees/display-kvm/%2E%2E/other"},
		{"编码斜杠绕过", "https://github.com/orzlees/display-kvm%2f..%2fother"},
		{"编码反斜杠绕过", "https://github.com/orzlees/display-kvm/%5cother"},
		{"原始反斜杠", `https://github.com/orzlees/display-kvm\..\other`},
		{"包含查询串", "https://github.com/orzlees/display-kvm/releases?foo=bar"},
		{"包含空查询问号", "https://github.com/orzlees/display-kvm/releases?"},
		{"包含Fragment片段", "https://github.com/orzlees/display-kvm/releases#section"},
		{"包含空Fragment井号", "https://github.com/orzlees/display-kvm/releases#"},
		{"ASCII空格", "https://github.com/orzlees/display-kvm/releases tag"},
		{"ASCII制表符", "https://github.com/orzlees/display-kvm/releases\t"},
		{"ASCII换行", "https://github.com/orzlees/display-kvm/releases\nhttps://evil.example"},
		{"ASCII回车", "https://github.com/orzlees/display-kvm/releases\r"},
		{"ASCII_NUL", "https://github.com/orzlees/display-kvm/releases\x00"},
		{"ASCII_DEL", "https://github.com/orzlees/display-kvm/releases\x7f"},
		{"Unicode不间断空格U+00A0", "https://github.com/orzlees/display-kvm/releases\u00a0"},
		{"Unicode全角空格U+3000", "https://github.com/orzlees/display-kvm/releases\u3000"},
		{"C1控制符NEL_U+0085", "https://github.com/orzlees/display-kvm/releases\u0085"},
		{"C1控制符DCS_U+0090", "https://github.com/orzlees/display-kvm/releases\u0090"},
		{"BiDi_LRE_U+202A", "https://github.com/orzlees/display-kvm/releases/\u202av1"},
		{"BiDi_RLO_U+202E", "https://github.com/orzlees/display-kvm/releases/\u202ev1"},
		{"BiDi_LRI_U+2066", "https://github.com/orzlees/display-kvm/releases/\u2066v1"},
		{"BiDi_PDI_U+2069", "https://github.com/orzlees/display-kvm/releases/\u2069v1"},
		{"BiDi_LRM_U+200E", "https://github.com/orzlees/display-kvm/releases/\u200ev1"},
		{"BiDi_RLM_U+200F", "https://github.com/orzlees/display-kvm/releases/\u200fv1"},
		{"BiDi_ALM_U+061C", "https://github.com/orzlees/display-kvm/releases/\u061cv1"},
	}
	for _, tc := range invalid {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			if err := ValidateReleaseURL(tc.url); err == nil {
				t.Fatalf("期望拒绝非法链接 %q，实际放行", tc.url)
			}
		})
	}
}

func TestValidateReleaseURL_InvalidUTF8CfAndPercentEncoded(t *testing.T) {
	cases := []struct {
		name string
		url  string
	}{
		{"非法UTF-8原始字节", "https://github.com/orzlees/display-kvm/releases/\xff"},
		{"非法UTF-8截断序列", "https://github.com/orzlees/display-kvm/releases/\xe2\x80"},
		{"零宽空格U+200B_Cf", "https://github.com/orzlees/display-kvm/releases/\u200bv1"},
		{"零宽非连接符U+200C_Cf", "https://github.com/orzlees/display-kvm/releases/\u200cv1"},
		{"BOM_U+FEFF_Cf", "https://github.com/orzlees/display-kvm/releases/\ufeffv1"},
		{"软连字符U+00AD_Cf", "https://github.com/orzlees/display-kvm/releases/\u00adv1"},
		{"百分号编码NUL_%00", "https://github.com/orzlees/display-kvm/releases/%00"},
		{"百分号编码换行_%0a", "https://github.com/orzlees/display-kvm/releases/%0a"},
		{"百分号编码回车_%0D", "https://github.com/orzlees/display-kvm/releases/%0D"},
		{"百分号编码制表_%09", "https://github.com/orzlees/display-kvm/releases/%09"},
		{"百分号编码空格_%20", "https://github.com/orzlees/display-kvm/releases/v1%20tag"},
		{"百分号编码RLO_%e2%80%ae", "https://github.com/orzlees/display-kvm/releases/%e2%80%aev1"},
		{"百分号编码ZWSP_%e2%80%8b", "https://github.com/orzlees/display-kvm/releases/%e2%80%8bv1"},
		{"百分号编码非法UTF-8_%ff", "https://github.com/orzlees/display-kvm/releases/%ff"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateReleaseURL(tc.url); err == nil {
				t.Fatalf("期望拒绝非法链接 %q，实际放行", tc.url)
			}
		})
	}
}
