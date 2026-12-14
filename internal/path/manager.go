package path

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"sync"
	"time"

	"sdwan/internal/proto"
)

// 探测节奏与切换阈值（终稿 §1.4、§4.7）。测试通过覆盖这些变量加速。
var (
	// 探测节奏：200ms×3 / 2s×5 / 5s×12 / 稳定期（活跃 25s、备份 60s）。
	probeBurstInterval = 200 * time.Millisecond
	probeConvergeAfter = 3
	probeConvergeInt   = 2 * time.Second
	probeLongAfter     = 8
	probeLongInt       = 5 * time.Second
	probeStableAfter   = 20
	probeStableActive  = 25 * time.Second
	probeStableBackup  = 60 * time.Second
	probeWindow        = 10
	probeValidStreak   = 3
	degradeFailStreak  = 3
	switchScoreMargin  = 15
	switchBetterStreak = 3
	minDwell           = 10 * time.Second
	switchRateWindow   = time.Minute
	tickInterval       = 100 * time.Millisecond
)

// nowFunc 便于测试注入时钟。
var nowFunc = time.Now

type pathKey struct {
	kind Kind
	addr netip.Addr
	port uint16
}

type pathState struct {
	path Path

	observed   []proto.Endpoint
	history    []bool
	consecOK   int
	consecFail int
	better     int
	probes     int
	probing    bool
	nextProbe  time.Time
}

type peerState struct {
	key    proto.NodeKey
	paths  map[pathKey]*pathState
	active *pathState

	lastSwitch time.Time
	switches   []time.Time
}

type manager struct {
	prober    Prober
	selector  Selector
	transport Transport

	mu     sync.Mutex
	peers  map[proto.NodeKey]*peerState
	events chan Event
}

// NewManager 构造路径管理器。
func NewManager(p Prober, s Selector, t Transport) Manager {
	return &manager{
		prober:    p,
		selector:  s,
		transport: t,
		peers:     make(map[proto.NodeKey]*peerState),
		events:    make(chan Event, 32),
	}
}

// UpdatePeer 用 netmap 里的对端信息刷新直连候选。
// 新候选进入 IDLE，下一轮 tick 开始探测；消失的候选被移除（active 除外）。
func (m *manager) UpdatePeer(_ context.Context, p proto.Peer) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	ps := m.peers[p.Key]
	if ps == nil {
		ps = &peerState{key: p.Key, paths: make(map[pathKey]*pathState)}
		m.peers[p.Key] = ps
	}

	want := make(map[pathKey]struct{}, len(p.Endpoints))
	for _, ep := range p.Endpoints {
		if !ep.Addr.IsValid() || ep.Port == 0 {
			continue
		}
		kind := KindDirect
		if ep.Kind == proto.EndpointRelay {
			kind = KindPeerRelay
		}
		k := pathKey{kind: kind, addr: ep.Addr, port: ep.Port}
		want[k] = struct{}{}
		if _, ok := ps.paths[k]; !ok {
			ps.paths[k] = &pathState{path: Path{
				Peer:     p.Key,
				Kind:     kind,
				State:    StateIdle,
				Endpoint: ep,
			}}
		}
	}

	// 归属中继没有具体 UDP 地址，用 HomeScope 标记，等待中继健康上报驱动状态。
	if p.RelayRegion != 0 {
		k := pathKey{kind: KindRegionRelay}
		if _, ok := ps.paths[k]; !ok {
			ps.paths[k] = &pathState{path: Path{
				Peer:  p.Key,
				Kind:  KindRegionRelay,
				State: StateIdle,
				Endpoint: proto.Endpoint{
					Kind:  proto.EndpointRelay,
					Scope: HomeScope,
				},
			}}
		}
	}

	for k, st := range ps.paths {
		if st.path.Kind != KindDirect || st == ps.active {
			continue
		}
		if _, ok := want[k]; !ok {
			delete(ps.paths, k)
		}
	}

	m.evaluateLocked(ps, nowFunc())
	return nil
}

// RemovePeer 移除对端及其全部路径。
func (m *manager) RemovePeer(peer proto.NodeKey) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.peers, peer)
	return nil
}

