package agent

import (
	"context"
	"time"

	"sdwan/internal/path"
	"sdwan/internal/proto"
)

// 中继保活与重连参数（终稿 §1.4：PING 15s）。
var (
	relayPingInterval   = 15 * time.Second
	relayReconnectDelay = time.Second
)

// switchTransport 按当前选路结果在直连 UDP 与中继之间切换发送通道。
type switchTransport struct{ a *agentImpl }

func (t switchTransport) Send(ctx context.Context, peer proto.NodeKey, frame []byte) error {
	if t.a.shouldUseRelay() {
		return t.a.relay.Send(ctx, peer, frame)
	}
	return t.a.tr.Send(ctx, peer, frame)
}

func (a *agentImpl) switchTransport() switchTransport { return switchTransport{a: a} }

// shouldUseRelay 判定当前是否走中继：
// 中继已连通，且没有生效的直连路径（握手也走中继，保证"先通再优化"）。
func (a *agentImpl) shouldUseRelay() bool {
	if a.relay == nil || !a.relayUp.Load() {
		return false
	}
	active, ok := a.paths.Active(a.cfg.Peer.Key)
	return !ok || active.Kind != path.KindDirect
}

// relayLoop 维持中继连接：连上后声明归属区域、维持心跳、收隧道帧并参与选路。
func (a *agentImpl) relayLoop(ctx context.Context) error {
	for {
		if err := a.relay.Connect(ctx); err != nil {
			a.relayUp.Store(false)
			a.reportRelay(false, 0)
			if !a.sleep(ctx, relayReconnectDelay) {
				return ctx.Err()
			}
			continue
		}

		a.relayUp.Store(true)
		a.reportRelay(true, 0)
		if a.relayHR != nil {
			_ = a.relayHR.SendHome(ctx, a.cfg.Relay.Region)
		}

		errCh := make(chan error, 2)
		go func() { errCh <- a.relayRecvLoop(ctx) }()
		go func() { errCh <- a.relayPingLoop(ctx) }()

		select {
		case <-ctx.Done():
			_ = a.relay.Close()
			return ctx.Err()
		case <-errCh:
			_ = a.relay.Close()
			a.relayUp.Store(false)
			a.reportRelay(false, 0)
			if !a.sleep(ctx, relayReconnectDelay) {
				return ctx.Err()
			}
		}
	}
}

// relayRecvLoop 处理经中继到达的隧道帧：会话层解密后写入 TUN，握手回包原路返回。
func (a *agentImpl) relayRecvLoop(ctx context.Context) error {
	for {
		from, frame, err := a.relay.Recv(ctx)
		if err != nil {
			return err
		}
		reply, err := a.tunnel.Handle(ctx, from, frame)
		if err != nil {
			continue
		}
		if reply != nil {
			_ = a.relay.Send(ctx, from, reply)
		}
	}
}

// relayPingLoop 采样中继 RTT 并保活，结果直接喂给选路层。
func (a *agentImpl) relayPingLoop(ctx context.Context) error {
	if a.relayHR == nil {
		<-ctx.Done()
		return ctx.Err()
	}

	ticker := time.NewTicker(relayPingInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			start := time.Now()
			if err := a.relayHR.Ping(ctx); err != nil {
				return err
			}
			a.reportRelay(true, time.Since(start))
		}
	}
}

// reportRelay 把中继健康状态同步给选路层（可选能力，无实现时忽略）。
func (a *agentImpl) reportRelay(ok bool, rtt time.Duration) {
	reporter, isReporter := a.paths.(path.RelayReporter)
	if !isReporter {
		return
	}
	reporter.SetRelayHealth(a.cfg.Peer.Key, path.KindRegionRelay, ok, rtt)
}

func (a *agentImpl) sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
