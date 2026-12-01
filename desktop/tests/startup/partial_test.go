package startup_test

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/loginstart"
)

func corruptProfileWithTrustedDesktop() *managerStub {
	manager := newManager()
	manager.profileErr = errors.New("服务启动参数文件已经损坏")
	manager.statusErr = errors.Join(manager.profileErr, errors.New("服务启动项无法读取"))
	manager.status.Service = loginstart.ItemStatus{Message: "服务启动项无法读取"}
	manager.status.Desktop.Enabled = boolean(true)
	return manager
}

func TestAdapterPartialStatusAndCorruptProfileCanDisableDesktop(t *testing.T) {
	manager := corruptProfileWithTrustedDesktop()
	backend := startup.NewBackend(manager, nil, "/Applications/DisplayKvm.app")
	state, readErr := backend.Read(context.Background())
	if readErr == nil || state.ConfigKnown || state.Service.Known || !state.Desktop.Known || !state.Desktop.Enabled {
		t.Fatalf("汇总错误不得丢弃可信桌面状态：state=%+v err=%v", state, readErr)
	}
	result, err := backend.Save(context.Background(), startup.SaveRequest{DesktopEnabled: boolean(false), Expected: state})
	if err != nil || !result.Desktop.Succeeded || result.Configuration.Attempted || result.Service.Attempted || !reflect.DeepEqual(manager.calls, []string{"disable:desktop"}) {
		t.Fatalf("坏服务参数不得阻断关闭桌面：calls=%v result=%+v err=%v", manager.calls, result, err)
	}
}

func TestAdapterForeignServiceItemDoesNotBlockDesktopEnable(t *testing.T) {
	manager := newManager()
	manager.statusErr = errors.New("服务登录任务不属于此应用")
	manager.status.Service = loginstart.ItemStatus{Message: manager.statusErr.Error()}
	backend := startup.NewBackend(manager, nil, "/Applications/DisplayKvm.app")
	state, readErr := backend.Read(context.Background())
	if readErr == nil || state.Service.Known || !state.Desktop.Known {
		t.Fatalf("应保留单项未知和桌面可信状态：state=%+v err=%v", state, readErr)
	}
	result, err := backend.Save(context.Background(), startup.SaveRequest{DesktopEnabled: boolean(true), Expected: state})
	if err != nil || !result.Desktop.Succeeded || !reflect.DeepEqual(manager.calls, []string{"enable:desktop"}) {
		t.Fatalf("坏服务任务不得阻断桌面独立设置：calls=%v result=%+v err=%v", manager.calls, result, err)
	}
}

func TestAdapterLoadedQueryFailureDoesNotEraseKnownEnabledState(t *testing.T) {
	manager := newManager()
	manager.statusErr = errors.New("服务加载状态查询失败")
	manager.status.Service.Enabled = boolean(true)
	manager.status.Service.Ready = boolean(false)
	manager.status.Service.Loaded = nil
	manager.status.Service.Message = manager.statusErr.Error()
	backend := startup.NewBackend(manager, nil, "/Applications/DisplayKvm.app")
	state, readErr := backend.Read(context.Background())
	if readErr == nil || !state.Service.Known || !state.Service.Enabled {
		t.Fatalf("Loaded未知不能抹掉Enabled证据：state=%+v err=%v", state, readErr)
	}
	result, err := backend.Save(context.Background(), startup.SaveRequest{ServiceEnabled: boolean(false), Expected: state})
	if err != nil || !result.Service.Succeeded || !reflect.DeepEqual(manager.calls, []string{"disable:service"}) {
		t.Fatalf("可信启用状态应允许交由核心安全关闭：calls=%v result=%+v err=%v", manager.calls, result, err)
	}
}

func TestAdapterPartialStatusNeverTurnsUnknownItemIntoDisable(t *testing.T) {
	manager := corruptProfileWithTrustedDesktop()
	backend := startup.NewBackend(manager, nil, "/Applications/DisplayKvm.app")
	state, _ := backend.Read(context.Background())
	result, err := backend.Save(context.Background(), startup.SaveRequest{
		ServiceEnabled: boolean(false), DesktopEnabled: boolean(false), Expected: state,
	})
	if err != nil || result.Service.Succeeded || !result.Desktop.Succeeded || !reflect.DeepEqual(manager.calls, []string{"disable:desktop"}) {
		t.Fatalf("未知服务项不得变成关闭指令：calls=%v result=%+v err=%v", manager.calls, result, err)
	}
}