// Paths 返回对端全部路径（按评分从高到低）。
func (m *manager) Paths(peer proto.NodeKey) []Path {
	m.mu.Lock()
	defer m.mu.Unlock()

	ps := m.peers[peer]
	if ps == nil {
		return nil
	}
	out := make([]Path, 0, len(ps.paths))
	for _, st := range ps.paths {
		st.path.Score = EffectiveScore(st.path)
		out = append(out, st.path)
	}
	sort.Slice(out, func(i, j int) bool { return better(out[i], out[j]) })
	return out
}

// Active 返回对端当前承载业务的路径。
func (m *manager) Active(peer proto.NodeKey) (Path, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	ps := m.peers[peer]
	if ps == nil || ps.active == nil {
		return Path{}, false
	}
	return ps.active.path, true
}

// Subscribe 返回路径切换事件流。事件非阻塞投递，通道满时丢弃最旧事件。
func (m *manager) Subscribe() <-chan Event { return m.events }

// Run 按 tick 驱动探测与决策，直到 ctx 取消。
func (m *manager) Run(ctx context.Context) error {
	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			m.schedule(ctx)
		}
	}
}

// schedule 给到期路径各起一个探测协程。
func (m *manager) schedule(ctx context.Context) {
	now := nowFunc()

	type job struct {
		peer proto.NodeKey
		st   *pathState
	}
	var jobs []job

	m.mu.Lock()
	for peer, ps := range m.peers {
		for _, st := range ps.paths {
			// 中继路径由中继连接健康上报驱动，不走 UDP 探测。
			if st.path.Kind != KindDirect || st.probing || now.Before(st.nextProbe) {
				continue
			}
			st.probing = true
			jobs = append(jobs, job{peer: peer, st: st})
		}
	}
	m.mu.Unlock()

	for _, j := range jobs {
		go func(peer proto.NodeKey, st *pathState) {
			cand := Candidate{Peer: peer, Endpoint: st.path.Endpoint}
			res, err := m.prober.Probe(ctx, cand)
			m.applyResult(peer, st, res, err)
		}(j.peer, j.st)
	}
}

// applyResult 记录一次探测结果并推进状态机。
func (m *manager) applyResult(peer proto.NodeKey, st *pathState, res Result, err error) {
	now := nowFunc()

	m.mu.Lock()
	defer m.mu.Unlock()

	ps := m.peers[peer]
	if ps == nil || ps.paths[pathKeyOf(st.path)] != st {
		return
	}

	st.probing = false
	st.probes++

	ok := err == nil && res.OK
	if ok {
		st.consecOK++
		st.consecFail = 0
		st.path.RTT = ewma(st.path.RTT, res.RTT)
		if res.Observed.Addr.IsValid() {
			st.observed = append(st.observed, res.Observed)
			if len(st.observed) > 8 {
				st.observed = st.observed[len(st.observed)-8:]
			}
			st.path.Endpoint.Class = ClassifyNAT(st.path.Endpoint.Family, st.observed)
		}
	} else {
		st.consecFail++
		st.consecOK = 0
	}

	st.history = append(st.history, ok)
	if len(st.history) > probeWindow {
		st.history = st.history[len(st.history)-probeWindow:]
	}
	st.path.Loss = lossOf(st.history)
	st.path.Score = EffectiveScore(st.path)

	switch st.path.State {
	case StateIdle, StateProbing:
		if st.consecOK >= probeValidStreak {
			st.path.State = StateValid
			st.path.Since = now
		} else {
			st.path.State = StateProbing
		}
	case StateValid, StateActive:
		if st.consecFail >= degradeFailStreak {
			st.path.State = StateDegraded
		}
	case StateDegraded:
		if st.consecOK >= probeValidStreak {
			st.path.State = StateValid
		}
	}

	st.nextProbe = now.Add(probeInterval(st, st == ps.active))
	m.evaluateLocked(ps, now)
}

// evaluateLocked 处理首次激活、硬降级与保守升级。调用方必须持有 m.mu。
func (m *manager) evaluateLocked(ps *peerState, now time.Time) {
	best, ok := m.bestCandidateLocked(ps)

	if ps.active == nil {
		if ok {
			m.activateLocked(ps, best, "no active path", now)
		}
		return
	}

	active := ps.active
	if active.path.State == StateDegraded || active.path.State == StateFailed {
		if ok {
			m.activateLocked(ps, best, "active path degraded", now)
		}
		return
	}

	if !ok {
		return
	}
	if best.path.Score < active.path.Score+switchScoreMargin {
		best.better = 0
		return
	}
	best.better++
	if best.better < switchBetterStreak {
		return
	}
	// 升级必须满足驻留与切换频率限制。
	if now.Sub(active.path.Since) < minDwell || now.Sub(ps.lastSwitch) < minDwell {
		return
	}
	if len(ps.switches) > 0 && now.Sub(ps.switches[len(ps.switches)-1]) < switchRateWindow {
		return
	}
	m.activateLocked(ps, best, fmt.Sprintf("score %d > %d", best.path.Score, active.path.Score), now)
}

