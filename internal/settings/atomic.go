package settings

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/orzlee/displayKvm/internal/model"
)

type PersistenceResult struct {
	Saved *bool
	Err   error
}

func known(value bool) *bool { return &value }

// wrapManagedError 将裸系统错误包装为 *model.Error 并保留完整 cause 链；
// 若错误链中已存在 *model.Error，则原样返回以防覆写真实错误码。
func wrapManagedError(message string, err error) error {
	if err == nil {
		return nil
	}
	var modelErr *model.Error
	if errors.As(err, &modelErr) {
		return err
	}
	code := model.CodeIO
	if errors.Is(err, os.ErrPermission) {
		code = model.CodePermissionDenied
	}
	return model.NewError(code, message, err)
}

// preserveModelError 在需要补充上层上下文消息时保留底层 *model.Error 错误码与 cause 链，
// 避免权限拒绝、版本不支持或体积超限被强转为通用 CodeIO 或 CodeInvalidConfig。
func preserveModelError(fallback model.ErrorCode, message string, err error) error {
	if err == nil {
		return nil
	}
	var modelErr *model.Error
	if errors.As(err, &modelErr) {
		return model.NewError(modelErr.Code, message, err)
	}
	if errors.Is(err, os.ErrPermission) {
		return model.NewError(model.CodePermissionDenied, message, err)
	}
	return model.NewError(fallback, message, err)
}

// verifyManagedTarget 对保存目标执行只读安全预检（拒绝符号链接、硬链接、非常规文件、
// 读取期间换身与超过上限的普通文件），不读取文件内容到内存，用于替代丢弃式 ReadManagedFile 预读。
func verifyManagedTarget(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return wrapManagedError("核验保存目标状态失败", err)
	}
	if !info.Mode().IsRegular() || !singleLink(info) {
		return model.NewError(model.CodePermissionDenied, "保存目标必须为普通文件且不能是符号链接或硬链接", nil)
	}
	file, err := openManaged(path)
	if err != nil {
		return wrapManagedError("打开保存目标失败", err)
	}
	opened, statErr := file.Stat()
	if statErr != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() || !singleLink(opened) {
		return errors.Join(statErr, file.Close(), model.NewError(model.CodeIO, "保存目标在核验时已被替换", nil))
	}
	current, identityErr := os.Lstat(path)
	if identityErr != nil {
		return wrapManagedError("保存目标在核验时已被替换", errors.Join(identityErr, file.Close()))
	}
	if !os.SameFile(opened, current) || !current.Mode().IsRegular() || !singleLink(current) {
		return errors.Join(file.Close(), model.NewError(model.CodeIO, "保存目标在核验时已被替换", nil))
	}
	if err := file.Close(); err != nil {
		return wrapManagedError("关闭保存目标核验句柄失败", err)
	}
	if opened.Size() > model.MaxMessageBytes {
		return model.NewError(model.CodeMessageTooLarge, "保存目标超过1MiB", nil)
	}
	return nil
}

// ReadManagedFile只接受普通文件，不跟随末级符号链接。保存结果由实际字节核验，
// 不把Rename或Sync返回错误直接等同于“原文件未改变”。配置和规则共用这一边界。
func ReadManagedFile(path string) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, wrapManagedError("读取保存目标状态失败", err)
	}
	if !info.Mode().IsRegular() || !singleLink(info) {
		return nil, true, model.NewError(model.CodePermissionDenied, "保存目标必须为普通文件且不能是符号链接或硬链接", nil)
	}
	file, err := openManaged(path)
	if err != nil {
		return nil, true, wrapManagedError("打开保存目标失败", err)
	}
	opened, statErr := file.Stat()
	if statErr != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() || !singleLink(opened) {
		return nil, true, errors.Join(statErr, file.Close(), model.NewError(model.CodeIO, "保存目标在读取时已被替换", nil))
	}
	data, readErr := io.ReadAll(io.LimitReader(file, model.MaxMessageBytes+1))
	// 打开后的描述符可能仍指向旧inode；读完再核对路径，防止把已被替换的
	// 旧文件当成当前版本。O_NOFOLLOW同时关闭Lstat到Open之间的末级链接窗口。
	current, identityErr := os.Lstat(path)
	if identityErr == nil && (!os.SameFile(opened, current) || !current.Mode().IsRegular() || !singleLink(current)) {
		identityErr = model.NewError(model.CodeIO, "保存目标在读取时已被替换", nil)
	}
	if err := errors.Join(readErr, identityErr, file.Close()); err != nil {
		return nil, true, wrapManagedError("读取保存目标失败", err)
	}
	if len(data) > model.MaxMessageBytes {
		return nil, true, model.NewError(model.CodeMessageTooLarge, "保存目标超过1MiB", nil)
	}
	return data, true, nil
}

