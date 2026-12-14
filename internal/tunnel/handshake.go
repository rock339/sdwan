package tunnel

import (
	"context"
	"encoding/binary"
	"errors"
	"sync"
	"time"

	"github.com/flynn/noise"
	"golang.org/x/crypto/blake2s"
	"golang.org/x/crypto/curve25519"

	"sdwan/internal/proto"
)

// 握手参数（终稿 §5.3）。
const (
	// PrologueLabel 是握手 prologue 的版本串。
	PrologueLabel = "SD-HS-v1"
	// HandshakeClockSkew 是握手时间戳允许的偏差。
	HandshakeClockSkew = 120 * time.Second
)

// 握手层错误。
var (
	ErrNoHandshake          = errors.New("tunnel: no handshake in progress")
	ErrReplayHandshake      = errors.New("tunnel: replayed handshake message")
	ErrStaleHandshake       = errors.New("tunnel: handshake timestamp out of window")
	ErrBadHandshakePayload  = errors.New("tunnel: malformed handshake payload")
	ErrInvalidStaticKeypair = errors.New("tunnel: invalid static key")
)

// suite 是唯一的密码套件：X25519 + ChaCha20-Poly1305 + BLAKE2s。
var suite = noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashBLAKE2s)

// Prologue 绑定双方身份："SD-HS-v1" ‖ 发起方公钥 ‖ 响应方公钥。
// 即使握手经中继转发，中继也无法替换任一方公钥。
func Prologue(initiator, responder proto.NodeKey) []byte {
	out := make([]byte, 0, len(PrologueLabel)+len(initiator)+len(responder))
	out = append(out, PrologueLabel...)
	out = append(out, initiator[:]...)
	out = append(out, responder[:]...)
	return out
}

// handshaker 是无状态节点密钥 + 每对端一份进行中握手的状态容器。
type handshaker struct {
	static noise.DHKey
	pub    proto.NodeKey

	mu     sync.Mutex
	states map[proto.NodeKey]*handshakeState
	seen   map[[16]byte]time.Time
}

type handshakeState struct {
	hs *noise.HandshakeState
	// sess 仅在响应方完成握手后存在，供 Finish(peer, nil) 取回。
	sess *session
}

// NewHandshaker 用节点私钥构造握手器；公钥由私钥推导。
// 私钥非法（低阶点/全零）属于配置错误，直接 panic，避免静默降级。
func NewHandshaker(static proto.NodeKey) Handshaker {
	pub, err := curve25519.X25519(static[:], curve25519.Basepoint)
	if err != nil {
		panic(ErrInvalidStaticKeypair.Error() + ": " + err.Error())
	}
	h := &handshaker{
		static: noise.DHKey{
			Private: append([]byte(nil), static[:]...),
			Public:  pub,
		},
		states: make(map[proto.NodeKey]*handshakeState),
		seen:   make(map[[16]byte]time.Time),
	}
	copy(h.pub[:], pub)
	return h
}

// Initiate 生成 HS_INIT 载荷（Noise IK 消息 1，内含发起方时间戳）。
func (h *handshaker) Initiate(ctx context.Context, peer proto.NodeKey) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	hs, err := noise.NewHandshakeState(noise.Config{
		CipherSuite:   suite,
		Pattern:       noise.HandshakeIK,
		Initiator:     true,
		StaticKeypair: h.static,
		PeerStatic:    peer[:],
		Prologue:      Prologue(h.pub, peer),
	})
	if err != nil {
		return nil, err
	}

	payload := make([]byte, 8)
	binary.BigEndian.PutUint64(payload, uint64(time.Now().Unix()))
	msg, _, _, err := hs.WriteMessage(nil, payload)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	h.states[peer] = &handshakeState{hs: hs}
	h.mu.Unlock()
	return msg, nil
}

