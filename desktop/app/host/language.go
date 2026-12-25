package host

import (
	"context"
	"encoding/json"

	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func applyLanguageOptions(options *application.Options, window *application.WebviewWindowOptions, catalog i18n.Catalog) {
	options.Description = catalog.Text("host.app.description", nil)
	window.Title = catalog.Text("host.window.title", nil)
}

// languageTarget只包含文字更新和事件能力，不具备导航、显示、关闭或后台连接能力。
// 宿主标题和提示使用同一快照；托盘菜单由控制器读取当前快照，再把完整语言代际
// 通知页面。连续切换可能合并通知，页面仍可按Revision忽略重复或过时事件。
type languageTarget struct {
	setWindowTitle func(string)
	setTrayLabel   func(string)
	setTrayTooltip func(string)
	updateMenu     func()
	emit           func(i18n.Catalog)
	execJS         func(string)
}

func (target languageTarget) apply(catalog i18n.Catalog) error {
	data, err := json.Marshal(catalog)
	if err != nil {
		return err
	}
	target.setWindowTitle(catalog.Text("host.window.title", nil))
	target.setTrayLabel(catalog.Text("tray.label", nil))
	target.setTrayTooltip(catalog.Text("tray.tooltip", nil))
	target.updateMenu()
	target.emit(catalog)
	// 前端消费明确的DOM事件，不猜测Wails运行时全局对象。JSON编码会转义
	// 引号、HTML边界和U+2028/U+2029；词典内容不会成为可执行源码。
	target.execJS(`window.dispatchEvent(new CustomEvent("desktop:language",{detail:` + string(data) + `}));`)
	return nil
}

// 语言监听与服务状态推送相互独立。服务状态变更同时触发托盘菜单刷新与 desktop:state
// 事件推送以取代前端轮询；排入主线程的回调再次检查退出上下文，确保迟到的通知不会
// 重新触碰已关闭窗口或托盘，也不触发新的后台重连。
// 保留 watchHostChanges 签名以兼容既有单测；宿主多播订阅入口使用 startHostChangesWatcher。
func watchHostChanges(ctx context.Context, serviceChanges <-chan struct{}, language *i18n.Manager, dispatch func(func()), onServiceChange func(), apply func(i18n.Catalog)) {
	var langChanges <-chan struct{}
	if language != nil {
		langChanges = language.Changes()
	}
	watchHostChangeChannels(ctx, serviceChanges, langChanges, language, dispatch, onServiceChange, apply)
}

func watchHostChangeChannels(
	ctx context.Context,
	serviceChanges <-chan struct{},
	langChanges <-chan struct{},
	language *i18n.Manager,
	dispatch func(func()),
	onServiceChange func(),
	apply func(i18n.Catalog),
) {
	for {
		select {
		case <-ctx.Done():
			return
		case _, open := <-serviceChanges:
			if !open {
				serviceChanges = nil
				if langChanges == nil {
					return
				}
				continue
			}
			dispatch(func() {
				if ctx.Err() == nil && onServiceChange != nil {
					onServiceChange()
				}
			})
		case _, open := <-langChanges:
			if !open {
				return
			}
			dispatch(func() {
				if ctx.Err() == nil && apply != nil && language != nil {
					apply(language.Snapshot())
				}
			})
		}
	}
}

// startHostChangesWatcher 同步注册服务与语言多播订阅，并在长期运行的监听协程内通过 defer 释放订阅。
// 严禁在立即返回的 ApplicationStarted 回调内 defer 取消函数，否则启动即退订导致后续变更丢失。
func startHostChangesWatcher(
	ctx context.Context,
	subscribeService func() (<-chan struct{}, func()),
	language *i18n.Manager,
	dispatch func(func()),
	onServiceChange func(),
	apply func(i18n.Catalog),
) <-chan struct{} {
	var (
		serviceChanges <-chan struct{}
		cancelSvc      func()
		langChanges    <-chan struct{}
		cancelLang     func()
	)
	if subscribeService != nil {
		serviceChanges, cancelSvc = subscribeService()
	}
	if language != nil {
		langChanges, cancelLang = language.SubscribeChanges()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if cancelSvc != nil {
			defer cancelSvc()
		}
		if cancelLang != nil {
			defer cancelLang()
		}
		watchHostChangeChannels(ctx, serviceChanges, langChanges, language, dispatch, onServiceChange, apply)
	}()
	return done
}
