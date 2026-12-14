package tunnel

import (
	"context"
	"errors"
	"sync"
	"time"

	"sdwan/internal/proto"
)

// HandshakeTimeout 是等待 HS_RESP 的上限。
const HandshakeTimeout = 10 * time.Second

// 管理器错误。
var (
	ErrNoTransport      = errors.New("tunnel: manager has no transport")
	ErrNoSession        = errors.New("tunnel: no session for peer")
	ErrHandshakeTimeout = errors.New("tunnel: handshake timeout")
)

// Transport 是管理器发出握手帧的通道，由 agent 用 path.Transport 适配。
type Transport interface {
	Send(ctx context.Context, peer proto.NodeKey, frame []byte) error
}

// DataHandler 接收解密后的内层数据包（由 agent 写入 TUN）。
type DataHandler func(from proto.NodeKey, payload []byte) error

// sessionKey 唯一标识一个会话：同一对端可以有两个 key_id 并存（重密钥宽限期）。
type sessionKey struct {
	peer  proto.NodeKey
	keyID uint64
}

type pendingHandshake struct {
	done chan struct{}
	sess Session
	err  error
}

type manager struct {
	h      Handshaker
	tr     Transport
	onData DataHandler

	mu      sync.RWMutex
	current map[proto.NodeKey]Session
	live    map[sessionKey]Session
	// byKeyID 是 key_id → 会话键的反查表，供"源地址漂移"时定位对端。
	byKeyID map[uint64]sessionKey
	pending map[proto.NodeKey]*pendingHandshake
}

// NewManagerWithTransport 构造完整管理器：
//   - tr 用于发出 HS_INIT；
//   - onData 接收解密后的业务数据，可为 nil。
//
// Handle 的返回值只承载需要回给对端的握手帧，业务数据通过 onData 上送。
func NewManagerWithTransport(h Handshaker, tr Transport, onData DataHandler) Manager {
	return newManager(h, tr, onData)
}

// Sessions 返回当前存活的会话数（含重密钥宽限期内的旧会话）。
func (m *manager) Sessions() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.live)
}

func newManager(h Handshaker, tr Transport, onData DataHandler) *manager {
	return &manager{
		h:       h,
		tr:      tr,
		onData:  onData,
		current: make(map[proto.NodeKey]Session),
		live:    make(map[sessionKey]Session),
		byKeyID: make(map[uint64]sessionKey),
		pending: make(map[proto.NodeKey]*pendingHandshake),
	}
}

// PeerForKeyID 用 key_id 反查对端；未知 key_id 返回 false。
func (m *manager) PeerForKeyID(keyID uint64) (proto.NodeKey, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	k, ok := m.byKeyID[keyID]
	if !ok {
		return proto.NodeKey{}, false
	}
	return k.peer, true
}

// Session 返回对端当前会话；已到硬阈值时视为不存在。
func (m *manager) Session(peer proto.NodeKey) (Session, bool) {
	m.mu.RLock()
	s, ok := m.current[peer]
	m.mu.RUnlock()
	if !ok {
		return nil, false
	}
	if impl, isImpl := s.(*session); isImpl && impl.expired() {
		return nil, false
	}
	return s, true
}

// Ensure 返回可用会话；没有则发起握手并等待完成。
func (m *manager) Ensure(ctx context.Context, peer proto.NodeKey) (Session, error) {
	if s, ok := m.Session(peer); ok {
		m.softRekey(peer, s)
		return s, nil
	}
	if m.tr == nil {
		return nil, ErrNoTransport
	}

	p, leader := m.registerPending(peer)
	if leader {
		if err := m.sendInit(ctx, peer); err != nil {
			m.resolvePending(peer, nil, err)
			return nil, err
		}
	}

	timer := time.NewTimer(HandshakeTimeout)
	defer timer.Stop()
	select {
	case <-p.done:
		return p.sess, p.err
	case <-timer.C:
		m.resolvePending(peer, nil, ErrHandshakeTimeout)
		return nil, ErrHandshakeTimeout
	case <-ctx.Done():
		// 释放其他等待者；若握手随后完成，Handle 仍会登记会话。
		m.resolvePending(peer, nil, ctx.Err())
		return nil, ctx.Err()
	}
}

