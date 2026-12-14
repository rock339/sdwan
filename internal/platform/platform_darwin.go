//go:build darwin && !ios

// Package platform 的 macOS 实现：utun（AF_SYSTEM/SYSPROTO_CONTROL）+ iproute 命令。
//
// 说明：本文件只做过 `GOOS=darwin go build` 交叉编译验证，**未在真机运行**。
// 上机复现方式见 docs/cli.md「macOS 桌面端」：需要 root 创建 utun 并修改路由表。
package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	// utunHeaderLen 是 utun 每个报文前的 4B 地址族头（大端 AF_*）。
	utunHeaderLen = 4
	// utunControlName 是内核控制通道名。
	utunControlName = "com.apple.net.utun_control"
	// utunOptIfname 是读取接口名的 sockopt。
	utunOptIfname = 2
	// ctlIOCGInfo 是 CTLIOCGINFO 的 ioctl 编号。
	ctlIOCGINFO = 0xc0644e03

	afSystem        = 32
	afSysControl    = 2
	sysProtoControl = 2
)

// ctlInfo 对应 <sys/kern_control.h> 的 struct ctl_info。
type ctlInfo struct {
	ID   uint32
	Name [96]byte
}

// sockaddrCtl 对应 <sys/kern_control.h> 的 struct sockaddr_ctl。
type sockaddrCtl struct {
	Len      uint8
	Family   uint8
	SysAddr  uint16
	ID       uint32
	Unit     uint32
	Reserved [5]uint32
}

// NewTunProvider 返回 macOS 的 utun 实现。
func NewTunProvider() TunProvider { return darwinTunProvider{} }

type darwinTunProvider struct{}

func (darwinTunProvider) Open(ctx context.Context, cfg TunConfig) (TunDevice, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	mtu := cfg.MTU
	if mtu <= 0 {
		mtu = OptimumMTU
	}

	fd, name, err := openUtun()
	if err != nil {
		return nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("platform: utun 设置非阻塞失败: %w", err)
	}

	dev := &darwinTun{
		file: os.NewFile(uintptr(fd), name),
		name: name,
		mtu:  mtu,
		rbuf: make([]byte, mtu+utunHeaderLen+128),
		wbuf: make([]byte, mtu+utunHeaderLen+128),
	}
	if err := dev.configure(ctx, cfg.Addrs, mtu); err != nil {
		_ = dev.Close()
		return nil, err
	}
	return dev, nil
}

// openUtun 创建并连接一个 utun 控制通道，返回 fd 与接口名（如 utun4）。
func openUtun() (int, string, error) {
	fd, err := unix.Socket(afSystem, unix.SOCK_DGRAM, sysProtoControl)
	if err != nil {
		return -1, "", fmt.Errorf("platform: socket(AF_SYSTEM): %w", err)
	}

	info := ctlInfo{}
	copy(info.Name[:], utunControlName)
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(ctlIOCGINFO), uintptr(unsafe.Pointer(&info))); errno != 0 {
		_ = unix.Close(fd)
		return -1, "", fmt.Errorf("platform: CTLIOCGINFO: %w", errno)
	}

	// 内核按 sc_unit 分配接口；0..15 逐个尝试，已占用会返回 EEXIST。
	var lastErr error
	for unit := uint32(0); unit < 16; unit++ {
		sa := sockaddrCtl{
			Len:     uint8(unsafe.Sizeof(sockaddrCtl{})),
			Family:  afSystem,
			SysAddr: afSysControl,
			ID:      info.ID,
			Unit:    unit,
		}
		_, _, errno := unix.Syscall(unix.SYS_CONNECT, uintptr(fd),
			uintptr(unsafe.Pointer(&sa)), unsafe.Sizeof(sa))
		if errno == 0 {
			name := fmt.Sprintf("utun%d", unit)
			if got, err := unix.GetsockoptString(fd, sysProtoControl, utunOptIfname); err == nil && got != "" {
				name = got
			}
			return fd, name, nil
		}
		lastErr = errno
	}
	_ = unix.Close(fd)
	return -1, "", fmt.Errorf("platform: 没有可用的 utun 单元: %w", lastErr)
}

