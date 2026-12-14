package agent

import (
	"context"

	"sdwan/internal/path"
	"sdwan/internal/platform"
	"sdwan/internal/proto"
	"sdwan/internal/tunnel"
)

// peerInfo 把单 peer 配置转成 netmap 视图，供选路层维护候选。
func (a *agentImpl) peerInfo() proto.Peer {
	family := proto.FamilyV4
	if a.cfg.Peer.Addr.Addr().Is6() {
		family = proto.FamilyV6
	}
	region := uint32(0)
	if a.cfg.Relay != nil {
		region = a.cfg.Relay.Region
	}
	return proto.Peer{
		Key:         proto.NodeKey(a.cfg.Peer.Key),
		RelayRegion: region,
		Endpoints: []proto.Endpoint{{
			Family: family,
			Addr:   a.cfg.Peer.Addr.Addr(),
			Port:   a.cfg.Peer.Addr.Port(),
			Kind:   proto.EndpointHost,
		}},
		Online: true,
	}
}

// tunLoop 把 TUN 读到的内层包加密后发往对端。
// 握手未完成时 Ensure 会阻塞（上限 10s），期间该包被丢弃。
func (a *agentImpl) tunLoop(ctx context.Context) error {
	tun := a.tunDevice()
	if tun == nil {
		return ErrNotReady
	}
	buf := make([]byte, a.mtu+128)

	for {
		n, err := tun.ReadPacket(ctx, buf)
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}

		sess, err := a.tunnel.Ensure(ctx, a.cfg.Peer.Key)
		if err != nil {
			continue
		}
		wire, err := sess.Seal(a.cfg.Peer.Key, buf[:n])
		if err != nil {
			continue
		}
		if err := a.switchTransport().Send(ctx, a.cfg.Peer.Key, wire); err != nil {
			continue
		}
	}
}

// udpLoop 处理入站数据：先交给探测器（PROBE/PROBE_REPLY），再交给会话层。
// 回包直接写回来源地址；frame 不保留过调用边界，处理是同步的。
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

		// 先按类型分派：探测帧不进会话层，避免每包多一次完整解析。
		ftype, err := tunnel.PeekType(frame)
		if err != nil {
			continue
		}
		if ftype == tunnel.FrameProbe || ftype == tunnel.FrameProbeReply {
			reply, err := a.probe.Handle(ctx, a.cfg.Peer.Key, frame, addr)
			if err == nil && reply != nil {
				_, _ = a.conn.WriteToUDPAddrPort(reply, addr)
			}
			continue
		}

		reply, err := a.tunnel.Handle(ctx, a.cfg.Peer.Key, frame)
		if err != nil {
			continue
		}
		if reply != nil {
			_, _ = a.conn.WriteToUDPAddrPort(reply, addr)
		}
	}
}

// deliver 把解密后的内层包写入 TUN。
func (a *agentImpl) deliver(_ proto.NodeKey, payload []byte) error {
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
