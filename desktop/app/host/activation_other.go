//go:build !darwin || !cgo || purego

package host

// promoteRegularActivationPolicy 在非 darwin、禁用 CGO 或 purego 构建下为空实现；
// 与 activation_darwin.go 保持同名包级函数变量以便跨平台单测替换断言。
var promoteRegularActivationPolicy = func() {}