// darwinTun 是 utun 设备的 TunDevice 实现。
//
// utun 报文带 4B 地址族前缀：读时剥离、写时补齐。
// 收发各用一块复用缓冲，避免每包 make（只在本平台实现，未上机验证）。
type darwinTun struct {
	file *os.File
	name string
	mtu  int

	rmu   sync.Mutex
	rbuf  []byte
	wmu   sync.Mutex
	wbuf  []byte
	once  sync.Once
	close error
}

func (t *darwinTun) Name() string { return t.name }

func (t *darwinTun) MTU() int { return t.mtu }

// configure 用 ifconfig 下发地址与 MTU。
func (t *darwinTun) configure(ctx context.Context, addrs []netip.Prefix, mtu int) error {
	for _, p := range addrs {
		if err := addAddr(ctx, t.name, p); err != nil {
			return err
		}
	}
	if _, err := commandRunner(ctx, "ifconfig", t.name, "mtu", strconv.Itoa(mtu), "up"); err != nil {
		return err
	}
	return nil
}

func (t *darwinTun) ReadPacket(_ context.Context, buf []byte) (int, error) {
	t.rmu.Lock()
	defer t.rmu.Unlock()

	n, err := t.file.Read(t.rbuf)
	if err != nil {
		if errors.Is(err, os.ErrClosed) || errors.Is(err, io.EOF) {
			return 0, io.EOF
		}
		return 0, err
	}
	if n <= utunHeaderLen {
		return 0, nil
	}
	return copy(buf, t.rbuf[utunHeaderLen:n]), nil
}

func (t *darwinTun) WritePacket(_ context.Context, pkt []byte) error {
	if len(pkt) == 0 {
		return nil
	}
	af, err := familyOf(pkt[0])
	if err != nil {
		return err
	}

	t.wmu.Lock()
	defer t.wmu.Unlock()

	if utunHeaderLen+len(pkt) > len(t.wbuf) {
		t.wbuf = make([]byte, utunHeaderLen+len(pkt))
	}
	t.wbuf[0], t.wbuf[1], t.wbuf[2], t.wbuf[3] = 0, 0, byte(af>>8), byte(af)
	copy(t.wbuf[utunHeaderLen:], pkt)

	if _, err := t.file.Write(t.wbuf[:utunHeaderLen+len(pkt)]); err != nil {
		return err
	}
	return nil
}

func (t *darwinTun) Close() error {
	t.once.Do(func() { t.close = t.file.Close() })
	return t.close
}

// familyOf 按 IP 版本返回 utun 头里的 AF 值。
func familyOf(version byte) (uint16, error) {
	switch version >> 4 {
	case 4:
		return unix.AF_INET, nil
	case 6:
		return unix.AF_INET6, nil
	}
	return 0, fmt.Errorf("platform: 未知 IP 版本 0x%02x", version)
}

// NewRouteManager 返回 macOS 的 route(8) 实现。
func NewRouteManager() RouteManager { return darwinRoutes{} }

type darwinRoutes struct{}

func (darwinRoutes) Add(ctx context.Context, r Route) error {
	_, err := commandRunner(ctx, "route", routeArgs("add", r)...)
	return err
}

func (darwinRoutes) Delete(ctx context.Context, r Route) error {
	_, err := commandRunner(ctx, "route", routeArgs("delete", r)...)
	return err
}

// Replace 先删后加，保证重复下发幂等（macOS 的 route 没有 replace 子命令）。
func (darwinRoutes) Replace(ctx context.Context, rs []Route) error {
	for _, r := range rs {
		_, _ = commandRunner(ctx, "route", routeArgs("delete", r)...)
		if _, err := commandRunner(ctx, "route", routeArgs("add", r)...); err != nil {
			return err
		}
	}
	return nil
}

func (darwinRoutes) InterfaceAddrs(ctx context.Context, iface string) ([]netip.Prefix, error) {
	return readIfconfigAddrs(ctx, iface)
}

func (darwinRoutes) SetMTU(ctx context.Context, iface string, mtu int) error {
	_, err := commandRunner(ctx, "ifconfig", iface, "mtu", strconv.Itoa(mtu))
	return err
}

// NewAddrManager 返回 macOS 的地址热更新实现（ifconfig alias）。
func NewAddrManager() AddrManager { return darwinAddrs{} }

