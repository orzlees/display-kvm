package ipc

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

func TestManagementRuntimePublicationKeepsLockAndRejectsOldSnapshot(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(strings.NewReader(`{"version":2,"displays":[],"input_schemes":[],"targets":[],"groups":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	instance, err := Acquire(root)
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	first, err := instance.PublishRuntime("127.0.0.1:12345", cfg)
	if err != nil {
		t.Fatal(err)
	}
	second, err := instance.PublishRuntime("127.0.0.1:12346", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if first.Token == second.Token || first.StartedAt != second.StartedAt || first.PID != second.PID {
		t.Fatalf("换轮须换凭据而保持单例身份: %+v %+v", first, second)
	}
	if _, err := LoadConfiguration(root, first); model.CodeOf(err) != model.CodeDaemonUnavailable {
		t.Fatalf("旧轮快照必须拒绝: %v", err)
	}
	if _, err := LoadConfiguration(root, second); err != nil {
		t.Fatal(err)
	}
	if other, err := Acquire(root); err == nil {
		other.Close()
		t.Fatal("换轮间系统锁不得释放")
	}
	bad := cfg
	bad.Version = 999
	if _, err := instance.PublishRuntime("127.0.0.1:12347", bad); err == nil {
		t.Fatal("错误配置不得发布新端点")
	}
	published, err := LoadEndpoint(root)
	if err != nil || published.Token != second.Token {
		t.Fatalf("失败发布破坏原端点: %+v %v", published, err)
	}
	if err := instance.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfiguration(root, second); err == nil {
		t.Fatal("关闭必须回收新轮快照")
	}
}

func TestResidentRuntimePublicationKeepsAddressAndTokenAndUpdatesConfigAtomically(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg1, err := config.Load(strings.NewReader(`{"version":2,"displays":[{"id":"left","name":"旧左屏","identity":{"manufacturer":"ABC","serial":"same"}}],"input_schemes":[{"id":"hdmi","protocol":"vcp","vcp_code":96,"value":17}],"targets":[{"id":"work","name":"旧工作机","inputs":[{"display_id":"left","scheme_id":"hdmi"}]}],"groups":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	cfg2, err := config.Load(strings.NewReader(`{"version":2,"displays":[{"id":"left","name":"新左屏","identity":{"manufacturer":"ABC","serial":"same"}}],"input_schemes":[{"id":"hdmi","protocol":"vcp","vcp_code":96,"value":17}],"targets":[{"id":"work","name":"热重载后的工作机","inputs":[{"display_id":"left","scheme_id":"hdmi"}]}],"groups":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	instance, err := Acquire(root)
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	first, err := instance.PublishRuntime("127.0.0.1:23456", cfg1)
	if err != nil {
		t.Fatal(err)
	}
	second, err := instance.PublishRuntime("127.0.0.1:23456", cfg2)
	if err != nil {
		t.Fatal(err)
	}
	if first.Address != second.Address || first.Token != second.Token || first.PID != second.PID || !first.StartedAt.Equal(second.StartedAt) {
		t.Fatalf("同地址常驻热重载必须保持完全一致的地址和令牌: %+v vs %+v", first, second)
	}
	loaded, err := LoadConfiguration(root, first)
	if err != nil {
		t.Fatalf("已有客户端应可直接读取热重载后的配置: %v", err)
	}
	if len(loaded.Targets) != 1 || loaded.Targets[0].Name != "热重载后的工作机" {
		t.Fatalf("热重载配置未原子替换: %+v", loaded)
	}
	bad := cfg2
	bad.Version = 999
	if _, err := instance.PublishRuntime("127.0.0.1:23456", bad); err == nil {
		t.Fatal("非法配置不得替换常驻快照")
	}
	afterBad, err := LoadConfiguration(root, first)
	if err != nil || afterBad.Targets[0].Name != "热重载后的工作机" {
		t.Fatalf("非法发布破坏了常驻配置: %+v %v", afterBad, err)
	}
	if err := instance.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfiguration(root, first); err == nil {
		t.Fatal("关闭必须回收热重载后的配置文件")
	}
}

const testToken = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

// net.Pipe没有内核发送缓冲；第一次Write开始后，在peer读取前必然仍未完成帧。
// 用真实写入边界建立时序，避免以handler返回或任意等待时长冒充发送完成。
type managementWriteBarrierConn struct {
	net.Conn
	started chan struct{}
	once    sync.Once
}

func (c *managementWriteBarrierConn) Write(data []byte) (int, error) {
	c.once.Do(func() { close(c.started) })
	return c.Conn.Write(data)
}

func TestManagementResponseCompletionWaitsForFinalFrame(t *testing.T) {
	if OnResponseComplete(context.Background(), func(error) {}) {
		t.Fatal("非IPC context不能登记网络完成回调")
	}
	for _, mode := range []string{"read", "disconnect", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			server, peer := net.Pipe()
			defer peer.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			writing, done, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
			completed := make(chan error, 2)
			var count atomic.Int32
			go func() {
				defer close(done)
				ServeConn(ctx, &managementWriteBarrierConn{Conn: server, started: writing}, testToken, func(ctx context.Context, request model.Request) model.Response {
					if !OnResponseComplete(ctx, func(err error) { count.Add(1); completed <- err }) {
						t.Error("真实处理器未获得写帧通知")
					}
					if OnResponseComplete(ctx, func(error) { t.Error("重复登记被调用") }) {
						t.Error("每连接只能登记一个完成通知")
					}
					close(returned)
					return model.Response{Version: model.ProtocolVersion, ID: request.ID, Operation: request.Operation, Devices: []model.Device{}}
				})
			}()
			_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
			data, _ := json.Marshal(model.Request{Version: model.ProtocolVersion, ID: "completion-one", Token: testToken, Operation: model.OperationEnumerate})
			if err := WriteFrame(peer, data); err != nil {
				t.Fatal(err)
			}
			select {
			case <-writing:
			case <-time.After(3 * time.Second):
				t.Fatal("未进入真实写帧")
			}
			<-returned
			select {
			case err := <-completed:
				t.Fatalf("未读取帧就提前完成: %v", err)
			default:
			}
			if mode == "read" {
				data, err := ReadFrame(peer)
				if err != nil {
					t.Fatal(err)
				}
				response, err := model.DecodeResponse(data)
				if err != nil || response.ID != "completion-one" || response.Operation != model.OperationEnumerate {
					t.Fatalf("关联响应不完整: %+v %v", response, err)
				}
			} else if mode == "disconnect" {
				peer.Close()
			} else {
				cancel()
			}
			select {
			case err := <-completed:
				if (err == nil) != (mode == "read") {
					t.Fatalf("写帧状态与真实传输不符: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("写帧结束未释放屏障")
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("ServeConn未退出")
			}
			if count.Load() != 1 {
				t.Fatalf("完成通知次数=%d", count.Load())
			}
		})
	}
}

func TestFrameRejectsLengthBeforeReadingBody(t *testing.T) {
	for _, size := range []uint32{0, model.MaxMessageBytes + 1, ^uint32(0)} {
		var header [4]byte
		binary.BigEndian.PutUint32(header[:], size)
		_, err := ReadFrame(bytes.NewReader(header[:]))
		if err == nil || errors.Is(err, io.EOF) {
			t.Fatalf("长度%d未在读正文前拒绝: %v", size, err)
		}
	}
	_, err := ReadFrame(bytes.NewReader([]byte{0, 0, 0, 3, '{'}))
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("部分帧: %v", err)
	}
}

func TestAuthenticationAndVersionAreBoundedAndCorrelated(t *testing.T) {
	var calls atomic.Int32
	for _, tc := range []struct {
		token   string
		version int
		code    model.ErrorCode
	}{
		{strings.Repeat("B", 43), 1, model.CodeAuthenticationFailed},
		{testToken, 99, model.CodeUnsupportedVersion},
	} {
		server, peer := net.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			ServeConn(context.Background(), server, testToken, func(context.Context, model.Request) model.Response {
				calls.Add(1)
				return model.Response{}
			})
		}()
		request := model.Request{Version: tc.version, ID: "auth-1", Token: tc.token, Operation: model.OperationEnumerate}
		data, _ := json.Marshal(request)
		_ = peer.SetDeadline(time.Now().Add(time.Second))
		if err := WriteFrame(peer, data); err != nil {
			t.Fatal(err)
		}
		data, err := ReadFrame(peer)
		if err != nil {
			t.Fatal(err)
		}
		response, err := model.DecodeResponse(data)
		if err != nil || response.ID != request.ID || response.Operation != request.Operation || response.Error == nil || response.Error.Code != tc.code {
			t.Fatalf("拒绝响应: %+v %v", response, err)
		}
		peer.Close()
		<-done
	}
	if calls.Load() != 0 {
		t.Fatal("拒绝前调用了业务处理器")
	}
}

func TestDisconnectCancelsAcceptedHandlerAndWaitsForCleanup(t *testing.T) {
	server, peer := net.Pipe()
	started, cleaned, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		ServeConn(context.Background(), server, testToken, func(ctx context.Context, request model.Request) model.Response {
			close(started)
			<-ctx.Done()
			close(cleaned)
			return model.Response{Version: 1, ID: request.ID, Operation: request.Operation}
		})
	}()
	data, _ := json.Marshal(model.Request{Version: 1, ID: "disconnect", Token: testToken, Operation: model.OperationEnumerate})
	if err := WriteFrame(peer, data); err != nil {
		t.Fatal(err)
	}
	<-started
	peer.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("断连后未停止")
	}
	select {
	case <-cleaned:
	default:
		t.Fatal("返回时业务清理尚未结束")
	}
}

func TestPrivateEndpointLockAndOwnedCleanup(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, err := Acquire(root)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if second, err := Acquire(root); err == nil {
		second.Close()
		t.Fatal("允许第二实例")
	}
	endpoint := first.Endpoint("127.0.0.1:12345")
	if err := first.Publish(endpoint); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadEndpoint(root)
	if err != nil || loaded.Token != endpoint.Token {
		t.Fatalf("端点往返: %v", err)
	}
	// 替换文件模拟其他发布者发布；旧实例退出不得删除新inode。
	// 使用平台私有创建边界，Windows提升令牌的默认owner可能并非用户SID。
	replacement, err := createPrivateTemp(filepath.Dir(model.EndpointPath(root)), ".replacement-*")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(endpoint)
	if _, err := replacement.Write(data); err != nil {
		replacement.Close()
		t.Fatal(err)
	}
	replacementInfo, statError := replacement.Stat()
	if err := errors.Join(statError, replacement.Close()); err != nil {
		t.Fatal(err)
	}
	if err := replacePrivate(replacement.Name(), model.EndpointPath(root), replacementInfo); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(model.EndpointPath(root)); err != nil {
		t.Fatalf("误删替换端点: %v", err)
	}
	third, err := Acquire(root)
	if err != nil {
		t.Fatalf("退出后锁未释放: %v", err)
	}
	third.Close()
}

func TestPrivateEndpointRejectsPermissionsAndSymlink(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("本测试使用POSIX权限位；Windows的DACL和重解析点由专用用例验证")
	}
	root, _ := filepath.EvalSymlinks(t.TempDir())
	instance, err := Acquire(root)
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	if err := instance.Publish(instance.Endpoint("127.0.0.1:12345")); err != nil {
		t.Fatal(err)
	}
	path := model.EndpointPath(root)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadEndpoint(root); model.CodeOf(err) != model.CodePermissionDenied {
		t.Fatalf("公开端点未拒绝: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "other"), path); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadEndpoint(root); model.CodeOf(err) != model.CodePermissionDenied {
		t.Fatalf("符号链接未拒绝: %v", err)
	}
}

type memoryListener struct {
	conn     net.Conn
	accepted bool
	closed   chan struct{}
	once     sync.Once
}

func (l *memoryListener) Accept() (net.Conn, error) {
	if !l.accepted {
		l.accepted = true
		return l.conn, nil
	}
	<-l.closed
	return nil, net.ErrClosed
}
func (l *memoryListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}
func (*memoryListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 12345}
}

func TestGracefulStopClosesIdleConnectionAndListener(t *testing.T) {
	server, peer := net.Pipe()
	defer peer.Close()
	listener := &memoryListener{conn: server, closed: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, listener, testToken, func(context.Context, model.Request) model.Response {
			t.Error("空闲连接不应受理请求")
			return model.Response{}
		})
	}()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("停止未释放空闲连接")
	}
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	var b [1]byte
	if _, err := peer.Read(b[:]); !errors.Is(err, io.EOF) {
		t.Fatalf("连接未关闭: %v", err)
	}
}

func TestNewConfigDirectoryAndUnsafeRuntimeAreHandledExplicitly(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("本测试限定Unix私有目录实现")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	configDirectory := filepath.Join(root, "new-config")
	instance, err := Acquire(configDirectory)
	if err != nil {
		t.Fatalf("首次启动未创建私有配置目录: %v", err)
	}
	if err := instance.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(configDirectory, "DisplayKVM", "runtime"), 0755); err != nil {
		t.Fatal(err)
	}
	if instance, err := Acquire(configDirectory); model.CodeOf(err) != model.CodePermissionDenied {
		if instance != nil {
			instance.Close()
		}
		t.Fatalf("宽松目录未拒绝: %v", err)
	}
}

func TestListenerRejectsPublicAddressAndInvalidToken(t *testing.T) {
	if err := ValidateListener(&addressListener{address: &net.TCPAddr{IP: net.IPv4zero, Port: 12345}}, testToken); err == nil {
		t.Fatal("允许非回环监听")
	}
	if err := ValidateListener(&addressListener{address: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 12345}}, "short"); err == nil {
		t.Fatal("允许无效认证材料")
	}
}

type addressListener struct{ address net.Addr }

func (l *addressListener) Addr() net.Addr          { return l.address }
func (*addressListener) Accept() (net.Conn, error) { return nil, net.ErrClosed }
func (*addressListener) Close() error              { return nil }

func TestConfigurationSnapshotIsImmutablePrivateAndBoundToInstance(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const document = `{"version":2,"displays":[{"id":"left","name":"左屏","identity":{"manufacturer":"ABC","serial":"same"}}],"input_schemes":[{"id":"hdmi","protocol":"vcp","vcp_code":96,"value":17}],"targets":[{"id":"work","name":"工作机","inputs":[{"display_id":"left","scheme_id":"hdmi"}]}],"groups":[{"id":"desk","name":"桌面","display_ids":["left"]}]}`
	cfg, err := config.Load(strings.NewReader(document))
	if err != nil {
		t.Fatal(err)
	}
	instance, err := Acquire(root)
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	endpoint := instance.Endpoint("127.0.0.1:12345")
	if err := instance.PublishConfiguration(cfg); err != nil {
		t.Fatal(err)
	}
	if err := instance.Publish(endpoint); err != nil {
		t.Fatal(err)
	}
	cfg.Targets[0].Name = "后来修改"
	if err := instance.PublishConfiguration(cfg); err == nil {
		t.Fatal("允许修改本轮已发布配置")
	}
	loaded, err := LoadConfiguration(root, endpoint)
	if err != nil || loaded.Targets[0].Name != "工作机" || loaded.Groups[0].ID != "desk" {
		t.Fatalf("固定配置快照发生偏离: %+v %v", loaded, err)
	}
	wrongInstance := endpoint
	wrongInstance.Token = testToken
	if _, err := LoadConfiguration(root, wrongInstance); model.CodeOf(err) != model.CodeDaemonUnavailable {
		t.Fatalf("允许跨实例读取配置: %v", err)
	}
	path := configurationPath(filepath.Dir(model.EndpointPath(root)), endpoint.Token)
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		// Windows权限由DACL而非POSIX模式位控制；只隔离权限位断言，
		// 固定快照、实例绑定及关闭清理仍必须在Windows真实执行。
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfiguration(root, endpoint); model.CodeOf(err) != model.CodePermissionDenied {
			t.Fatalf("公开配置未拒绝: %v", err)
		}
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := instance.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("退出未回收本轮配置: %v", err)
	}
	if _, err := LoadConfiguration(root, endpoint); err == nil {
		t.Fatal("退出后仍提供配置")
	}
}

func TestServeConnPreAuthTimeoutUsesConnectTimeout(t *testing.T) {
	server, peer := net.Pipe()
	defer peer.Close()
	done := make(chan struct{})
	start := time.Now()
	go func() {
		defer close(done)
		ServeConn(context.Background(), server, testToken, func(context.Context, model.Request) model.Response {
			t.Error("未发首帧的连接不应进入处理器")
			return model.Response{}
		})
	}()
	select {
	case <-done:
	case <-time.After(model.ConnectTimeout + 3*time.Second):
		t.Fatal("首帧读超时未按 ConnectTimeout 收紧")
	}
	elapsed := time.Since(start)
	if elapsed < model.ConnectTimeout-200*time.Millisecond || elapsed >= 5*time.Second {
		t.Fatalf("首帧读超时时长异常: %v (期望约 %v)", elapsed, model.ConnectTimeout)
	}
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	var b [1]byte
	if _, err := peer.Read(b[:]); !errors.Is(err, io.EOF) {
		t.Fatalf("超时后连接未关闭: %v", err)
	}
}

func TestServeConnectionSaturationBackpressureAndRecovery(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var active atomic.Int32
	var maxActive atomic.Int32
	entered := make(chan struct{}, maxConcurrentConnections+4)
	release := make(chan struct{})
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- Serve(ctx, listener, testToken, func(ctx context.Context, req model.Request) model.Response {
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer active.Add(-1)
			entered <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
			}
			return model.Response{Version: model.ProtocolVersion, ID: req.ID, Operation: req.Operation, Devices: []model.Device{}}
		})
	}()

	dialAndSend := func(id string) (net.Conn, error) {
		conn, err := net.DialTimeout("tcp4", addr, 2*time.Second)
		if err != nil {
			return nil, err
		}
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		payload, _ := json.Marshal(model.Request{Version: model.ProtocolVersion, ID: model.RequestID(id), Token: testToken, Operation: model.OperationEnumerate})
		if err := WriteFrame(conn, payload); err != nil {
			conn.Close()
			return nil, err
		}
		return conn, nil
	}

	conns := make([]net.Conn, 0, maxConcurrentConnections)
	defer func() {
		for _, c := range conns {
			c.Close()
		}
	}()
	for i := 0; i < maxConcurrentConnections; i++ {
		c, err := dialAndSend(fmt.Sprintf("sat-%d", i))
		if err != nil {
			close(release)
			t.Fatalf("第 %d 个连接建立失败: %v", i+1, err)
		}
		conns = append(conns, c)
	}
	for i := 0; i < maxConcurrentConnections; i++ {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			close(release)
			t.Fatalf("仅 %d/%d 连接进入处理器", i, maxConcurrentConnections)
		}
	}

	// 第 65 个连接应被背压立即关闭，不得进入处理器。
	extra, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		close(release)
		t.Fatalf("第 65 个连接拨号失败: %v", err)
	}
	_ = extra.SetDeadline(time.Now().Add(2 * time.Second))
	extraReq, _ := json.Marshal(model.Request{Version: model.ProtocolVersion, ID: "sat-overflow", Token: testToken, Operation: model.OperationEnumerate})
	if writeErr := WriteFrame(extra, extraReq); writeErr == nil {
		if _, readErr := ReadFrame(extra); readErr == nil {
			extra.Close()
			close(release)
			t.Fatal("饱和时第 65 个连接不应收到正常响应")
		}
	}
	extra.Close()
	if got := maxActive.Load(); got > maxConcurrentConnections {
		close(release)
		t.Fatalf("并发活跃数超过上限: %d > %d", got, maxConcurrentConnections)
	}

	// 释放全部 64 个连接，并确认服务端恢复受理新连接。
	close(release)
	for i, c := range conns {
		if _, err := ReadFrame(c); err != nil {
			t.Fatalf("第 %d 个连接读取响应失败: %v", i+1, err)
		}
		c.Close()
	}
	conns = nil

	deadline := time.Now().Add(3 * time.Second)
	for {
		c, err := dialAndSend("sat-recover")
		if err == nil {
			data, rerr := ReadFrame(c)
			c.Close()
			if rerr == nil {
				resp, derr := model.DecodeResponse(data)
				if derr == nil && resp.ID == "sat-recover" && resp.Error == nil {
					break
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("释放饱和连接后未能恢复受理新请求")
		}
		time.Sleep(20 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-serveDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Serve 退出异常: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve 未及时退出")
	}
}

func TestServeConnTrailingBytesCancelHandler(t *testing.T) {
	server, peer := net.Pipe()
	defer peer.Close()
	started, canceled, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		ServeConn(context.Background(), server, testToken, func(ctx context.Context, req model.Request) model.Response {
			close(started)
			<-ctx.Done()
			close(canceled)
			return model.Response{Version: model.ProtocolVersion, ID: req.ID, Operation: req.Operation, Devices: []model.Device{}}
		})
	}()
	_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
	data, _ := json.Marshal(model.Request{Version: model.ProtocolVersion, ID: "trailing-1", Token: testToken, Operation: model.OperationEnumerate})
	if err := WriteFrame(peer, data); err != nil {
		t.Fatal(err)
	}
	<-started
	if _, err := peer.Write([]byte{'x'}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("尾随流水线字节未取消当前请求")
	}
	// 读走响应帧或关闭对端，让 ServeConn 正常完成退出。
	peer.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ServeConn 未在尾随字节取消后退出")
	}
}

func TestServeConnOversizedNonSwitchResponseFallsBackToError(t *testing.T) {
	server, peer := net.Pipe()
	defer peer.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ServeConn(context.Background(), server, testToken, func(_ context.Context, req model.Request) model.Response {
			devices := make([]model.Device, 0, 2000)
			name := strings.Repeat("D", 600)
			for i := 0; i < 2000; i++ {
				devices = append(devices, model.Device{BackendID: fmt.Sprintf("d-%d", i), Name: name})
			}
			return model.Response{Version: model.ProtocolVersion, ID: req.ID, Operation: req.Operation, Devices: devices}
		})
	}()
	_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
	reqData, _ := json.Marshal(model.Request{Version: model.ProtocolVersion, ID: "oversize-1", Token: testToken, Operation: model.OperationEnumerate})
	if err := WriteFrame(peer, reqData); err != nil {
		t.Fatal(err)
	}
	respData, err := ReadFrame(peer)
	if err != nil {
		t.Fatalf("非 SwitchResult 超大响应应回退错误帧而非断连: %v", err)
	}
	resp, err := model.DecodeResponse(respData)
	if err != nil || resp.ID != "oversize-1" || resp.Operation != model.OperationEnumerate {
		t.Fatalf("回退错误响应无效: %+v %v", resp, err)
	}
	if resp.Error == nil || resp.Error.Code != model.CodeMessageTooLarge {
		t.Fatalf("期望 CodeMessageTooLarge，实际: %+v", resp.Error)
	}
	peer.Close()
	<-done
}

func TestWrapPublishErrorPreservesModelError(t *testing.T) {
	denied := model.NewError(model.CodePermissionDenied, "无权创建或替换", nil)
	got := wrapPublishError("外层兜底", denied)
	if got != denied || model.CodeOf(got) != model.CodePermissionDenied {
		t.Fatalf("未原样透传 *model.Error: %v", got)
	}
	joined := errors.Join(denied, errors.New("附加清理错误"))
	gotJoined := wrapPublishError("外层兜底", joined)
	if model.CodeOf(gotJoined) != model.CodePermissionDenied || !errors.Is(gotJoined, denied) {
		t.Fatalf("未保留包裹的 *model.Error 分类: %v", gotJoined)
	}
	plain := errors.New("disk full")
	gotPlain := wrapPublishError("外层兜底", plain)
	if model.CodeOf(gotPlain) != model.CodeIO || !errors.Is(gotPlain, plain) {
		t.Fatalf("未分类错误应包裹为 CodeIO 并保留原因链: %v", gotPlain)
	}
}

func TestPrivateRuntimeReadOnlyMissingDirChecksAncestors(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("本测试使用POSIX权限位")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sampleEndpoint := model.Endpoint{
		Version:         model.EndpointVersion,
		ProtocolVersion: model.ProtocolVersion,
		Network:         "tcp4",
		Address:         "127.0.0.1:12345",
		Token:           testToken,
		PID:             os.Getpid(),
		StartedAt:       time.Now(),
	}

	unsafeParent := filepath.Join(root, "unsafe")
	if err := os.Mkdir(unsafeParent, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unsafeParent, 0777); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unsafeParent, 0700) })

	unsafeMissing := filepath.Join(unsafeParent, "missing-config")
	if _, _, err := privateRuntime(unsafeMissing, false); model.CodeOf(err) != model.CodePermissionDenied {
		t.Fatalf("只读缺失目录应继续检出不安全祖先并返回 CodePermissionDenied，实际: %v", err)
	}
	if _, err := LoadConfiguration(unsafeMissing, sampleEndpoint); model.CodeOf(err) != model.CodePermissionDenied {
		t.Fatalf("LoadConfiguration 应透传祖先不安全的 CodePermissionDenied，实际: %v", err)
	}

	safeParent := filepath.Join(root, "safe")
	if err := os.Mkdir(safeParent, 0700); err != nil {
		t.Fatal(err)
	}
	safeMissing := filepath.Join(safeParent, "missing-config")
	if _, _, err := privateRuntime(safeMissing, false); model.CodeOf(err) != model.CodeIO {
		t.Fatalf("祖先全部安全的只读缺失目录应返回 CodeIO，实际: %v", err)
	}
	if _, err := LoadConfiguration(safeMissing, sampleEndpoint); model.CodeOf(err) != model.CodeDaemonUnavailable {
		t.Fatalf("LoadConfiguration 在运行目录安全缺失时应映射为 CodeDaemonUnavailable，实际: %v", err)
	}
	// configDirectory 存在但 DisplayKVM/runtime 缺失时同样应返回 CodeDaemonUnavailable。
	emptyConfig := filepath.Join(safeParent, "empty-config")
	if err := os.Mkdir(emptyConfig, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfiguration(emptyConfig, sampleEndpoint); model.CodeOf(err) != model.CodeDaemonUnavailable {
		t.Fatalf("DisplayKVM/runtime 缺失时应映射为 CodeDaemonUnavailable，实际: %v", err)
	}

	// 非 root 下父目录为 0000（os.Lstat 返回 EACCES）应归类为 CodePermissionDenied，而非 CodeIO/CodeDaemonUnavailable。
	if os.Geteuid() != 0 {
		lockedParent := filepath.Join(root, "locked")
		if err := os.Mkdir(lockedParent, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(lockedParent, 0000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(lockedParent, 0700) })

		lockedChild := filepath.Join(lockedParent, "cfg")
		if _, _, err := privateRuntime(lockedChild, false); model.CodeOf(err) != model.CodePermissionDenied {
			t.Fatalf("0000 父目录只读探测应返回 CodePermissionDenied，实际: %v", err)
		}
		if _, err := LoadConfiguration(lockedChild, sampleEndpoint); model.CodeOf(err) != model.CodePermissionDenied {
			t.Fatalf("LoadConfiguration 遇 0000 父目录应透传 CodePermissionDenied，实际: %v", err)
		}
	}
}

func TestPrivatePublishSweepsStalePublicationsSafely(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(strings.NewReader(`{"version":2,"displays":[],"input_schemes":[],"targets":[],"groups":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	instance, err := Acquire(root)
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	runtimeDir := filepath.Dir(model.EndpointPath(root))

	writePrivate := func(name string) string {
		t.Helper()
		f, err := createPrivateTemp(runtimeDir, ".seed-*")
		if err != nil {
			t.Fatal(err)
		}
		tmp := f.Name()
		if _, err := f.WriteString("{}"); err != nil {
			f.Close()
			t.Fatal(err)
		}
		info, statErr := f.Stat()
		if err := errors.Join(statErr, f.Close()); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(runtimeDir, name)
		if err := replacePrivate(tmp, target, info); err != nil {
			t.Fatal(err)
		}
		return target
	}
	mustExist := func(path, desc string) {
		t.Helper()
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("%s 被误删或不可见 (%s): %v", desc, path, err)
		}
	}
	mustNotExist := func(path, desc string) {
		t.Helper()
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s 未被清扫 (%s): %v", desc, path, err)
		}
	}

	staleCfg := writePrivate("config-stale-orphan.json")
	staleTemp := writePrivate(".publish-deadbeef")
	unrelated := writePrivate("keep-me.json")
	staleDir := filepath.Join(runtimeDir, ".publish-dir")
	if err := os.Mkdir(staleDir, 0700); err != nil {
		t.Fatal(err)
	}

	var looseCfg, symCfg, hardTarget, hardCfg string
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		looseCfg = writePrivate("config-loose.json")
		if err := os.Chmod(looseCfg, 0644); err != nil {
			t.Fatal(err)
		}
		symCfg = filepath.Join(runtimeDir, "config-symlink.json")
		if err := os.Symlink(unrelated, symCfg); err != nil {
			t.Fatal(err)
		}
		hardTarget = writePrivate("hard-target.dat")
		hardCfg = filepath.Join(runtimeDir, "config-hardlink.json")
		if err := os.Link(hardTarget, hardCfg); err != nil {
			t.Fatal(err)
		}
	}

	endpoint := instance.Endpoint("127.0.0.1:12345")
	if err := instance.PublishConfiguration(cfg); err != nil {
		t.Fatal(err)
	}
	if err := instance.Publish(endpoint); err != nil {
		t.Fatal(err)
	}
	mustNotExist(staleCfg, "孤儿旧配置")
	mustNotExist(staleTemp, "孤儿临时发布文件")
	mustExist(filepath.Join(runtimeDir, "instance.lock"), "实例锁")
	mustExist(filepath.Join(runtimeDir, "endpoint.json"), "当前端点")
	mustExist(configurationPath(runtimeDir, endpoint.Token), "当前活跃配置")
	mustExist(unrelated, "无关文件")
	mustExist(staleDir, "同名目录")
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		mustExist(looseCfg, "宽松权限旧配置")
		mustExist(symCfg, "符号链接旧配置")
		mustExist(hardCfg, "多硬链接旧配置")
		mustExist(hardTarget, "硬链接目标")
	}

	// 验证 PublishRuntime 换地址分支与热重载分支均会清扫孤儿文件且保留当前活跃配置。
	staleCfg2 := writePrivate("config-stale-round2.json")
	staleTemp2 := writePrivate(".publish-round2")
	second, err := instance.PublishRuntime("127.0.0.1:12346", cfg)
	if err != nil {
		t.Fatal(err)
	}
	mustNotExist(staleCfg2, "换轮前孤儿旧配置")
	mustNotExist(staleTemp2, "换轮前孤儿临时文件")
	mustNotExist(configurationPath(runtimeDir, endpoint.Token), "上一轮旧配置")
	mustExist(configurationPath(runtimeDir, second.Token), "新轮次活跃配置")

	staleCfg3 := writePrivate("config-stale-reload.json")
	staleTemp3 := writePrivate(".publish-reload")
	third, err := instance.PublishRuntime("127.0.0.1:12346", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if third.Token != second.Token {
		t.Fatalf("热重载不应更换令牌: %s vs %s", third.Token, second.Token)
	}
	mustNotExist(staleCfg3, "热重载前孤儿旧配置")
	mustNotExist(staleTemp3, "热重载前孤儿临时文件")
	mustExist(configurationPath(runtimeDir, third.Token), "热重载活跃配置")
}
