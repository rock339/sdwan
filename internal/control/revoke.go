package control

import (
	"context"
	"encoding/json"
	"net/netip"
	"time"

	"github.com/coder/websocket"

	"sdwan/internal/netmap"
	"sdwan/internal/proto"
	"sdwan/internal/store"
)

// revocationSweepInterval 是吊销巡检周期：吊销应在数秒内生效（T2.3）。
const revocationSweepInterval = time.Second

// resolveNetwork 先按数字 ID、再按名称解析网络。
func (s *server) resolveNetwork(ctx context.Context, req authRequest) (store.Network, error) {
	if req.NetID != 0 {
		n, err := s.deps.Store.Network(ctx, req.NetID)
		if err != nil {
			return store.Network{}, wrapUnknownNetwork(err)
		}
		return n, nil
	}
	if req.NetName == "" {
		return store.Network{}, ErrUnknownNetwork
	}
	n, err := s.deps.Store.NetworkByName(ctx, req.NetName)
	if err != nil {
		return store.Network{}, wrapUnknownNetwork(err)
	}
	return n, nil
}

// isRevoked 查询节点是否已被吊销；存储不支持吊销时一律视为未吊销。
func (s *server) isRevoked(ctx context.Context, netID uint32, key proto.NodeKey) bool {
	revoked, err := s.revokedNodes(ctx, netID)
	if err != nil {
		return false
	}
	for _, k := range revoked {
		if k == key {
			return true
		}
	}
	return false
}

func (s *server) revokedNodes(ctx context.Context, netID uint32) ([]proto.NodeKey, error) {
	r, ok := s.deps.Store.(store.Revoker)
	if !ok {
		return nil, nil
	}
	return r.Revoked(ctx, netID)
}

// ensureNet 返回网络状态；首次创建时从存储回填成员（重启后仍能看到离线成员）。
func (s *server) ensureNet(ctx context.Context, netID uint32) *netState {
	s.mu.Lock()
	if ns, ok := s.nets[netID]; ok {
		s.mu.Unlock()
		return ns
	}
	ns := &netState{id: netID, members: make(map[proto.NodeKey]*member)}
	s.nets[netID] = ns
	s.mu.Unlock()

	devices, err := s.deps.Store.Devices(ctx, netID)
	if err != nil {
		return ns
	}
	revoked, _ := s.revokedNodes(ctx, netID)
	skip := make(map[proto.NodeKey]struct{}, len(revoked))
	for _, k := range revoked {
		skip[k] = struct{}{}
	}

	s.mu.Lock()
	for _, d := range devices {
		if _, bad := skip[d.Key]; bad {
			continue
		}
		if _, exists := ns.members[d.Key]; exists {
			continue
		}
		ns.members[d.Key] = &member{key: d.Key, addrs: addrsOf(d), conns: make(map[*peerConn]struct{})}
	}
	s.mu.Unlock()
	return ns
}

// revocationSweep 周期性巡检吊销状态，把已吊销成员从视图移除并断开其连接。
func (s *server) revocationSweep(ctx context.Context) {
	if _, ok := s.deps.Store.(store.Revoker); !ok {
		return
	}

	ticker := time.NewTicker(revocationSweepInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.mu.Lock()
			ids := make([]uint32, 0, len(s.nets))
			for id := range s.nets {
				ids = append(ids, id)
			}
			s.mu.Unlock()

			for _, id := range ids {
				revoked, err := s.revokedNodes(ctx, id)
				if err != nil || len(revoked) == 0 {
					continue
				}
				s.enforceRevocations(id, revoked)
			}
		}
	}
}

// enforceRevocations 删除已吊销成员，向剩余连接推一条带 Removed 的增量视图，
// 并关闭被吊销节点的连接（令牌随之停发）。
func (s *server) enforceRevocations(netID uint32, revoked []proto.NodeKey) {
	var (
		removed []proto.NodeKey
		closing []*peerConn
	)

	s.mu.Lock()
	ns := s.nets[netID]
	if ns == nil {
		s.mu.Unlock()
		return
	}
	for _, k := range revoked {
		m := ns.members[k]
		if m == nil {
			continue
		}
		for pc := range m.conns {
			closing = append(closing, pc)
		}
		delete(ns.members, k)
		removed = append(removed, k)
	}
	if len(removed) == 0 {
		s.mu.Unlock()
		return
	}

	base := ns.version
	ns.version++

	type delivery struct {
		pc  *peerConn
		raw []byte
	}
	var out []delivery
	body, err := encodeUpdate(netmap.Update{
		Base:    base,
		Map:     netmap.Map{Version: ns.version},
		Removed: removed,
	})
	if err == nil {
		for _, mem := range ns.members {
			for pc := range mem.conns {
				out = append(out, delivery{pc: pc, raw: body})
			}
		}
	}
	s.mu.Unlock()

	for _, d := range out {
		go func(pc *peerConn, raw []byte) {
			_ = pc.send(context.Background(), Frame{Type: FrameNetmap, Payload: raw})
		}(d.pc, d.raw)
	}
	for _, pc := range closing {
		_ = pc.ws.Close(websocket.StatusPolicyViolation, "node revoked")
	}
}

// addrsOf 把设备记录转成 netmap 使用的 /32、/128 前缀。
func addrsOf(d store.Device) []netip.Prefix {
	var out []netip.Prefix
	if d.Addr4 != "" {
		if p, err := netip.ParsePrefix(d.Addr4 + "/32"); err == nil {
			out = append(out, p)
		}
	}
	if d.Addr6 != "" {
		if p, err := netip.ParsePrefix(d.Addr6 + "/128"); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func wrapUnknownNetwork(err error) error {
	return &networkError{err: err}
}

// networkError 让 ErrUnknownNetwork 可用 errors.Is 匹配，同时保留底层原因。
type networkError struct{ err error }

func (e *networkError) Error() string { return ErrUnknownNetwork.Error() + ": " + e.err.Error() }
func (e *networkError) Unwrap() error { return ErrUnknownNetwork }

// tokenRotation 周期性重签并推送中继令牌（半衰期节奏），实现令牌轮换。
func (s *server) tokenRotation(ctx context.Context) {
	if s.deps.Signer == nil {
		return
	}
	ticker := time.NewTicker(relayTokenTTL / 2)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.pushRelayTokens(ctx)
		}
	}
}

func (s *server) pushRelayTokens(ctx context.Context) {
	s.mu.Lock()
	var conns []*peerConn
	for _, ns := range s.nets {
		for _, m := range ns.members {
			for pc := range m.conns {
				conns = append(conns, pc)
			}
		}
	}
	s.mu.Unlock()

	exp := time.Now().Add(relayTokenTTL)
	for _, pc := range conns {
		tok, err := s.deps.Signer.Sign(pc.key, pc.netID, exp)
		if err != nil {
			continue
		}
		body, err := json.Marshal(relayTokenBody{Token: tok, Expires: exp.Unix()})
		if err != nil {
			continue
		}
		go func(pc *peerConn, body []byte) {
			_ = pc.send(context.Background(), Frame{Type: FrameRelayToken, Payload: body})
		}(pc, body)
	}
}