// plainPool 复用解密输出缓冲：每包省一次 1.2KB 分配（GC 压力主要来源）。
// 语义要求：onData 必须在回调期间用完 payload（当前实现是同步写 TUN / 同步投递）。
var plainPool = sync.Pool{New: func() any { b := make([]byte, 0, 2048); return &b }}

// Handle 处理一帧入站数据，返回需要回发的帧（通常只有 HS_RESP）。
//
// 帧类型分派：
//   - HS_INIT：入站握手，返回 HS_RESP；
//   - HS_RESP：完成出站握手；
//   - DATA/KEEPALIVE：解密并上送 onData（payload 仅在回调期间有效）；
//   - CLOSE：关闭对应会话；
//   - PROBE/PROBE_REPLY：属路径层，会话层不消费。
func (m *manager) Handle(ctx context.Context, from proto.NodeKey, wire []byte) ([]byte, error) {
	f, err := ParseHeader(wire)
	if err != nil {
		return nil, err
	}

	switch f.Type {
	case FrameHSInit:
		reply, err := m.h.Respond(ctx, from, f.Payload)
		if err != nil {
			return nil, err
		}
		sess, err := m.h.Finish(ctx, from, nil)
		if err != nil {
			return nil, err
		}
		m.adopt(from, sess)
		return MarshalFrame(Frame{Type: FrameHSResp, Dst: from, Payload: reply})

	case FrameHSResp:
		sess, err := m.h.Finish(ctx, from, f.Payload)
		if err != nil {
			m.resolvePending(from, nil, err)
			return nil, err
		}
		m.adopt(from, sess)
		m.resolvePending(from, sess, nil)
		return nil, nil

	case FrameData, FrameKeepAlive:
		s := m.sessionFor(from, f.KeyID)
		if s == nil {
			return nil, ErrNoSession
		}
		bp := plainPool.Get().(*[]byte)
		plaintext, err := s.OpenInto((*bp)[:0], from, wire)
		if err != nil {
			plainPool.Put(bp)
			return nil, err
		}
		var dataErr error
		if f.Type == FrameData && len(plaintext) > 0 && m.onData != nil {
			dataErr = m.onData(from, plaintext)
		}
		plainPool.Put(bp)
		if dataErr != nil {
			return nil, dataErr
		}
		return nil, nil

	case FrameClose:
		m.dropSession(from, f.KeyID)
		return nil, nil

	default:
		return nil, nil
	}
}

// Rekey 异步发起一次新握手；旧会话在 RekeyGrace 内仍可收发。
func (m *manager) Rekey(ctx context.Context, peer proto.NodeKey) error {
	if m.tr == nil {
		return ErrNoTransport
	}
	if _, ok := m.Session(peer); !ok {
		return ErrNoSession
	}
	if _, leader := m.registerPending(peer); !leader {
		return nil
	}
	if err := m.sendInit(ctx, peer); err != nil {
		m.resolvePending(peer, nil, err)
		return err
	}
	go m.expirePending(peer)
	return nil
}

// Close 关闭全部会话，并唤醒仍在等待握手的调用方。
func (m *manager) Close() error {
	m.mu.Lock()
	sessions := make([]Session, 0, len(m.live))
	for k, s := range m.live {
		sessions = append(sessions, s)
		delete(m.live, k)
	}
	for k := range m.current {
		delete(m.current, k)
	}
	for k := range m.byKeyID {
		delete(m.byKeyID, k)
	}
	waiters := make([]*pendingHandshake, 0, len(m.pending))
	for k, p := range m.pending {
		waiters = append(waiters, p)
		delete(m.pending, k)
	}
	m.mu.Unlock()

	for _, p := range waiters {
		p.err = ErrNoSession
		close(p.done)
	}
	for _, s := range sessions {
		_ = s.Close()
	}
	return nil
}

