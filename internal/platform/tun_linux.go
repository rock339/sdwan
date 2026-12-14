//go:build linux && !android && !openwrt

package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ifReqLen 是 struct ifreq 的保守长度（IFNAMSIZ + 24B 联合体）。
const ifReqLen = unix.IFNAMSIZ + 24

type linuxTun struct {
	file *os.File
	name string
	mtu  int

	mu     sync.Mutex
	closed bool
}

// NewTunProvider 返回 Linux 下的 TUN 实现（/dev/net/tun，IFF_TUN | IFF_NO_PI）。
//
// 说明：本实现只负责数据面收发；地址、路由、MTU 与 MSS 钳制由 RouteManager
// 在 T1.6 后续接入，当前 TUN 打开后不做系统配置。
func NewTunProvider() TunProvider { return linuxTunProvider{} }

type linuxTunProvider struct{}

func (linuxTunProvider) Open(ctx context.Context, cfg TunConfig) (TunDevice, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("platform: open /dev/net/tun: %w", err)
	}

	name := cfg.Name
	if name == "" {
		name = "sdwan0"
	}

	var ifr [ifReqLen]byte
	copy(ifr[:unix.IFNAMSIZ-1], name)
	flags := uint16(unix.IFF_TUN | unix.IFF_NO_PI)
	putUint16LE(ifr[unix.IFNAMSIZ:], flags)

	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(unix.TUNSETIFF), uintptr(unsafe.Pointer(&ifr[0])))
	if errno != 0 {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("platform: TUNSETIFF %q: %w", name, errno)
	}

	actual := trimName(ifr[:unix.IFNAMSIZ])
	mtu := cfg.MTU
	if mtu <= 0 {
		mtu = OptimumMTU
	}

	addrs := make([]string, 0, len(cfg.Addrs))
	for _, p := range cfg.Addrs {
		addrs = append(addrs, p.String())
	}
	if err := configureTun(ctx, actual, addrs, mtu); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}

	return &linuxTun{
		file: os.NewFile(uintptr(fd), "/dev/net/tun"),
		name: actual,
		mtu:  mtu,
	}, nil
}

// Name 返回实际创建的接口名（内核可能追加序号）。
func (t *linuxTun) Name() string { return t.name }

func (t *linuxTun) MTU() int { return t.mtu }

// ReadPacket 读取一个内层 IP 包。ctx 取消不会中断阻塞读，
// 需通过 Close 关闭设备解除阻塞。
func (t *linuxTun) ReadPacket(_ context.Context, buf []byte) (int, error) {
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
		if errors.Is(err, os.ErrClosed) {
			return 0, io.EOF
		}
		return 0, err
	}
	return n, nil
}

func (t *linuxTun) WritePacket(_ context.Context, pkt []byte) error {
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

func (t *linuxTun) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	t.mu.Unlock()
	return t.file.Close()
}

func putUint16LE(b []byte, v uint16) {
	b[0] = byte(v)
	b[1] = byte(v >> 8)
}

func trimName(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}
