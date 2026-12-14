package agent

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"

	"sdwan/internal/path"
	"sdwan/internal/proto"
	"sdwan/internal/tunnel"
)

// pumpProbe 模拟 agent 的收包分发：探测帧交给 Prober，回包写回源地址。
func pumpProbe(conn *net.UDPConn, p *Prober, peer proto.NodeKey) {
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			reply, err := p.Handle(context.Background(), peer, append([]byte(nil), buf[:n]...), addr)
			if err != nil || reply == nil {
				continue
			}
			_, _ = conn.WriteToUDPAddrPort(reply, addr)
		}
	}()
}

func endpointOf(conn *net.UDPConn) proto.Endpoint {
	ap := localAddr(conn)
	family := proto.FamilyV4
	if ap.Addr().Is6() {
		family = proto.FamilyV6
	}
	return proto.Endpoint{Family: family, Addr: ap.Addr(), Port: ap.Port(), Kind: proto.EndpointHost}
}

func TestProberLoopback(t *testing.T) {
	privA, pubA := nodeKeypair(t, 101)
	privB, pubB := nodeKeypair(t, 103)

	connA, connB := listenUDP(t), listenUDP(t)
	t.Cleanup(func() {
		_ = connA.Close()
		_ = connB.Close()
	})

	pA, err := NewProber(connA, privA)
	if err != nil {
		t.Fatalf("NewProber: %v", err)
	}
	pB, err := NewProber(connB, privB)
	if err != nil {
		t.Fatalf("NewProber: %v", err)
	}
	t.Cleanup(func() { _ = pA.Close(); _ = pB.Close() })

	pumpProbe(connA, pA, pubB)
	pumpProbe(connB, pB, pubA)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	res, err := pA.Probe(ctx, path.Candidate{Peer: pubB, Endpoint: endpointOf(connB)})
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if !res.OK {
		t.Fatal("探测未成功")
	}
	if res.RTT <= 0 {
		t.Fatalf("RTT = %v", res.RTT)
	}

	want := localAddr(connA)
	if res.Observed.Addr != want.Addr() || res.Observed.Port != want.Port() {
		t.Fatalf("观测源 = %v, want %v", res.Observed.Addr.String(), want)
	}
}

func TestProbeTimeoutCountsAsLoss(t *testing.T) {
	old := probeTimeout
	probeTimeout = 50 * time.Millisecond
	t.Cleanup(func() { probeTimeout = old })

	priv, _ := nodeKeypair(t, 107)
	conn := listenUDP(t)
	t.Cleanup(func() { _ = conn.Close() })

	p, err := NewProber(conn, priv)
	if err != nil {
		t.Fatalf("NewProber: %v", err)
	}

	// 指向一个没有监听者的地址。
	dead := listenUDP(t)
	deadAddr := localAddr(dead)
	_ = dead.Close()

	res, err := p.Probe(context.Background(), path.Candidate{
		Peer:     proto.NodeKey{9},
		Endpoint: proto.Endpoint{Family: proto.FamilyV4, Addr: deadAddr.Addr(), Port: deadAddr.Port()},
	})
	if err != nil {
		t.Fatalf("超时不应返回硬错误: %v", err)
	}
	if res.OK {
		t.Fatal("无应答时应标记失败")
	}
}

func TestProbeRejectsBadCandidate(t *testing.T) {
	priv, _ := nodeKeypair(t, 109)
	conn := listenUDP(t)
	t.Cleanup(func() { _ = conn.Close() })

	p, err := NewProber(conn, priv)
	if err != nil {
		t.Fatalf("NewProber: %v", err)
	}
	if _, err := p.Probe(context.Background(), path.Candidate{}); !errors.Is(err, ErrProbeBadCandidate) {
		t.Fatalf("err = %v, want ErrProbeBadCandidate", err)
	}
}

func TestProberHandleIgnoresNonProbe(t *testing.T) {
	priv, _ := nodeKeypair(t, 113)
	conn := listenUDP(t)
	t.Cleanup(func() { _ = conn.Close() })

	p, err := NewProber(conn, priv)
	if err != nil {
		t.Fatalf("NewProber: %v", err)
	}

	wire, err := tunnel.MarshalFrame(tunnel.Frame{Type: tunnel.FrameData, KeyID: 1, Payload: []byte("x")})
	if err != nil {
		t.Fatalf("build frame: %v", err)
	}
	reply, err := p.Handle(context.Background(), proto.NodeKey{1}, wire, netip.AddrPort{})
	if err != nil || reply != nil {
		t.Fatalf("非探测帧应被忽略: reply=%v err=%v", reply, err)
	}
}
