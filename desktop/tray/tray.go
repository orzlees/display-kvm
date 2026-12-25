// Package tray描述托盘动作；原生菜单只消费该模型，不再实现一套切换规则。
package tray

import (
	"context"
	"errors"
	"log/slog"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/orzlee/displayKvm/internal/model"
)

const maxQuickSwitchEntries = 4

type Entry struct {
	Kind      string
	Label     string
	Enabled   bool
	Selection app.Selection
	Children  []Entry
}

type Controller struct {
	service     *app.Service
	show        func()
	quit        func()
	startup     func()
	startDaemon func(context.Context) error
	stopDaemon  func(context.Context) error
	language    *i18n.Manager
	previewFn   func(app.Selection) string // 包内可选替身（默认调用 service.Preview），避免为单测暴露公共钩子
}

func New(service *app.Service, show, quit func()) *Controller {
	return NewWithLanguage(service, show, quit, nil)
}

func NewWithLanguage(service *app.Service, show, quit func(), language *i18n.Manager) *Controller {
	if language == nil && service != nil {
		language = service.Language()
	}
	if language == nil {
		// 离线设置动作不依赖Service；独立Manager保留该入口，且不共享全局语言。
		// 内嵌词典损坏属于构建错误，不能静默降级为缺少语言状态的控制器。
		var err error
		language, err = i18n.New("system", nil)
		if err != nil {
			panic(err)
		}
	}
	return &Controller{service: service, show: show, quit: quit, language: language}
}

func (c *Controller) SetStartupAction(open func()) {
	c.startup = open
}

// SetDaemonActions 注入系统托盘启停后台服务的异步回调；两者均允许单独置空以按需显示对应菜单项。
func (c *Controller) SetDaemonActions(start, stop func(context.Context) error) {
	c.startDaemon = start
	c.stopDaemon = stop
}

func textWithFallback(catalog i18n.Catalog, key, fallback string) string {
	text := catalog.Text(key, nil)
	if text == "" || text == key {
		return fallback
	}
	return text
}

func (c *Controller) statusLabel(v app.View, catalog i18n.Catalog) string {
	status := v.ConnectionMessage
	if v.Busy {
		status = catalog.Text("tray.waiting", nil)
	} else if v.Summary != "" {
		status = catalog.Text("tray.previous", map[string]string{"status": status, "summary": v.Summary})
	}
	return status
}

func (c *Controller) offlineMenu(catalog i18n.Catalog) []Entry {
	return []Entry{
		{Kind: "show", Label: catalog.Text("tray.show", nil), Enabled: true},
		{Kind: "startup", Label: catalog.Text("tray.settings", nil), Enabled: c.startup != nil},
		{Kind: "quit", Label: catalog.Text("tray.quit", nil), Enabled: true},
	}
}

// cachedPreview 仅在单次菜单构建周期内复用相同 Selection 的 Preview 结果，
// 消除快速切屏项与分组子菜单的重复加锁计算；不跨调用保留以防状态陈旧。
func (c *Controller) cachedPreview(cache map[app.Selection]string, choice app.Selection) string {
	if reason, ok := cache[choice]; ok {
		return reason
	}
	var reason string
	if c.previewFn != nil {
		reason = c.previewFn(choice)
	} else {
		reason = c.service.Preview(choice)
	}
	cache[choice] = reason
	return reason
}

func (c *Controller) buildSwitchEntry(catalog i18n.Catalog, cache map[app.Selection]string, choice app.Selection, baseLabel string) Entry {
	reason := c.cachedPreview(cache, choice)
	label := baseLabel
	if reason != "" {
		label = catalog.Text("tray.unavailable", map[string]string{"name": label})
	}
	return Entry{
		Kind:      "switch",
		Label:     label,
		Enabled:   reason == "",
		Selection: choice,
	}
}

