package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/orzlee/displayKvm/internal/cli"
)

func main() {
	// 同时订阅os.Interrupt与syscall.SIGTERM（标准库在Unix/Windows均可编译），以便终止信号触发ctx取消与IPC优雅关连。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], cli.Options{})
	// os.Exit不会执行defer，必须先释放信号订阅；取消不代表后台已发送的动作被撤回。
	stop()
	os.Exit(code)
}
