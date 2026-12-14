package path

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"sdwan/internal/proto"
)

type fakeProber struct{}

func (fakeProber) Probe(context.Context, Candidate) (Result, error) { return Result{OK: true}, nil }

func newTestManager(t *testing.T, endpoints ...proto.Endpoint) (*manager, proto.NodeKey) {
	t.Helper()
	peer := proto.NodeKey{0x01}
	m := NewManager(fakeProber{}, NewSelector(), nil).(*manager)
	if err := m.UpdatePeer(context.Background(), proto.Peer{Key: peer, Endpoints: endpoints}); err != nil {
		t.Fatalf("UpdatePeer: %v", err)
	}
	return m, peer
}

// drainEvents 清空已有事件，避免初始激活事件干扰断言。
func drainEvents(m *manager) {
	for {
		select {
		case <-m.Subscribe():
		default:
			return
		}
	}
}

func stateOf(m *manager, peer proto.NodeKey, e proto.Endpoint) *pathState {
	return m.peers[peer].paths[pathKey{kind: KindDirect, addr: e.Addr, port: e.Port}]
}

// fastThresholds 关闭驻留与频率限制，便于在测试中驱动状态机。
func fastThresholds(t *testing.T) {
	t.Helper()
	oldDwell, oldRate, oldStreak := minDwell, switchRateWindow, switchBetterStreak
	minDwell, switchRateWindow = 0, 0
	switchBetterStreak = 3
	t.Cleanup(func() { minDwell, switchRateWindow, switchBetterStreak = oldDwell, oldRate, oldStreak })
}

func TestManagerActivatesFirstValidPath(t *testing.T) {
	a := ep(proto.FamilyV4, "10.0.0.1", 1000)
	m, peer := newTestManager(t, a)
	st := stateOf(m, peer, a)

	for i := 0; i < probeValidStreak; i++ {
		m.applyResult(peer, st, Result{OK: true, RTT: 10 * time.Millisecond}, nil)
	}

	if st.path.State != StateActive {
		t.Fatalf("状态 = %v, want ACTIVE", st.path.State)
	}
	if _, ok := m.Active(peer); !ok {
		t.Fatal("Active 应返回路径")
	}
	if st.path.Loss != 0 || st.path.Score != 79 {
		t.Fatalf("loss/score = %v/%d", st.path.Loss, st.path.Score)
	}
}

