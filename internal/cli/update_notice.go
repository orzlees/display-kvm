package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/orzlee/displayKvm/internal/buildinfo"
	"github.com/orzlee/displayKvm/internal/update"
)

const EnvNoUpdateNotice = "DISPLAYKVM_NO_UPDATE_NOTICE"

// maybePrintUpdateNotice 在非 --json 普通命令结束后，以 <2ms 无锁只读方式检查本地状态快照；
// 零网络、零拿锁、任意错误静默跳过，仅向 Stderr 输出单行中文提示，绝不触碰 Stdout 或退出码。
func (r *runner) maybePrintUpdateNotice(command string) {
	if r.json || r.helpShown || os.Getenv(EnvNoUpdateNotice) == "1" {
		return
	}
	if command == "help" || command == "version" || command == "update" || strings.HasPrefix(command, "update ") {
		return
	}
	stateDir, err := r.updateStateDir()
	if err != nil || stateDir == "" {
		return
	}
	st, err := update.ReadStateSnapshot(update.StateFilePath(stateDir))
	if err != nil {
		return
	}
	if !isNoticeableUpdateStatus(st.Status) {
		return
	}
	cmpRes, err := update.CompareVersion(st.TargetVersion, buildinfo.Version)
	if err != nil || cmpRes <= 0 {
		return
	}
	switch st.Status {
	case update.StatusStagedPendingRestart:
		fmt.Fprintf(r.opts.Stderr, "提示：DisplayKVM %s 已就绪，重启应用或服务后生效（设置 %s=1 可关闭提示）。\n", st.TargetVersion, EnvNoUpdateNotice)
	case update.StatusAvailableManualOnly:
		fmt.Fprintf(r.opts.Stderr, "提示：发现新版本 DisplayKVM %s（需手动更新），运行 displaykvm update status 查看详情。\n", st.TargetVersion)
	case update.StatusAvailable:
		fmt.Fprintf(r.opts.Stderr, "提示：发现新版本 DisplayKVM %s，运行 displaykvm update status 查看详情。\n", st.TargetVersion)
	}
}

func isNoticeableUpdateStatus(status update.UpdateStatus) bool {
	switch status {
	case update.StatusAvailable, update.StatusAvailableManualOnly, update.StatusStagedPendingRestart:
		return true
	default:
		return false
	}
}
