package path

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"

	"sdwan/internal/proto"
)

// MaxDatagram 是单条隧道帧允许的最大 UDP 载荷（与接收缓冲一致）。
const MaxDatagram = 1500

// UDP Transport 的错误。
var (
	ErrNoEndpoint     = errors.New("path: no endpoint for peer")
	ErrFrameTooLarge  = errors.New("path: frame exceeds datagram limit")
	ErrNoUDPConn      = errors.New("path: nil udp conn")
	ErrInvalidAddress = errors.New("path: invalid endpoint address")
)

// UDPTransport 是 Transport 的 UDP 实现：按对端当前候选地址发送隧道帧。
// 它只发不收；收包与"源地址 → 对端"的映射由探测/选路层完成。
type UDPTransport struct {
	conn *net.UDPConn

	mu  sync.RWMutex
	eps map[proto.NodeKey]netip.AddrPort
}

// NewUDPTransport 用已建立的 UDP socket 构造发送器。
// 探测与数据共用同一 socket，以保持同一 NAT 映射。
func NewUDPTransport(conn *net.UDPConn) *UDPTransport {
	return &UDPTransport{conn: conn, eps: make(map[proto.NodeKey]netip.AddrPort)}
}

// SetEndpoint 更新对端当前使用的地址；传入零值表示删除。
func (t *UDPTransport) SetEndpoint(peer proto.NodeKey, addr netip.AddrPort) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !addr.IsValid() {
		delete(t.eps, peer)
		return
	}
	t.eps[peer] = addr
}

// Endpoint 返回对端当前地址。
func (t *UDPTransport) Endpoint(peer proto.NodeKey) (netip.AddrPort, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	addr, ok := t.eps[peer]
	return addr, ok
}

// Send 把一帧发往对端。
func (t *UDPTransport) Send(ctx context.Context, peer proto.NodeKey, frame []byte) error {
	if t.conn == nil {
		return ErrNoUDPConn
	}
	if len(frame) > MaxDatagram {
		return ErrFrameTooLarge
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	t.mu.RLock()
	addr, ok := t.eps[peer]
	t.mu.RUnlock()
	if !ok {
		return ErrNoEndpoint
	}
	if !addr.IsValid() || addr.Port() == 0 {
		return ErrInvalidAddress
	}

	n, err := t.conn.WriteToUDPAddrPort(frame, addr)
	if err != nil {
		return err
	}
	if n != len(frame) {
		return io.ErrShortWrite
	}
	return nil
}