func SaveManagedFile(ctx context.Context, path string, data []byte) PersistenceResult {
	return SaveManagedFileWith(ctx, path, data, AtomicManagedWrite)
}

// 写入边界单独注入，核对仍读取真实文件；这使目录同步等“已改文件却报错”的
// 路径可直接验证，避免测试用返回码模拟实际保存结果。
// 此结果判定和下方临时文件替换流程机械承接daemon原算法，旧入口仅保留薄适配。
func SaveManagedFileWith(ctx context.Context, path string, data []byte, write func(context.Context, string, []byte) error) PersistenceResult {
	if path == "" || len(data) > model.MaxMessageBytes {
		return PersistenceResult{Saved: known(false), Err: model.NewError(model.CodeInvalidRequest, "保存路径缺失或文档过大", nil)}
	}
	before, existed, err := ReadManagedFile(path)
	if err != nil {
		return PersistenceResult{Err: preserveModelError(model.CodeIO, "无法核对原保存目标", err)}
	}
	writeErr := write(ctx, path, data)
	after, exists, readErr := ReadManagedFile(path)
	result := PersistenceResult{Err: writeErr}
	switch {
	case readErr != nil:
		result.Err = errors.Join(writeErr, preserveModelError(model.CodeIO, "提交后无法核对实际文件，结果未知", readErr))
	case exists && bytes.Equal(after, data):
		result.Saved = known(true)
	case exists == existed && bytes.Equal(after, before):
		result.Saved = known(false)
		if result.Err == nil {
			result.Err = model.NewError(model.CodeIO, "原子保存后文件未成为预期内容", nil)
		}
	default:
		result.Err = errors.Join(writeErr, model.NewError(model.CodeIO, "保存目标被并发修改，无法证明提交结果", nil))
	}
	return result
}

// writeAtomicTempFile 是同包共享的原子临时文件写入骨架（供配置存储与历史存储复用）：
// 1. 严禁隐式调用 os.MkdirAll，父目录须由调用方预先建立并核验；
// 2. 在临时文件创建且非 Windows 下完成 tmp.Chmod(perm) 之后、tmp.Write(data) 之前调用
//    onTempFile(tmp)，用于平台级打开态句柄核验（Unix 权限与非软链、Windows 句柄 DACL 与重解析点）；
//    若拒绝则零字节落盘即先 Close 后 Remove；
// 3. 任何失败路径严格先 Close 后 Remove（Windows 句柄未关闭前无法删除）。
func writeAtomicTempFile(dir, pattern, dst string, data []byte, perm os.FileMode, onTempFile func(*os.File) error) error {
	if err := verifyManagedTarget(dst); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return wrapManagedError("创建私有保存临时文件失败", err)
	}
	tmpPath := tmp.Name()
	closed := false
	cleanup := func() {
		if !closed {
			_ = tmp.Close()
			closed = true
		}
		_ = os.Remove(tmpPath)
	}
	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(perm); err != nil {
			cleanup()
			return wrapManagedError("设置私有保存临时文件权限失败", err)
		}
	}
	if onTempFile != nil {
		if err := onTempFile(tmp); err != nil {
			cleanup()
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			var modelErr *model.Error
			if errors.As(err, &modelErr) {
				return err
			}
			return preserveModelError(model.CodePermissionDenied, "核验私有保存临时文件失败", err)
		}
	}
	if n, err := tmp.Write(data); err != nil || n != len(data) {
		cleanup()
		if err == nil {
			err = io.ErrShortWrite
		}
		return wrapManagedError("写入保存临时文件失败", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return wrapManagedError("同步保存临时文件失败", err)
	}
	closeErr := tmp.Close()
	closed = true
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return wrapManagedError("关闭保存临时文件失败", closeErr)
	}
	// 替换前再次拒绝符号链接或非普通目标；不会为错误路径修权限或创建目录。
	if err := verifyManagedTarget(dst); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := commitManagedTemporary(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func AtomicManagedWrite(ctx context.Context, path string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return writeAtomicTempFile(filepath.Dir(path), ".displaykvm-save-*", path, data, 0o600, func(*os.File) error {
		return ctx.Err()
	})
}
