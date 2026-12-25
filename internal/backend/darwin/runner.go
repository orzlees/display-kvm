package darwin

import (
	"context"

	"github.com/orzlee/displayKvm/internal/backend/cmdrun"
)

// MaxCommandOutputBytes复用共享消息大小预算，stdout和stderr合计最多1MiB。
// 外部工具输出不可无界存入内存；超限后终止本次进程，不能截断后假装解析成功。
const MaxCommandOutputBytes = cmdrun.MaxOutputBytes

type CommandOutput struct {
	Stdout string
	Stderr string
}

// CommandRunner拥有本次命令及其输出资源。Run必须响应ctx，并在进程退出、
// Wait及输出处理均完成后返回；禁止取消时把仍执行的写命令留在后台。
// Run报错不证明DDC未发送；注入实现同样不能自动重试或替换输入协议。
type CommandRunner interface {
	Run(ctx context.Context, executable string, args ...string) (CommandOutput, error)
}

var defaultExecRunner = cmdrun.ExecRunner{
	Options: cmdrun.Options{
		ToolLabel:    "m1ddc",
		ForceCLocale: false,
	},
}

// ExecRunner不调用shell，也不解析PATH，只执行用户明确提供的绝对路径。
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, executable string, args ...string) (CommandOutput, error) {
	output, err := defaultExecRunner.Run(ctx, executable, args...)
	return CommandOutput{Stdout: output.Stdout, Stderr: output.Stderr}, err
}