// Menu 返回分层分组的原生托盘菜单树：状态头 + 常用快速目标 + 「屏组」子菜单 + 「显示器」子菜单 + 刷新/主窗口/设置/退出。
func (c *Controller) Menu() []Entry {
	catalog := c.language.Snapshot()
	if c.service == nil {
		return c.offlineMenu(catalog)
	}

	v := c.service.Snapshot()
	cache := make(map[app.Selection]string)
	entries := []Entry{
		{Kind: "status", Label: c.statusLabel(v, catalog), Enabled: false},
	}

	// 顶层快速切屏项优先展示已就绪的屏组组合；若尚无可用屏组切屏，则回退展示少量可用单屏组合，
	// 兼顾高频一键切换体验与托盘主菜单的清爽度。
	quick := c.quickSwitchEntries(v, cache)
	if len(quick) > 0 {
		entries = append(entries, Entry{Kind: "separator"})
		entries = append(entries, quick...)
	}

	groupsSubmenu := c.buildGroupsSubmenu(v, catalog, cache)
	displaysSubmenu := c.buildDisplaysSubmenu(v, catalog, cache)
	if len(groupsSubmenu.Children) > 0 || len(displaysSubmenu.Children) > 0 {
		entries = append(entries, Entry{Kind: "separator"})
		if len(groupsSubmenu.Children) > 0 {
			entries = append(entries, groupsSubmenu)
		}
		if len(displaysSubmenu.Children) > 0 {
			entries = append(entries, displaysSubmenu)
		}
	}

	entries = append(entries, Entry{Kind: "separator"})
	if v.Connected {
		entries = append(entries, Entry{
			Kind:    "refresh",
			Label:   catalog.Text("overview.refresh", nil),
			Enabled: !v.Busy && !v.Connecting,
		})
		if c.stopDaemon != nil {
			entries = append(entries, Entry{
				Kind:    "stop_daemon",
				Label:   textWithFallback(catalog, "tray.stop_daemon", "停止后台服务"),
				Enabled: !v.Busy && !v.Connecting,
			})
		}
	} else {
		if c.startDaemon != nil {
			entries = append(entries, Entry{
				Kind:    "start_daemon",
				Label:   textWithFallback(catalog, "tray.start_daemon", "启动后台服务"),
				Enabled: !v.Busy && !v.Connecting,
			})
		}
		entries = append(entries, Entry{
			Kind:    "connect",
			Label:   catalog.Text("tray.connect", nil),
			Enabled: !v.Busy && !v.Connecting,
		})
	}
	entries = append(entries, Entry{Kind: "show", Label: catalog.Text("tray.show", nil), Enabled: true})
	if c.startup != nil {
		entries = append(entries, Entry{Kind: "startup", Label: catalog.Text("tray.settings", nil), Enabled: true})
	}
	entries = append(entries, Entry{Kind: "quit", Label: catalog.Text("tray.quit", nil), Enabled: true})
	return entries
}

func (c *Controller) quickSwitchEntries(v app.View, cache map[app.Selection]string) []Entry {
	if !v.Connected || len(v.Targets) == 0 {
		return nil
	}
	var quick []Entry
	for _, group := range v.Groups {
		for _, target := range v.Targets {
			choice := app.Selection{Kind: "group", GroupID: model.GroupID(group.ID), TargetID: model.TargetID(target.ID), Generation: v.Generation}
			if c.cachedPreview(cache, choice) == "" {
				quick = append(quick, Entry{
					Kind:      "switch",
					Label:     group.Name + " → " + target.Name,
					Enabled:   true,
					Selection: choice,
				})
				if len(quick) >= maxQuickSwitchEntries {
					return quick
				}
			}
		}
	}
	if len(quick) > 0 {
		return quick
	}
	for _, display := range v.Displays {
		for _, target := range v.Targets {
			choice := app.Selection{Kind: "display", DisplayID: display.ID, TargetID: model.TargetID(target.ID), Generation: v.Generation}
			if c.cachedPreview(cache, choice) == "" {
				quick = append(quick, Entry{
					Kind:      "switch",
					Label:     display.Name + " → " + target.Name,
					Enabled:   true,
					Selection: choice,
				})
				if len(quick) >= maxQuickSwitchEntries {
					return quick
				}
			}
		}
	}
	return quick
}

func (c *Controller) buildTargetSubmenu(
	catalog i18n.Catalog,
	cache map[app.Selection]string,
	title string,
	targets []app.Option,
	items []app.Option,
	selectChoice func(itemID string, targetID model.TargetID) app.Selection,
) Entry {
	submenu := Entry{
		Kind:    "submenu",
		Label:   title,
		Enabled: len(items) > 0,
	}
	for _, item := range items {
		itemEntry := Entry{
			Kind:    "submenu",
			Label:   item.Name,
			Enabled: len(targets) > 0,
		}
		if len(targets) == 0 {
			itemEntry.Children = []Entry{{
				Kind:    "status",
				Label:   catalog.Text("targets.targets_empty", nil),
				Enabled: false,
			}}
		} else {
			for _, target := range targets {
				choice := selectChoice(item.ID, model.TargetID(target.ID))
				itemEntry.Children = append(itemEntry.Children, c.buildSwitchEntry(catalog, cache, choice, target.Name))
			}
		}
		submenu.Children = append(submenu.Children, itemEntry)
	}
	return submenu
}

