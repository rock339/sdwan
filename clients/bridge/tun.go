package sdwanmobile

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"os"
	"sync"
	"syscall"

	"sdwan/internal/platform"
	"sdwan/internal/proto"
)

// fdTun 把 Android VpnService.detachFd() 得到的文件描述符包装成 platform.TunDevice。
//
// 约定：
//   - fd 的所有权转移给本类型，Close 时由 Go 关闭；
//   - 读阻塞无法被 ctx 打断，需通过 Close 解除（与 linuxTun 一致）；
//   - 地址、路由、DNS 已由 VpnService.Builder 在 establish 前配置，
//     因此本类型不实现 platform.AddrManager。
type fdTun struct {
	file *os.File
	name string
	mtu  int

	mu     sync.Mutex
	closed bool
}

func newFdTun(fd int, name string, mtu int) *fdTun {
	if name == "" {
		name = "tun0"
	}
	if mtu <= 0 {
		mtu = 1240
	}
	return &fdTun{file: os.NewFile(uintptr(fd), "sdwan-tun"), name: name, mtu: mtu}
}

func (t *fdTun) Name() string { return t.name }

func (t *fdTun) MTU() int { return t.mtu }

func (t *fdTun) ReadPacket(_ context.Context, buf []byte) (int, error) {
	if len(buf) < t.mtu {
		return 0, io.ErrShortBuffer
	}
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return 0, io.EOF
	}
	n, err := t.file.Read(buf)
	if err != nil {
		if errors.Is(err, os.ErrClosed) || errors.Is(err, syscall.EBADF) {
			return 0, io.EOF
		}
		return 0, err
	}
	return n, nil
}

func (t *fdTun) WritePacket(_ context.Context, pkt []byte) error {
	if len(pkt) == 0 {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return io.EOF
	}
	_, err := t.file.Write(pkt)
	return err
}

func (t *fdTun) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	t.mu.Unlock()
	return t.file.Close()
}

// tunProvider 是固定 fd 的 platform.TunProvider。
type tunProvider struct {
	dev *fdTun
}

func (p tunProvider) Open(context.Context, platform.TunConfig) (platform.TunDevice, error) {
	if p.dev == nil {
		return nil, ErrNoTun
	}
	return p.dev, nil
}

// flowTun 把 iOS NEPacketTunnelProvider 的 packetFlow 包装成 platform.TunDevice。
// 读写由 Swift 侧实现（桥接层不感知 NE 的 async API）。
type flowTun struct {
	flow PacketFlow
	mtu  int
	name string

	mu     sync.Mutex
	closed bool
}

func (t *flowTun) Name() string { return t.name }

func (t *flowTun) MTU() int { return t.mtu }

func (t *flowTun) ReadPacket(ctx context.Context, buf []byte) (int, error) {
	if len(buf) < t.mtu {
		return 0, io.ErrShortBuffer
	}
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return 0, io.EOF
	}
	pkt, err := t.flow.ReadPacket()
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, err
	}
	if len(pkt) > len(buf) {
		pkt = pkt[:len(buf)]
	}
	return copy(buf, pkt), nil
}

func (t *flowTun) WritePacket(_ context.Context, pkt []byte) error {
	if len(pkt) == 0 {
		return nil
	}
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return io.EOF
	}
	return t.flow.WritePacket(pkt)
}

func (t *flowTun) Close() error {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	return nil
}

type flowProvider struct{ dev *flowTun }

func (p flowProvider) Open(context.Context, platform.TunConfig) (platform.TunDevice, error) {
	if p.dev == nil {
		return nil, ErrNoTun
	}
	return p.dev, nil
}

// mobileRoutes 是移动端的 RouteManager：路由在建立隧道时一次性交给系统。
//
// Android 的 VpnService 与 iOS 的 NEPacketTunnelNetworkSettings 都只允许在
// 建立隧道时声明路由，运行期无法逐条增删；因此这里接受并记录，不写系统表。
// netmap 的子网路由变化需要重连（状态里通过 NetmapVersion 体现）。
type mobileRoutes struct {
	logf func(string)

	mu     sync.Mutex
	routes []platform.Route
}

func (m *mobileRoutes) setLog(f func(string)) {
	m.mu.Lock()
	m.logf = f
	m.mu.Unlock()
}

func (m *mobileRoutes) note(msg string) {
	m.mu.Lock()
	f := m.logf
	m.mu.Unlock()
	if f != nil {
		f(msg)
	}
}

func (m *mobileRoutes) Add(_ context.Context, r platform.Route) error {
	m.mu.Lock()
	m.routes = append(m.routes, r)
	m.mu.Unlock()
	m.note("route add deferred to system: " + r.Dst.String())
	return nil
}

func (m *mobileRoutes) Delete(_ context.Context, r platform.Route) error {
	m.mu.Lock()
	out := m.routes[:0]
	for _, cur := range m.routes {
		if cur != r {
			out = append(out, cur)
		}
	}
	m.routes = out
	m.mu.Unlock()
	m.note("route delete deferred to system: " + r.Dst.String())
	return nil
}

func (m *mobileRoutes) Replace(_ context.Context, rs []platform.Route) error {
	m.mu.Lock()
	m.routes = append([]platform.Route(nil), rs...)
	m.mu.Unlock()
	m.note("route replace deferred to system")
	return nil
}

func (m *mobileRoutes) InterfaceAddrs(_ context.Context, _ string) ([]netip.Prefix, error) {
	return nil, nil
}

func (m *mobileRoutes) SetMTU(_ context.Context, _ string, _ int) error { return nil }

// mobileDNS 是移动端的 DNSManager：DNS 服务器同样在建立隧道时下发。
type mobileDNS struct{}

func (mobileDNS) Apply(_ context.Context, _ string, _ proto.DNSConfig) error { return nil }

func (mobileDNS) Restore(context.Context) error { return nil }