// softRekey 在到达软阈值时后台发起重密钥，不阻塞当前发送。
func (m *manager) softRekey(peer proto.NodeKey, s Session) {
	impl, ok := s.(*session)
	if !ok || !impl.needsRekey() || m.tr == nil {
		return
	}
	p, leader := m.registerPending(peer)
	if !leader {
		return
	}
	go func() {
		if err := m.sendInit(context.Background(), peer); err != nil {
			m.resolvePending(peer, nil, err)
			return
		}
		timer := time.NewTimer(HandshakeTimeout)
		defer timer.Stop()
		select {
		case <-p.done:
		case <-timer.C:
			m.resolvePending(peer, nil, ErrHandshakeTimeout)
		}
	}()
}

func (m *manager) sendInit(ctx context.Context, peer proto.NodeKey) error {
	payload, err := m.h.Initiate(ctx, peer)
	if err != nil {
		return err
	}
	wire, err := MarshalFrame(Frame{Type: FrameHSInit, Dst: peer, Payload: payload})
	if err != nil {
		return err
	}
	return m.tr.Send(ctx, peer, wire)
}

// adopt 登记新会话并给旧会话留出宽限期。
func (m *manager) adopt(peer proto.NodeKey, sess Session) {
	key := sessionKey{peer: peer, keyID: sess.KeyID()}

	m.mu.Lock()
	old, had := m.current[peer]
	m.current[peer] = sess
	m.live[key] = sess
	m.byKeyID[sess.KeyID()] = key
	m.mu.Unlock()

	if had && old.KeyID() != sess.KeyID() {
		oldKey := sessionKey{peer: peer, keyID: old.KeyID()}
		time.AfterFunc(RekeyGrace, func() { m.dropLive(oldKey) })
	}
}

func (m *manager) sessionFor(peer proto.NodeKey, keyID uint64) Session {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.live[sessionKey{peer: peer, keyID: keyID}]
}

func (m *manager) dropLive(k sessionKey) {
	m.mu.Lock()
	current, isCurrent := m.current[k.peer]
	s, ok := m.live[k]
	if ok && (!isCurrent || current.KeyID() != k.keyID) {
		delete(m.live, k)
		if entry, hit := m.byKeyID[k.keyID]; hit && entry == k {
			delete(m.byKeyID, k.keyID)
		}
	} else {
		ok = false
	}
	m.mu.Unlock()

	if ok {
		_ = s.Close()
	}
}

func (m *manager) dropSession(peer proto.NodeKey, keyID uint64) {
	m.dropLive(sessionKey{peer: peer, keyID: keyID})

	m.mu.Lock()
	if s, ok := m.current[peer]; ok && s.KeyID() == keyID {
		delete(m.current, peer)
	}
	m.mu.Unlock()
}

func (m *manager) registerPending(peer proto.NodeKey) (*pendingHandshake, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.pending[peer]; ok {
		return p, false
	}
	p := &pendingHandshake{done: make(chan struct{})}
	m.pending[peer] = p
	return p, true
}

func (m *manager) resolvePending(peer proto.NodeKey, sess Session, err error) {
	m.mu.Lock()
	p, ok := m.pending[peer]
	if ok {
		delete(m.pending, peer)
	}
	m.mu.Unlock()
	if !ok {
		return
	}
	p.sess = sess
	p.err = err
	close(p.done)
}

func (m *manager) expirePending(peer proto.NodeKey) {
	timer := time.NewTimer(HandshakeTimeout)
	defer timer.Stop()
	<-timer.C
	m.resolvePending(peer, nil, ErrHandshakeTimeout)
}