func (c *Controller) buildGroupsSubmenu(v app.View, catalog i18n.Catalog, cache map[app.Selection]string) Entry {
	return c.buildTargetSubmenu(
		catalog,
		cache,
		catalog.Text("targets.groups", nil),
		v.Targets,
		v.Groups,
		func(itemID string, targetID model.TargetID) app.Selection {
			return app.Selection{Kind: "group", GroupID: model.GroupID(itemID), TargetID: targetID, Generation: v.Generation}
		},
	)
}

func (c *Controller) buildDisplaysSubmenu(v app.View, catalog i18n.Catalog, cache map[app.Selection]string) Entry {
	items := make([]app.Option, len(v.Displays))
	for i, display := range v.Displays {
		items[i] = app.Option{ID: string(display.ID), Name: display.Name}
	}
	return c.buildTargetSubmenu(
		catalog,
		cache,
		catalog.Text("overview.displays", nil),
		v.Targets,
		items,
		func(itemID string, targetID model.TargetID) app.Selection {
			return app.Selection{Kind: "display", DisplayID: model.DisplayID(itemID), TargetID: targetID, Generation: v.Generation}
		},
	)
}

// Entries 保留扁平托盘项投影以兼容既有契约测试；原生托盘渲染使用分组的 Menu()。
func (c *Controller) Entries() []Entry {
	catalog := c.language.Snapshot()
	if c.service == nil {
		return c.offlineMenu(catalog)
	}
	v := c.service.Snapshot()
	cache := make(map[app.Selection]string)
	entries := []Entry{
		{Kind: "show", Label: catalog.Text("tray.show", nil), Enabled: true},
		{Kind: "status", Label: c.statusLabel(v, catalog)},
	}
	for _, display := range v.Displays {
		for _, target := range v.Targets {
			choice := app.Selection{Kind: "display", DisplayID: display.ID, TargetID: model.TargetID(target.ID), Generation: v.Generation}
			entries = append(entries, c.buildSwitchEntry(catalog, cache, choice, display.Name+" → "+target.Name))
		}
	}
	for _, group := range v.Groups {
		for _, target := range v.Targets {
			choice := app.Selection{Kind: "group", GroupID: model.GroupID(group.ID), TargetID: model.TargetID(target.ID), Generation: v.Generation}
			entries = append(entries, c.buildSwitchEntry(catalog, cache, choice, group.Name+" → "+target.Name))
		}
	}
	entries = append(entries,
		Entry{Kind: "connect", Label: catalog.Text("tray.connect", nil), Enabled: !v.Busy && !v.Connecting},
		Entry{Kind: "startup", Label: catalog.Text("tray.settings", nil), Enabled: c.startup != nil},
		Entry{Kind: "quit", Label: catalog.Text("tray.quit", nil), Enabled: true})
	return entries
}

func (c *Controller) Activate(ctx context.Context, entry Entry) (err error) {
	slog.Debug("派发系统托盘动作", "kind", entry.Kind)
	defer func() {
		if err != nil {
			slog.Warn("系统托盘动作执行失败", "kind", entry.Kind, "error", err)
		}
	}()
	switch entry.Kind {
	case "startup":
		if c.startup == nil {
			return errors.New(c.language.Snapshot().Text("tray.settings_unavailable", nil))
		}
		c.startup()
		return nil
	case "show":
		if c.show != nil {
			c.show()
		}
		return nil
	case "quit":
		slog.Info("通过系统托盘触发退出桌面客户端")
		if c.quit != nil {
			c.quit()
		}
		return nil
	case "connect":
		if c.service == nil {
			return errors.New(c.language.Snapshot().Text("tray.unknown_action", nil))
		}
		return c.service.Reconnect(ctx)
	case "refresh":
		if c.service == nil {
			return errors.New(c.language.Snapshot().Text("tray.unknown_action", nil))
		}
		return c.service.Refresh(ctx)
	case "start_daemon":
		if c.startDaemon == nil {
			return errors.New(c.language.Snapshot().Text("tray.unknown_action", nil))
		}
		return c.startDaemon(ctx)
	case "stop_daemon":
		if c.stopDaemon == nil {
			return errors.New(c.language.Snapshot().Text("tray.unknown_action", nil))
		}
		return c.stopDaemon(ctx)
	case "switch":
		if c.service == nil {
			return errors.New(c.language.Snapshot().Text("tray.unknown_action", nil))
		}
		// 不信任菜单绘制时的Enabled。后台重连、窗口操作或旧菜单派发可能使它过期，
		// 必须重新走同一service的代际检查、映射检查和单次请求门禁。
		return c.service.BeginSwitch(entry.Selection)
	default:
		return errors.New(c.language.Snapshot().Text("tray.unknown_action", nil))
	}
}