func TestAdapterCorruptProfileCannotBeOverwrittenOrEnableService(t *testing.T) {
	manager := corruptProfileWithTrustedDesktop()
	manager.status.Service.Enabled = boolean(false)
	backend := startup.NewBackend(manager, nil, "/Applications/DisplayKvm.app")
	state, _ := backend.Read(context.Background())
	path := "/draft/settings.json"
	result, err := backend.Save(context.Background(), startup.SaveRequest{ConfigPath: &path, ServiceEnabled: boolean(true), Expected: state})
	if err != nil || result.Configuration.Succeeded || result.Service.Succeeded || len(manager.calls) != 0 || len(result.Problems) == 0 {
		t.Fatalf("参数损坏时必须拒绝覆盖和服务启用：calls=%v result=%+v err=%v", manager.calls, result, err)
	}
}

func TestHandlerPartialReadAllowsTrustedDesktopDisableWithoutProfileWrite(t *testing.T) {
	manager := corruptProfileWithTrustedDesktop()
	srv := newStartupAPI(t, startup.NewBackend(manager, nil, "/Applications/DisplayKvm.app"), nil, nil, nil, nil)
	v := decodeSettings(t, doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil))
	if v.ConfigKnown || v.Service.Known || !v.Desktop.Known || !v.Desktop.Enabled || v.ReadError == "" {
		t.Fatalf("部分读取必须保留错误与可信桌面状态：%+v", v)
	}
	putRec := doAPI(t, srv, http.MethodPut, "/api/v1/settings", map[string]any{
		"revision": v.Revision, "desktop_enabled": false,
	})
	if putRec.Code != http.StatusOK || !reflect.DeepEqual(manager.calls, []string{"disable:desktop"}) {
		t.Fatalf("部分读取错误后 API 未实际关闭可信桌面项：status=%d calls=%v body=%s", putRec.Code, manager.calls, putRec.Body.String())
	}
	after := decodeSettings(t, putRec)
	if after.Desktop.Enabled || after.Result == nil || !after.Result.Desktop.Succeeded {
		t.Fatalf("应返回桌面项已关闭与保存成功回执：%+v", after)
	}
}

func TestHandlerForeignServiceItemStillAllowsDesktopEnable(t *testing.T) {
	manager := newManager()
	manager.statusErr = errors.New("服务登录任务来源无法确认")
	manager.status.Service = loginstart.ItemStatus{Message: manager.statusErr.Error()}
	srv := newStartupAPI(t, startup.NewBackend(manager, nil, "/Applications/DisplayKvm.app"), nil, nil, nil, nil)
	v := decodeSettings(t, doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil))
	rec := doAPI(t, srv, http.MethodPut, "/api/v1/settings", map[string]any{
		"revision": v.Revision, "desktop_enabled": true,
	})
	if rec.Code != http.StatusOK || !reflect.DeepEqual(manager.calls, []string{"enable:desktop"}) {
		t.Fatalf("服务任务错误不得封锁可信桌面开关：status=%d calls=%v", rec.Code, manager.calls)
	}
	after := decodeSettings(t, rec)
	if after.Service.Known || !after.Desktop.Enabled {
		t.Fatalf("服务项仍应未知，桌面项应已开启：%+v", after)
	}
}

func TestHandlerCorruptProfileExplicitEditCannotOverwriteOrEnableService(t *testing.T) {
	manager := corruptProfileWithTrustedDesktop()
	manager.status.Service.Enabled = boolean(false)
	srv := newStartupAPI(t, startup.NewBackend(manager, nil, "/Applications/DisplayKvm.app"), nil, nil, nil, nil)
	v := decodeSettings(t, doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil))
	rec := doAPI(t, srv, http.MethodPut, "/api/v1/settings", map[string]any{
		"revision": v.Revision, "service_enabled": true, "desktop_enabled": true,
	})
	if rec.Code != http.StatusConflict || len(manager.calls) != 0 {
		t.Fatalf("损坏参数不应通过显式提交绕过保护：status=%d calls=%v", rec.Code, manager.calls)
	}
}

func TestHandlerUnknownPartialItemIsNotSubmittedWhenDesktopChanges(t *testing.T) {
	state := initialState()
	state.ConfigKnown = false
	state.ConfigError = "启动参数无法读取"
	state.Service.Known = false
	state.Service.Error = "服务状态未知"
	state.Desktop.Enabled = true
	backend := &memoryBackend{state: state, readErr: errors.New("部分启动设置未能读取")}
	srv := newStartupAPI(t, backend, nil, nil, nil, nil)
	v := decodeSettings(t, doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil))
	rec := doAPI(t, srv, http.MethodPut, "/api/v1/settings", map[string]any{
		"revision": v.Revision, "service_enabled": false, "desktop_enabled": false,
	})
	if rec.Code != http.StatusOK || len(backend.saves) != 1 {
		t.Fatalf("应允许可信桌面项关闭：status=%d saves=%d", rec.Code, len(backend.saves))
	}
	request := backend.saves[0]
	if request.ConfigPath != nil || request.ServiceEnabled != nil || request.DesktopEnabled == nil || *request.DesktopEnabled {
		t.Fatalf("未知项不得被当作关闭或空白参数提交：%+v", request)
	}
}
