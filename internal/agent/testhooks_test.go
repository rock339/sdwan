package agent

import (
	"net"
	"net/netip"
)

// SetPeerAddr 更新静态对端 UDP 地址（测试互通使用）。
func (a *agentImpl) SetPeerAddr(addr netip.AddrPort) {
	a.cfg.Peer.Addr = addr
	a.tr.SetEndpoint(a.cfg.Peer.Key, addr)

	a.mu.Lock()
	if route := a.peers[a.cfg.Peer.Key]; route != nil {
		route.endpoints = []netip.AddrPort{addr}
	}
	a.mu.Unlock()
}

// LocalAddr 返回本端 UDP 实际监听地址（Listen 为 :0 时用于互通）。
func (a *agentImpl) LocalAddr() netip.AddrPort {
	return a.conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

// relayUp 报告是否有任意中继连接可用（诊断用）。
func (a *agentImpl) relayUp() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, pool := range a.pools {
		for _, link := range pool.links {
			if link.up.Load() {
				return true
			}
		}
	}
	return false
}
