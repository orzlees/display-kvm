package cli

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/orzlee/displayKvm/internal/model"
)

func TestVCPGetAndSetPresetsHexAndZeroValue(t *testing.T) {
	cfg := fixtureConfig()
	max100 := uint16(100)

	t.Run("非法参数在连接前拒绝", func(t *testing.T) {
		for _, args := range [][]string{
			{"vcp"},
			{"vcp", "bad"},
			{"vcp", "get"},
			{"vcp", "get", "--display", "left"},
			{"vcp", "get", "--display", "left", "--code", "0"},
			{"vcp", "get", "--display", "left", "--code", "0x00"},
			{"vcp", "get", "--display", "left", "--code", "256"},
			{"vcp", "get", "--display", "left", "--code", "unknown"},
			{"vcp", "set", "--display", "left", "--code", "brightness"}, // 缺 --value
			{"vcp", "set", "--display", "left", "--code", "brightness", "--value", ""},
			{"vcp", "set", "--display", "left", "--code", "brightness", "--value", "-1"},
			{"vcp", "set", "--display", "left", "--code", "brightness", "--value", "65536"},
		} {
			f := &fakeClient{cfg: cfg}
			got := invoke(context.Background(), f, append([]string{"--json"}, args...)...)
			if got.code != ExitUsage || got.dials != 0 {
				t.Fatalf("非法 VCP 参数未被无连接拒绝: args=%v got=%+v", args, got)
			}
		}
	})

	t.Run("vcp get 支持命名预设、十进制与十六进制", func(t *testing.T) {
		cases := []struct {
			raw  string
			want uint8
		}{
			{"brightness", model.VCPBrightness},
			{"LUMINANCE", model.VCPBrightness},
			{"contrast", model.VCPContrast},
			{"volume", model.VCPVolume},
			{"mute", model.VCPMute},
			{"16", 0x10},
			{"0x12", 0x12},
			{"0X62", 0x62},
		}
		for _, tc := range cases {
			t.Run(tc.raw, func(t *testing.T) {
				var seenReq model.VCPReadRequest
				f := &fakeClient{
					cfg: cfg,
					managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
						if req.Action == model.ManagementSnapshotAction {
							return customSnapshotResponse(t, testGeneration, cfg, "", false), nil
						}
						if req.Action != model.ManagementVCPGet {
							t.Fatalf("未预期动作: %s", req.Action)
						}
						if err := model.DecodeJSON(req.Data, &seenReq); err != nil {
							t.Fatal(err)
						}
						raw, _ := json.Marshal(model.VCPResult{
							DisplayID: seenReq.DisplayID,
							Code:      seenReq.Code,
							Observation: &model.VCPObservation{
								Code:       seenReq.Code,
								Value:      50,
								MaxValue:   &max100,
								ObservedAt: fixedTime,
							},
						})
						return model.ManagementResponse{Generation: testGeneration, Data: raw}, nil
					},
				}
				got := invoke(context.Background(), f, "--json", "vcp", "get", "--display", "left", "--code", tc.raw)
				if got.code != ExitOK {
					t.Fatalf("vcp get %s 失败: %+v", tc.raw, got)
				}
				if seenReq.DisplayID != "left" || seenReq.Code != tc.want {
					t.Fatalf("解码 VCP code 错误: got=0x%02x want=0x%02x", seenReq.Code, tc.want)
				}
			})
		}
	})

	t.Run("vcp set 显式允许 value=0 并支持显式 generation 跳过快照", func(t *testing.T) {
		var seenWrite model.VCPWriteRequest
		f := &fakeClient{
			cfg: cfg,
			managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
				if req.Action != model.ManagementVCPSet {
					t.Fatalf("指定 --generation 时不应额外请求 %s", req.Action)
				}
				if req.ExpectedGeneration != testGeneration {
					t.Fatalf("运行代未透传: %s", req.ExpectedGeneration)
				}
				if err := model.DecodeJSON(req.Data, &seenWrite); err != nil {
					t.Fatal(err)
				}
				val := seenWrite.Value
				sentAt := fixedTime
				raw, _ := json.Marshal(model.VCPResult{
					DisplayID: seenWrite.DisplayID,
					Code:      seenWrite.Code,
					Value:     &val,
					SentAt:    &sentAt,
				})
				return model.ManagementResponse{Generation: testGeneration, Data: raw}, nil
			},
		}
		got := invoke(context.Background(), f, "--json", "vcp", "set", "--display", "left", "--code", "brightness", "--value", "0", "--generation", string(testGeneration))
		if got.code != ExitOK {
			t.Fatalf("vcp set --value 0 失败: %+v", got)
		}
		if seenWrite.DisplayID != "left" || seenWrite.Code != model.VCPBrightness || seenWrite.Value != 0 {
			t.Fatalf("写入零值参数被篡改: %+v", seenWrite)
		}
		var out struct {
			Generation model.RuntimeGeneration `json:"generation"`
			Result     model.VCPResult         `json:"result"`
		}
		if err := json.Unmarshal(decodeEnvelope(t, got.out)["data"], &out); err != nil || out.Result.Value == nil || *out.Result.Value != 0 || out.Result.SentAt == nil {
			t.Fatalf("vcp set 输出缺少零值回执: %+v %v", out, err)
		}
	})

	t.Run("后端返回 unsupported_operation 时退出码为 ExitFailure", func(t *testing.T) {
		f := &fakeClient{
			cfg: cfg,
			managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
				if req.Action == model.ManagementSnapshotAction {
					return customSnapshotResponse(t, testGeneration, cfg, "", false), nil
				}
				return model.ManagementResponse{}, model.NewError(model.CodeUnsupportedOperation, "后端不支持该特性码", nil)
			},
		}
		got := invoke(context.Background(), f, "--json", "vcp", "get", "--display", "left", "--code", "volume")
		if got.code != ExitFailure {
			t.Fatalf("不支持特性码应返回 ExitFailure: %+v", got)
		}
	})
}
