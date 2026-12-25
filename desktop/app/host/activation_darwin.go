//go:build darwin && cgo && !purego

package host

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>

static void displaykvm_promote_regular_activation_policy(void) {
	// 仅在 AppKit NSApp 已就绪时升级激活策略，避免无 GUI 单测或异常时序触发空指针或隐式创建 sharedApplication。
	if (NSApp != nil) {
		[NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
	}
}
*/
import "C"

// promoteRegularActivationPolicy 将 macOS --login-start 启动的 Accessory 应用一次性升级为 Regular，
// 使窗口恢复后重新展示 Dock 图标与菜单栏；保留为包级函数变量以便无 GUI 单测替换并断言调用顺序。
var promoteRegularActivationPolicy = func() {
	C.displaykvm_promote_regular_activation_policy()
}