type darwinAddrs struct{}

// SetAddrs 把接口地址对齐到目标集合；先加后删，失败即返回（不做回滚，保持行为可预期）。
func (darwinAddrs) SetAddrs(ctx context.Context, iface string, want []netip.Prefix) error {
	current, err := readIfconfigAddrs(ctx, iface)
	if err != nil {
		return err
	}

	wantSet := make(map[netip.Prefix]struct{}, len(want))
	for _, p := range want {
		if p.IsValid() {
			wantSet[p] = struct{}{}
		}
	}
	curSet := make(map[netip.Prefix]struct{}, len(current))
	for _, p := range current {
		curSet[p] = struct{}{}
	}

	for p := range wantSet {
		if _, ok := curSet[p]; ok {
			continue
		}
		if err := addAddr(ctx, iface, p); err != nil {
			return err
		}
	}
	for p := range curSet {
		if _, ok := wantSet[p]; ok {
			continue
		}
		if _, err := commandRunner(ctx, "ifconfig", iface, "-alias", p.String()); err != nil {
			return err
		}
	}
	return nil
}

// addAddr 用 ifconfig 添加一个地址（v4 用点对点写法，v6 用前缀写法）。
func addAddr(ctx context.Context, iface string, p netip.Prefix) error {
	addr := p.Addr()
	var args []string
	if addr.Is4() {
		mask := mask4(p.Bits())
		// utun 是点对点接口：第一个地址是本端，第二个是"对端"，这里填自身。
		args = []string{iface, "inet", addr.String(), addr.String(), "netmask", mask, "alias"}
	} else {
		args = []string{iface, "inet6", fmt.Sprintf("%s/%d", addr.String(), p.Bits()), "alias"}
	}
	_, err := commandRunner(ctx, "ifconfig", args...)
	return err
}

// readIfconfigAddrs 解析 `ifconfig <iface>` 里的 inet/inet6 行。
func readIfconfigAddrs(ctx context.Context, iface string) ([]netip.Prefix, error) {
	out, err := commandRunner(ctx, "ifconfig", iface)
	if err != nil {
		return nil, err
	}
	var prefixes []netip.Prefix
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		for i := 0; i < len(fields); i++ {
			switch fields[i] {
			case "inet":
				if i+1 >= len(fields) {
					continue
				}
				addr, err := netip.ParseAddr(fields[i+1])
				if err != nil {
					continue
				}
				prefixes = append(prefixes, netip.PrefixFrom(addr, 32))
			case "inet6":
				if i+1 >= len(fields) || strings.HasPrefix(fields[i+1], "fe80") {
					continue
				}
				p, err := netip.ParsePrefix(strings.TrimSuffix(fields[i+1], "%"+iface))
				if err != nil {
					continue
				}
				prefixes = append(prefixes, p)
			}
		}
	}
	return prefixes, nil
}

// routeArgs 生成 route(8) 参数。
func routeArgs(action string, r Route) []string {
	args := []string{"-n", action}
	if r.Dst.Addr().Is6() {
		args = append(args, "-inet6")
	}
	if r.Dst.Bits() == r.Dst.Addr().BitLen() {
		args = append(args, "-host", r.Dst.Addr().String())
	} else if r.Dst.Addr().Is4() {
		args = append(args, "-net", r.Dst.Masked().Addr().String(), "-netmask", mask4(r.Dst.Bits()))
	} else {
		args = append(args, "-net", r.Dst.Masked().String())
	}
	if r.Via.IsValid() {
		args = append(args, r.Via.String())
	} else if r.Iface != "" {
		args = append(args, "-interface", r.Iface)
	}
	return args
}

// mask4 把前缀长度转成点分掩码。
func mask4(bits int) string {
	var n uint32
	if bits > 0 {
		n = ^uint32(0) << (32 - bits)
	}
	return fmt.Sprintf("%d.%d.%d.%d", byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
}

// commandFunc 执行一条系统命令并返回 stdout，便于测试替换。
type commandFunc func(ctx context.Context, name string, args ...string) ([]byte, error)

var commandRunner commandFunc = defaultRunner

func defaultRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("platform: %s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return out, nil
}