// Respond 处理 HS_INIT 载荷并返回 HS_RESP 载荷。
// 响应方握手在此时已完成，会话由 Finish(peer, nil) 取回。
func (h *handshaker) Respond(ctx context.Context, peer proto.NodeKey, msg []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if err := h.markSeen(msg); err != nil {
		return nil, err
	}

	hs, err := noise.NewHandshakeState(noise.Config{
		CipherSuite:   suite,
		Pattern:       noise.HandshakeIK,
		Initiator:     false,
		StaticKeypair: h.static,
		Prologue:      Prologue(peer, h.pub),
	})
	if err != nil {
		return nil, err
	}

	payload, _, _, err := hs.ReadMessage(nil, msg)
	if err != nil {
		return nil, err
	}
	if err := checkHandshakeTime(payload); err != nil {
		return nil, err
	}

	reply, cs1, cs2, err := hs.WriteMessage(nil, nil)
	if err != nil {
		return nil, err
	}
	sess, err := h.buildSession(hs, false, cs1, cs2, peer)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	h.states[peer] = &handshakeState{hs: hs, sess: sess}
	h.mu.Unlock()
	return reply, nil
}

// Finish 完成握手并返回会话：
//   - 发起方：msg 为 HS_RESP 载荷；
//   - 响应方：msg 为 nil，取回 Respond 已建立的会话。
func (h *handshaker) Finish(ctx context.Context, peer proto.NodeKey, msg []byte) (Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	h.mu.Lock()
	st, ok := h.states[peer]
	h.mu.Unlock()
	if !ok {
		return nil, ErrNoHandshake
	}

	if msg == nil {
		if st.sess == nil {
			return nil, ErrNoHandshake
		}
		h.drop(peer)
		return st.sess, nil
	}

	payload, cs1, cs2, err := st.hs.ReadMessage(nil, msg)
	if err != nil {
		h.drop(peer)
		return nil, err
	}
	if len(payload) != 0 {
		h.drop(peer)
		return nil, ErrBadHandshakePayload
	}
	sess, err := h.buildSession(st.hs, true, cs1, cs2, peer)
	if err != nil {
		h.drop(peer)
		return nil, err
	}
	h.drop(peer)
	return sess, nil
}

func (h *handshaker) drop(peer proto.NodeKey) {
	h.mu.Lock()
	delete(h.states, peer)
	h.mu.Unlock()
}

// buildSession 按角色把 Split() 的两个方向密钥排成 (发送, 接收)。
func (h *handshaker) buildSession(hs *noise.HandshakeState, initiator bool, cs1, cs2 *noise.CipherState, peer proto.NodeKey) (*session, error) {
	if cs1 == nil || cs2 == nil {
		return nil, ErrBadHandshakePayload
	}
	var sendKey, recvKey [32]byte
	if initiator {
		sendKey = cs1.UnsafeKey()
		recvKey = cs2.UnsafeKey()
	} else {
		sendKey = cs2.UnsafeKey()
		recvKey = cs1.UnsafeKey()
	}
	return newSession(hs.ChannelBinding(), sendKey, recvKey, h.pub, peer)
}

// markSeen 拒绝重复的 HS_INIT（同一条握手消息只处理一次）。
func (h *handshaker) markSeen(msg []byte) error {
	sum := blake2s.Sum256(msg)
	var id [16]byte
	copy(id[:], sum[:16])

	now := time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()

	for k, at := range h.seen {
		if now.Sub(at) > 2*HandshakeClockSkew {
			delete(h.seen, k)
		}
	}
	if _, ok := h.seen[id]; ok {
		return ErrReplayHandshake
	}
	h.seen[id] = now
	return nil
}

// checkHandshakeTime 校验握手载荷内的发起方时间戳（±120s）。
func checkHandshakeTime(payload []byte) error {
	if len(payload) != 8 {
		return ErrBadHandshakePayload
	}
	ts := int64(binary.BigEndian.Uint64(payload))
	skew := time.Since(time.Unix(ts, 0))
	if skew < 0 {
		skew = -skew
	}
	if skew > HandshakeClockSkew {
		return ErrStaleHandshake
	}
	return nil
}