func TestManagerDegradesAndSwitches(t *testing.T) {
	fastThresholds(t)
	a := ep(proto.FamilyV4, "10.0.0.1", 1000)
	b := ep(proto.FamilyV4, "10.0.0.2", 1000)
	m, peer := newTestManager(t, a, b)

	stA, stB := stateOf(m, peer, a), stateOf(m, peer, b)
	for i := 0; i < probeValidStreak; i++ {
		m.applyResult(peer, stA, Result{OK: true, RTT: 10 * time.Millisecond}, nil)
	}
	for i := 0; i < probeValidStreak; i++ {
		m.applyResult(peer, stB, Result{OK: true, RTT: 20 * time.Millisecond}, nil)
	}
	if m.peers[peer].active != stA {
		t.Fatal("应先激活 A")
	}
	drainEvents(m)

	for i := 0; i < degradeFailStreak; i++ {
		m.applyResult(peer, stA, Result{OK: false}, nil)
	}
	if stA.path.State != StateDegraded {
		t.Fatalf("A 状态 = %v, want DEGRADED", stA.path.State)
	}
	if m.peers[peer].active != stB {
		t.Fatal("硬降级后应切到 B")
	}

	select {
	case ev := <-m.Subscribe():
		if ev.Reason != "active path degraded" {
			t.Fatalf("事件原因 = %q", ev.Reason)
		}
		if ev.From.Endpoint.Addr != a.Addr || ev.To.Endpoint.Addr != b.Addr {
			t.Fatalf("事件方向错误: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("未收到切换事件")
	}
}

func TestManagerConservativeUpgrade(t *testing.T) {
	fastThresholds(t)
	v4 := ep(proto.FamilyV4, "10.0.0.1", 1000)
	v6 := ep(proto.FamilyV6, "fd00::1", 1000)
	m, peer := newTestManager(t, v4, v6)

	stV4, stV6 := stateOf(m, peer, v4), stateOf(m, peer, v6)
	for i := 0; i < probeValidStreak; i++ {
		m.applyResult(peer, stV4, Result{OK: true, RTT: 10 * time.Millisecond}, nil)
	}
	if m.peers[peer].active != stV4 {
		t.Fatal("应先激活 v4")
	}

	// v6 需要连续 3 次"更优"才升级；第 3 次才 Valid，因此总共 5 次。
	for i := 0; i < probeValidStreak+switchBetterStreak-1; i++ {
		m.applyResult(peer, stV6, Result{OK: true, RTT: 5 * time.Millisecond}, nil)
	}
	if m.peers[peer].active != stV6 {
		t.Fatal("v6 分数高 20 且连续更优，应升级")
	}
	if stV4.path.State != StateValid {
		t.Fatalf("旧路径应降为 VALID，实际 %v", stV4.path.State)
	}
}

func TestManagerRejectsSmallScoreGap(t *testing.T) {
	fastThresholds(t)
	a := ep(proto.FamilyV4, "10.0.0.1", 1000)
	b := ep(proto.FamilyV4, "10.0.0.2", 1000)
	m, peer := newTestManager(t, a, b)

	stA, stB := stateOf(m, peer, a), stateOf(m, peer, b)
	for i := 0; i < probeValidStreak; i++ {
		m.applyResult(peer, stA, Result{OK: true, RTT: 50 * time.Millisecond}, nil)
	}
	for i := 0; i < probeValidStreak+5; i++ {
		m.applyResult(peer, stB, Result{OK: true, RTT: 45 * time.Millisecond}, nil)
	}
	if m.peers[peer].active != stA {
		t.Fatal("分差不足 15 不应升级")
	}
}

func TestManagerMinDwellBlocksUpgrade(t *testing.T) {
	oldDwell := minDwell
	minDwell = time.Hour
	switchRateWindow = 0
	t.Cleanup(func() { minDwell = oldDwell })

	v4 := ep(proto.FamilyV4, "10.0.0.1", 1000)
	v6 := ep(proto.FamilyV6, "fd00::1", 1000)
	m, peer := newTestManager(t, v4, v6)
	stV4, stV6 := stateOf(m, peer, v4), stateOf(m, peer, v6)

	for i := 0; i < probeValidStreak; i++ {
		m.applyResult(peer, stV4, Result{OK: true, RTT: 10 * time.Millisecond}, nil)
	}
	for i := 0; i < probeValidStreak+switchBetterStreak+3; i++ {
		m.applyResult(peer, stV6, Result{OK: true, RTT: 5 * time.Millisecond}, nil)
	}
	if m.peers[peer].active != stV4 {
		t.Fatal("驻留期未满不应升级")
	}
}

func TestManagerTracksLossAndProbeSchedule(t *testing.T) {
	a := ep(proto.FamilyV4, "10.0.0.1", 1000)
	m, peer := newTestManager(t, a)
	st := stateOf(m, peer, a)

	m.applyResult(peer, st, Result{OK: true}, nil)
	m.applyResult(peer, st, Result{OK: false}, nil)
	if st.path.Loss != 0.5 {
		t.Fatalf("loss = %v, want 0.5", st.path.Loss)
	}

	// 前 3 次用初始爆发间隔。
	if got := probeInterval(st, false); got != probeBurstInterval {
		t.Fatalf("初始间隔 = %v", got)
	}
	st.probes = probeConvergeAfter
	if got := probeInterval(st, false); got != probeConvergeInt {
		t.Fatalf("收敛间隔 = %v", got)
	}
	st.probes = probeLongAfter
	if got := probeInterval(st, false); got != probeLongInt {
		t.Fatalf("长尾间隔 = %v", got)
	}
	st.probes = probeStableAfter
	if got := probeInterval(st, true); got != probeStableActive {
		t.Fatalf("活跃稳定间隔 = %v", got)
	}
	if got := probeInterval(st, false); got != probeStableBackup {
		t.Fatalf("备份稳定间隔 = %v", got)
	}
}

func TestManagerUpdatePeerDropsStaleCandidates(t *testing.T) {
	a := ep(proto.FamilyV4, "10.0.0.1", 1000)
	b := ep(proto.FamilyV4, "10.0.0.2", 1000)
	m, peer := newTestManager(t, a, b)

	if got := len(m.Paths(peer)); got != 2 {
		t.Fatalf("初始路径数 = %d", got)
	}
	if err := m.UpdatePeer(context.Background(), proto.Peer{Key: peer, Endpoints: []proto.Endpoint{a}}); err != nil {
		t.Fatalf("UpdatePeer: %v", err)
	}
	if got := len(m.Paths(peer)); got != 1 {
		t.Fatalf("删除后路径数 = %d", got)
	}

	if err := m.RemovePeer(peer); err != nil {
		t.Fatalf("RemovePeer: %v", err)
	}
	if got := m.Paths(peer); len(got) != 0 {
		t.Fatalf("移除后仍有 %d 条路径", len(got))
	}
}

func TestManagerPathsSortedByScore(t *testing.T) {
	v4 := ep(proto.FamilyV4, "10.0.0.1", 1000)
	v6 := ep(proto.FamilyV6, "fd00::1", 1000)
	m, peer := newTestManager(t, v4, v6)
	stV4, stV6 := stateOf(m, peer, v4), stateOf(m, peer, v6)
	stV4.path.State = StateValid
	stV6.path.State = StateValid

	paths := m.Paths(peer)
	if len(paths) != 2 || paths[0].Endpoint.Family != proto.FamilyV6 {
		t.Fatalf("排序错误: %+v", paths)
	}
}

func TestUpdatePeerRegistersRelayPaths(t *testing.T) {
	m := NewManager(fakeProber{}, NewSelector(), nil).(*manager)
	peer := proto.NodeKey{0x07}
	direct := ep(proto.FamilyV4, "10.0.0.1", 1000)
	relay := proto.Endpoint{Kind: proto.EndpointRelay, Family: proto.FamilyV4, Addr: netip.MustParseAddr("203.0.113.5"), Port: 443}

	if err := m.UpdatePeer(context.Background(), proto.Peer{
		Key:         peer,
		Endpoints:   []proto.Endpoint{direct, relay},
		RelayRegion: 3,
	}); err != nil {
		t.Fatalf("UpdatePeer: %v", err)
	}

	paths := m.Paths(peer)
	kinds := map[Kind]int{}
	for _, p := range paths {
		kinds[p.Kind]++
	}
	if kinds[KindDirect] != 1 || kinds[KindPeerRelay] != 1 || kinds[KindRegionRelay] != 1 {
		t.Fatalf("路径类型分布 = %v, want direct/peer/region 各 1", kinds)
	}
}

func TestRelayHealthDrivesSelection(t *testing.T) {
	fastThresholds(t)
	m := NewManager(fakeProber{}, NewSelector(), nil).(*manager)
	peer := proto.NodeKey{0x08}

	direct := ep(proto.FamilyV4, "10.0.0.1", 1000)
	if err := m.UpdatePeer(context.Background(), proto.Peer{
		Key:         peer,
		Endpoints:   []proto.Endpoint{direct},
		RelayRegion: 1,
	}); err != nil {
		t.Fatalf("UpdatePeer: %v", err)
	}

	// 直连不可用：中继健康上报应直接把区域中继推成 ACTIVE。
	m.SetRelayHealth(peer, KindRegionRelay, true, 30*time.Millisecond)
	active, ok := m.Active(peer)
	if !ok || active.Kind != KindRegionRelay {
		t.Fatalf("应激活区域中继，实际 %+v", active)
	}

	// 直连探测通过后，v4 直连（80）高于中继（30）应升级。
	st := stateOf(m, peer, direct)
	for i := 0; i < probeValidStreak+switchBetterStreak; i++ {
		m.applyResult(peer, st, Result{OK: true, RTT: 5 * time.Millisecond}, nil)
	}
	if got, _ := m.Active(peer); got.Kind != KindDirect {
		t.Fatalf("直连可用后应升级到直连，实际 %v", got.Kind)
	}

	// 中继断开：健康上报失败应把它降级。
	m.SetRelayHealth(peer, KindRegionRelay, false, 0)
	for _, p := range m.Paths(peer) {
		if p.Kind == KindRegionRelay && p.State == StateActive {
			t.Fatal("断开的中继不应保持 ACTIVE")
		}
	}
}
