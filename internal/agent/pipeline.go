package agent

import (
	"context"
	"net/netip"

	"sdwan/internal/acl"
	"sdwan/internal/path"
	"sdwan/internal/platform"
	"sdwan/internal/proto"
	"sdwan/internal/tunnel"
)

// tunLoop 把 TUN 读到的内层包按目的虚拟 IP 找到对端，加密后发出。
// 握手未完成时 Ensure 会阻塞（上限 10s），期间该包被丢弃。
func (a *agentImpl) tunLoop(ctx context.Context) error {
	tun := a.tunDevice()
	if tun == nil {
		return ErrNotReady
	}
	buf := make([]byte, a.mtu+128)
	// 复用加密输出缓冲：单协程独占，写出后即可复用（UDP/TCP 写都是同步拷贝）。
	wireBuf := make([]byte, 0, a.mtu+tunnel.Overhead+64)

	for {
		n, err := tun.ReadPacket(ctx, buf)
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}

		if a.aclOn.Load() && !a.aclEng.Allow(acl.Egress, buf[:n]) {
			continue
		}

		peer, ok := a.routePacket(buf[:n])
		if !ok {
			continue
		}

		sess, err := a.tnl.Ensure(ctx, peer)
		if err != nil {
			continue
		}
		wire, err := sess.SealInto(wireBuf[:0], peer, buf[:n])
		if err != nil {
			continue
		}
		wireBuf = wire[:0]
		if err := a.sendFrame(ctx, peer, wire); err != nil {
			continue
		}
	}
}

// routePacket 按内层目的地址查 netmap；查不到时退回静态单 peer。
func (a *agentImpl) routePacket(pkt []byte) (proto.NodeKey, bool) {
	if dst, ok := packetDst(pkt); ok {
		if peer, found := a.peerByIP(dst); found {
			return peer, true
		}
	}
	if a.cfg.Peer != nil {
		return a.cfg.Peer.Key, true
	}
	return proto.NodeKey{}, false
}

// packetDst 解析 IPv4/IPv6 目的地址；非单播或过短的包返回 false。
func packetDst(pkt []byte) (netip.Addr, bool) {
	if len(pkt) < 20 {
		return netip.Addr{}, false
	}
	switch pkt[0] >> 4 {
	case 4:
		var raw [4]byte
		copy(raw[:], pkt[16:20])
		return netip.AddrFrom4(raw), true
	case 6:
		if len(pkt) < 40 {
			return netip.Addr{}, false
		}
		var raw [16]byte
		copy(raw[:], pkt[24:40])
		return netip.AddrFrom16(raw), true
	}
	return netip.Addr{}, false
}

// udpLoop 处理入站数据：探测帧交探测器，其余交会话层，回包写回来源地址。
func (a *agentImpl) udpLoop(ctx context.Context) error {
	buf := make([]byte, path.MaxDatagram)

	for {
		n, addr, err := a.conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			return err
		}
		if n < tunnel.HeaderLen {
			continue
		}
		frame := buf[:n]

		ftype, err := tunnel.PeekType(frame)
		if err != nil {
			continue
		}

		peer, known := a.attribute(frame, ftype, addr)
		if !known {
			if a.cfg.Peer == nil {
				continue // netmap 模式下无法归属来源，直接丢弃
			}
			peer = a.cfg.Peer.Key
		}

		if ftype == tunnel.FrameProbe || ftype == tunnel.FrameProbeReply {
			reply, err := a.probe.Handle(ctx, peer, frame, addr)
			if err != nil {
				continue
			}
			if reply != nil {
				_, _ = a.conn.WriteToUDPAddrPort(reply, addr)
			}
			// 探测帧同样经过 AEAD 认证，成功后即可反学来源地址。
			a.learnEndpoint(peer, addr)
			continue
		}

		reply, err := a.tnl.Handle(ctx, peer, frame)
		if err != nil {
			continue
		}
		if reply != nil {
			_, _ = a.conn.WriteToUDPAddrPort(reply, addr)
		}
		// 只有认证通过的帧才反学源地址：NAT 重绑定后回程立刻可用。
		a.learnEndpoint(peer, addr)
	}
}

// attribute 判断一帧属于哪个对端：
//  1. 源地址在 netmap 候选表里（快路径，O(1)）；
//  2. 否则用外层头 key_id 反查（key_id 只有通信双方知道，且后续 AEAD 会再认证）；
//  3. 探测帧没有 key_id，退化为"与该源 IP 相同且唯一"的对端（NAT 端口重绑定的常见情形）。
func (a *agentImpl) attribute(frame []byte, ftype tunnel.FrameType, addr netip.AddrPort) (proto.NodeKey, bool) {
	if peer, ok := a.peerByEndpoint(addr); ok {
		return peer, true
	}

	if f, err := tunnel.ParseHeader(frame); err == nil && f.KeyID != 0 {
		if peer, ok := a.tnl.PeerForKeyID(f.KeyID); ok {
			return peer, true
		}
	}

	if ftype == tunnel.FrameProbe || ftype == tunnel.FrameProbeReply {
		return a.peerBySourceIP(addr.Addr())
	}
	return proto.NodeKey{}, false
}

// peerBySourceIP 在"源 IP 与某个对端候选相同"且唯一时返回该对端。
// 用于没有 key_id 的探测帧：NAT 重绑定通常保留公网 IP、只换端口。
func (a *agentImpl) peerBySourceIP(addr netip.Addr) (proto.NodeKey, bool) {
	if !addr.IsValid() {
		return proto.NodeKey{}, false
	}

	a.mu.RLock()
	defer a.mu.RUnlock()

	var found proto.NodeKey
	matched := false
	for key, route := range a.peers {
		for _, ep := range route.endpoints {
			if ep.Addr() != addr {
				continue
			}
			if matched && found != key {
				return proto.NodeKey{}, false // 多个对端同 IP，无法判定
			}
			found, matched = key, true
			break
		}
	}
	return found, matched
}

// deliver 把解密后的内层包写入 TUN。
func (a *agentImpl) deliver(_ proto.NodeKey, payload []byte) error {
	if a.aclOn.Load() && !a.aclEng.Allow(acl.Ingress, payload) {
		return nil
	}
	tun := a.tunDevice()
	if tun == nil {
		return ErrNotReady
	}
	return tun.WritePacket(context.Background(), payload)
}

func (a *agentImpl) tunDevice() platform.TunDevice {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.tun
}
