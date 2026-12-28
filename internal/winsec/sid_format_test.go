package winsec

import (
	"encoding/binary"
	"errors"
	"testing"
)

func buildTestSIDBytes(revision byte, authority uint64, subs ...uint32) []byte {
	raw := make([]byte, 8+4*len(subs))
	raw[0] = revision
	raw[1] = byte(len(subs))
	for i := 0; i < 6; i++ {
		raw[7-i] = byte(authority >> (8 * i))
	}
	for i, sub := range subs {
		binary.LittleEndian.PutUint32(raw[8+4*i:12+4*i], sub)
	}
	return raw
}

func TestFormatSIDBytesValidCases(t *testing.T) {
	maxSubs := make([]uint32, 15)
	for i := range maxSubs {
		maxSubs[i] = uint32(1000 + i)
	}
	wantSub15 := "S-1-5-1000-1001-1002-1003-1004-1005-1006-1007-1008-1009-1010-1011-1012-1013-1014"

	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{
			name: "local-system",
			raw:  buildTestSIDBytes(1, 5, 18),
			want: LocalSystemSID,
		},
		{
			name: "administrators",
			raw:  buildTestSIDBytes(1, 5, 32, 544),
			want: AdministratorsSID,
		},
		{
			name: "domain-user",
			raw:  buildTestSIDBytes(1, 5, 21, 3623811015, 3361044348, 30300820, 1013),
			want: "S-1-5-21-3623811015-3361044348-30300820-1013",
		},
		{
			name: "hex-authority-0x000102030405",
			raw:  buildTestSIDBytes(1, 0x000102030405, 42),
			want: "S-1-0x102030405-42",
		},
		{
			name: "wdk-example-hex-authority-0x28651FE848",
			raw:  buildTestSIDBytes(1, 0x28651FE848, 12, 72, 9, 110),
			want: "S-1-0x28651FE848-12-72-9-110",
		},
		{
			name: "max-decimal-authority-0xffffffff",
			raw:  buildTestSIDBytes(1, 0xffffffff, 7),
			want: "S-1-4294967295-7",
		},
		{
			name: "min-hex-authority-0x100000000",
			raw:  buildTestSIDBytes(1, 0x100000000),
			want: "S-1-0x100000000",
		},
		{
			name: "max-48bit-authority",
			raw:  buildTestSIDBytes(1, 0xffffffffffff, 0xffffffff),
			want: "S-1-0xFFFFFFFFFFFF-4294967295",
		},
		{
			name: "subcount-0",
			raw:  buildTestSIDBytes(1, 0),
			want: "S-1-0",
		},
		{
			name: "subcount-15",
			raw:  buildTestSIDBytes(1, 5, maxSubs...),
			want: wantSub15,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := formatSIDBytes(tc.raw)
			if err != nil {
				t.Fatalf("formatSIDBytes 意外失败: %v", err)
			}
			if got != tc.want {
				t.Fatalf("formatSIDBytes 结果不符: got=%q want=%q", got, tc.want)
			}
		})
	}
}

func TestFormatSIDBytesInvalidCases(t *testing.T) {
	tooManySubs := make([]byte, 8+4*16)
	tooManySubs[0] = 1
	tooManySubs[1] = 16

	subCount16Within68 := make([]byte, 68)
	subCount16Within68[0] = 1
	subCount16Within68[1] = 16

	truncated := buildTestSIDBytes(1, 5, 18)[:11]
	trailing := append(buildTestSIDBytes(1, 5, 18), 0)
	overMaxLen := append(buildTestSIDBytes(1, 5, make([]uint32, 15)...), 0, 0, 0, 0)

	cases := []struct {
		name string
		raw  []byte
	}{
		{name: "nil", raw: nil},
		{name: "empty", raw: []byte{}},
		{name: "short-7-bytes", raw: []byte{1, 0, 0, 0, 0, 0, 5}},
		{name: "wrong-revision-0", raw: buildTestSIDBytes(0, 5, 18)},
		{name: "wrong-revision-2", raw: buildTestSIDBytes(2, 5, 18)},
		{name: "subcount-16-72-bytes", raw: tooManySubs},
		{name: "subcount-16-68-bytes", raw: subCount16Within68},
		{name: "truncated-subauthority", raw: truncated},
		{name: "missing-subauthority", raw: []byte{1, 1, 0, 0, 0, 0, 0, 5}},
		{name: "trailing-byte", raw: trailing},
		{name: "over-68-bytes", raw: overMaxLen},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := formatSIDBytes(tc.raw)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("期望返回 ErrInvalidInput: got=%q err=%v", got, err)
			}
		})
	}
}
