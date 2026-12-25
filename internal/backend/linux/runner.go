package linux

import (
	"context"

	"github.com/orzlee/displayKvm/internal/backend/cmdrun"
)

// MaxCommandOutputBytes沿用共享消息预算，stdout和stderr合计最多1MiB；
// 超限必须失败并终止命令，不能把截断的枚举或写入结果当成完整成功输出。
const MaxCommandOutputBytes = cmdrun.MaxOutputBytes

type CommandOutput struct {
	Stdout string
	Stderr string
}

// CommandRunner拥有本次进程与输出资源。Run必须响应同一个请求ctx，
// 并在进程退出、Wait及管道处理结束后返回，不得留下后台写命令或自动重试。
// 返回错误不证明DDC尚未发送；注入执行器也必须遵守该生命周期和提交边界。
type CommandRunner interface {
	Run(ctx context.Context, executable string, args ...string) (CommandOutput, error)
}

var defaultExecRunner = cmdrun.ExecRunner{
	Options: cmdrun.Options{
		ToolLabel:    "ddcutil",
		ForceCLocale: true,
	},
}

// ExecRunner仅执行显式绝对路径，不经shell，不从PATH寻找或安装ddcutil。
// 内部委托cmdrun.ExecRunner并固定LC_ALL=C/LANG=C，保留既有导出类型与签名零破坏。
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, executable string, args ...string) (CommandOutput, error) {
	output, err := defaultExecRunner.Run(ctx, executable, args...)
	return CommandOutput{Stdout: output.Stdout, Stderr: output.Stderr}, err
}
