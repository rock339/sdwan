package path

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"

	"sdwan/internal/proto"
)

func newUDPConn(t *testing.T) *net.UDPConn {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func addrOf(conn *net.UDPConn) netip.AddrPort {
	return conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

func testNodeKey(b byte) proto.NodeKey {
	var k proto.NodeKey
	k[0] = b
	return k
}

func TestUDPTransportSend(t *testing.T) {
	connA, connB := newUDPConn(t), newUDPConn(t)
	peer := testNodeKey(1)

	tr := NewUDPTransport(connA)
	tr.SetEndpoint(peer, addrOf(connB))

	if got, ok := tr.Endpoint(peer); !ok || got != addrOf(connB) {
		t.Fatalf("Endpoint = %v, %v", got, ok)
	}

	ctx := context.Background()
	if err := tr.Send(ctx, peer, []byte("hello")); err != nil {
		t.Fatalf("Send: %v", err)
	}

	buf := make([]byte, MaxDatagram)
	_ = connB.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := connB.ReadFromUDPAddrPort(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(buf[:n]) != "hello" {
		t.Fatalf("收到 %q", buf[:n])
	}
}

func TestUDPTransportErrors(t *testing.T) {
	conn := newUDPConn(t)
	ctx := context.Background()

	if err := NewUDPTransport(nil).Send(ctx, testNodeKey(1), []byte("x")); !errors.Is(err, ErrNoUDPConn) {
		t.Fatalf("nil conn err = %v", err)
	}

	tr := NewUDPTransport(conn)
	if err := tr.Send(ctx, testNodeKey(2), []byte("x")); !errors.Is(err, ErrNoEndpoint) {
		t.Fatalf("缺少端点 err = %v", err)
	}

	tr.SetEndpoint(testNodeKey(2), addrOf(conn))
	if err := tr.Send(ctx, testNodeKey(2), make([]byte, MaxDatagram+1)); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("超长帧 err = %v", err)
	}

	tr.SetEndpoint(testNodeKey(2), netip.AddrPort{})
	if _, ok := tr.Endpoint(testNodeKey(2)); ok {
		t.Fatal("零值端点应被删除")
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	tr.SetEndpoint(testNodeKey(2), addrOf(conn))
	if err := tr.Send(canceled, testNodeKey(2), []byte("x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消 ctx err = %v", err)
	}
}
