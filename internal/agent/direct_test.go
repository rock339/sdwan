package agent

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"golang.org/x/crypto/curve25519"

	"sdwan/internal/path"
	"sdwan/internal/proto"
	"sdwan/internal/tunnel"
)

// 本测试用真实 UDP socket 走通"两节点直连"：握手经 UDP 完成，业务数据双向可达。
// TUN 接入（T1.6）不在本测试范围。

func nodeKeypair(t *testing.T, seed byte) (priv, pub proto.NodeKey) {
	t.Helper()
	for i := range priv {
		priv[i] = seed + byte(i)
	}
	raw, err := curve25519.X25519(priv[:], curve25519.Basepoint)
	if err != nil {
		t.Fatalf("derive pub: %v", err)
	}
	copy(pub[:], raw)
	return priv, pub
}

func listenUDP(t *testing.T) *net.UDPConn {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	return conn
}

func localAddr(conn *net.UDPConn) netip.AddrPort {
	return conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

// pump 模拟 agent 的收包循环：读一帧交给会话层，需要回发的握手帧经 Transport 写回。
func pump(conn *net.UDPConn, m tunnel.Manager, tr *path.UDPTransport, peer proto.NodeKey) {
	go func() {
		buf := make([]byte, path.MaxDatagram)
		for {
			n, _, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			frame := append([]byte(nil), buf[:n]...)
			reply, err := m.Handle(context.Background(), peer, frame)
			if err != nil {
				continue
			}
			if reply != nil {
				_ = tr.Send(context.Background(), peer, reply)
			}
		}
	}()
}

func TestDirectSessionOverUDP(t *testing.T) {
	privA, pubA := nodeKeypair(t, 61)
	privB, pubB := nodeKeypair(t, 97)

	connA, connB := listenUDP(t), listenUDP(t)
	trA, trB := path.NewUDPTransport(connA), path.NewUDPTransport(connB)
	trA.SetEndpoint(pubB, localAddr(connB))
	trB.SetEndpoint(pubA, localAddr(connA))

	gotA := make(chan string, 4)
	gotB := make(chan string, 4)

	mA := tunnel.NewManagerWithTransport(tunnel.NewHandshaker(privA), trA, func(_ proto.NodeKey, p []byte) error {
		gotA <- string(p)
		return nil
	})
	mB := tunnel.NewManagerWithTransport(tunnel.NewHandshaker(privB), trB, func(_ proto.NodeKey, p []byte) error {
		gotB <- string(p)
		return nil
	})
	t.Cleanup(func() {
		_ = mA.Close()
		_ = mB.Close()
		_ = connA.Close()
		_ = connB.Close()
	})

	pump(connA, mA, trA, pubB)
	pump(connB, mB, trB, pubA)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	s, err := mA.Ensure(ctx, pubB)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if _, ok := mB.Session(pubA); !ok {
		t.Fatal("对端未登记会话")
	}

	wire, err := s.Seal(pubB, []byte("ping"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if err := trA.Send(ctx, pubB, wire); err != nil {
		t.Fatalf("Send: %v", err)
	}
	select {
	case got := <-gotB:
		if got != "ping" {
			t.Fatalf("B 收到 %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("B 未收到直连数据")
	}

	sB, ok := mB.Session(pubA)
	if !ok {
		t.Fatal("B 缺少会话")
	}
	back, err := sB.Seal(pubA, []byte("pong"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if err := trB.Send(ctx, pubA, back); err != nil {
		t.Fatalf("Send: %v", err)
	}
	select {
	case got := <-gotA:
		if got != "pong" {
			t.Fatalf("A 收到 %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("A 未收到直连数据")
	}
}