// bestCandidateLocked 在非 active 的 VALID 路径里挑评分最高者。
func (m *manager) bestCandidateLocked(ps *peerState) (*pathState, bool) {
	var best *pathState
	for _, st := range ps.paths {
		if st == ps.active || st.path.State != StateValid {
			continue
		}
		st.path.Score = EffectiveScore(st.path)
		if best == nil || better(st.path, best.path) {
			best = st
		}
	}
	return best, best != nil
}

// activateLocked 切换承载路径并发出事件。
func (m *manager) activateLocked(ps *peerState, next *pathState, reason string, now time.Time) {
	var from Path
	if ps.active != nil {
		from = ps.active.path
		if ps.active.path.State == StateActive {
			ps.active.path.State = StateValid
		}
		ps.active.path.Since = now
	}

	next.path.State = StateActive
	next.path.Since = now
	next.better = 0
	ps.active = next
	ps.lastSwitch = now
	ps.switches = append(ps.switches, now)
	ps.switches = pruneSwitches(ps.switches, now, switchRateWindow)

	ev := Event{Peer: ps.key, From: from, To: next.path, Reason: reason, At: now}
	select {
	case m.events <- ev:
	default:
		// 慢消费者丢弃事件，避免阻塞选路。
	}
}

// RelayReporter 是中继健康上报的可选能力：
// 中继路径不由 UDP 探测驱动，由中继连接状态直接推进状态机。
type RelayReporter interface {
	SetRelayHealth(peer proto.NodeKey, kind Kind, ok bool, rtt time.Duration)
}

// SetRelayHealth 由中继客户端调用：连接可用则把路径推到 VALID/ACTIVE，断开则降级。
func (m *manager) SetRelayHealth(peer proto.NodeKey, kind Kind, ok bool, rtt time.Duration) {
	now := nowFunc()

	m.mu.Lock()
	defer m.mu.Unlock()

	ps := m.peers[peer]
	if ps == nil {
		return
	}

	var target *pathState
	for _, st := range ps.paths {
		if st.path.Kind == kind {
			target = st
			break
		}
	}
	if target == nil {
		return
	}

	if ok {
		target.consecFail = 0
		target.consecOK++
		if rtt > 0 {
			target.path.RTT = ewma(target.path.RTT, rtt)
		}
		target.path.Score = EffectiveScore(target.path)
		if target.path.State != StateActive {
			target.path.State = StateValid
			target.path.Since = now
		}
	} else if target.path.State == StateActive || target.path.State == StateValid {
		target.path.State = StateDegraded
	}

	m.evaluateLocked(ps, now)
}

// probeInterval 返回下一次探测间隔：初始爆发、收敛、长尾、稳定期。
func probeInterval(st *pathState, active bool) time.Duration {
	switch {
	case st.probes < probeConvergeAfter:
		return probeBurstInterval
	case st.probes < probeLongAfter:
		return probeConvergeInt
	case st.probes < probeStableAfter:
		return probeLongInt
	case active:
		return probeStableActive
	default:
		return probeStableBackup
	}
}

func pathKeyOf(p Path) pathKey {
	return pathKey{kind: p.Kind, addr: p.Endpoint.Addr, port: p.Endpoint.Port}
}

func ewma(old, sample time.Duration) time.Duration {
	if old <= 0 {
		return sample
	}
	return (old*7 + sample) / 8
}

func lossOf(history []bool) float64 {
	if len(history) == 0 {
		return 0
	}
	fails := 0
	for _, ok := range history {
		if !ok {
			fails++
		}
	}
	return float64(fails) / float64(len(history))
}

func pruneSwitches(in []time.Time, now time.Time, window time.Duration) []time.Time {
	keep := in[:0]
	for _, at := range in {
		if now.Sub(at) < window {
			keep = append(keep, at)
		}
	}
	return keep
}
