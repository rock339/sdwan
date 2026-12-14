package tunnel

import (
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"hash"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/blake2s"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"

	"sdwan/internal/proto"
)

// 会话重密钥阈值与保活参数（终稿 §1.4）。
const (
	// SoftRekeyPackets 到达后应发起新握手，新旧 key_id 并存。
	SoftRekeyPackets uint64 = 1 << 30
	// HardRekeyPackets 到达后旧密钥停止使用。
	HardRekeyPackets uint64 = 1 << 31
	// SoftRekeyAge 是软重密钥的时长阈值。
	SoftRekeyAge = 300 * time.Second
	// HardRekeyAge 是硬重密钥的时长阈值。
	HardRekeyAge = 360 * time.Second
	// RekeyGrace 是旧会话密钥的宽限期。
	RekeyGrace = 30 * time.Second
	// KeepAliveInterval 是空闲时的保活间隔。
	KeepAliveInterval = 25 * time.Second
)

// 会话层错误。
var (
	ErrSessionClosed   = errors.New("tunnel: session closed")
	ErrSessionExpired  = errors.New("tunnel: session expired")
	ErrSessionMismatch = errors.New("tunnel: key id mismatch")
	ErrAuth            = errors.New("tunnel: authentication failed")
	ErrReplay          = errors.New("tunnel: replayed counter")
)

// scratch 复用 nonce 与 AAD 的栈上空间，避免热路径每包 4 次小分配。
type scratch struct {
	nonce [12]byte
	aad   [HeaderLen + 32]byte
}

var scratchPool = sync.Pool{New: func() any { return new(scratch) }}

// session 是一对节点之间的一次握手产物：两个方向各自独立密钥与计数器。
type session struct {
	keyID       uint64
	send        cipher.AEAD
	recv        cipher.AEAD
	recvWindow  ReplayWindow
	established time.Time
	// local 是本端节点公钥，peer 是对端节点公钥。
	// AAD 绑定 dst_pub，因此接收方用 local 构造 AAD；peer 用于校验帧来源。
	local proto.NodeKey
	peer  proto.NodeKey

	mu          sync.Mutex
	sendCounter uint64
	closed      bool

	packetsSent atomic.Uint64
	packetsRecv atomic.Uint64
	replayDrops atomic.Uint64
}

// newSession 由握手输出构建会话：发送/接收密钥已按角色排好序。
func newSession(binding []byte, sendKey, recvKey [32]byte, local, peer proto.NodeKey) (*session, error) {
	send, err := chacha20poly1305.New(sendKey[:])
	if err != nil {
		return nil, err
	}
	recv, err := chacha20poly1305.New(recvKey[:])
	if err != nil {
		return nil, err
	}
	return &session{
		keyID:       keyIDFrom(binding),
		send:        send,
		recv:        recv,
		recvWindow:  NewReplayWindow(ReplayWindowSize),
		established: time.Now(),
		local:       local,
		peer:        peer,
	}, nil
}

// keyIDFrom 用握手哈希派生 8B key_id，双方必然一致。
func keyIDFrom(binding []byte) uint64 {
	reader := hkdf.New(newBLAKE2s, binding, nil, []byte("SD-KEYID"))
	var out [8]byte
	if _, err := io.ReadFull(reader, out[:]); err != nil {
		return 0
	}
	return binary.BigEndian.Uint64(out[:])
}

func newBLAKE2s() hash.Hash {
	h, err := blake2s.New256(nil)
	if err != nil {
		panic("tunnel: blake2s unavailable: " + err.Error())
	}
	return h
}

func (s *session) KeyID() uint64 { return s.keyID }

// Seal 加密一帧业务数据，返回完整线格式（24B 头 + 密文 + 16B 标签）。
// 每次调用都会分配一块新缓冲；热路径请用 SealInto 复用调用方缓冲。
func (s *session) Seal(dst proto.NodeKey, plaintext []byte) ([]byte, error) {
	return s.SealInto(make([]byte, 0, HeaderLen+len(plaintext)+TagLen), dst, plaintext)
}

// SealInto 把加密结果追加到 buf（cap 足够时零分配）。
// 返回的切片可能指向新的底层数组，调用方应把它作为下一次的 buf 继续复用。
func (s *session) SealInto(buf []byte, dst proto.NodeKey, plaintext []byte) ([]byte, error) {
	s.mu.Lock()
	if s.closed || s.send == nil {
		s.mu.Unlock()
		return nil, ErrSessionClosed
	}
	if s.sendCounter >= HardRekeyPackets || time.Since(s.established) >= HardRekeyAge {
		s.mu.Unlock()
		return nil, ErrSessionExpired
	}
	s.sendCounter++
	counter := s.sendCounter
	aead := s.send // 本地持有，避免 Close 置空后空指针
	s.mu.Unlock()

	// 24B 头 + 密文 + 16B 标签一次写入同一块缓冲，AAD 用栈上数组。
	buf, err := AppendHeader(buf, Frame{Type: FrameData, KeyID: s.keyID, Counter: counter})
	if err != nil {
		return nil, err
	}
	sc := scratchPool.Get().(*scratch)
	defer scratchPool.Put(sc)
	sc.nonce = Nonce(counter)
	aad := AppendAAD(sc.aad[:0], buf, dst)
	wire := aead.Seal(buf, sc.nonce[:], plaintext, aad)
	s.packetsSent.Add(1)
	return wire, nil
}

// Open 校验并解密一帧。重放判定放在解密之后，避免无效帧污染窗口。
// plaintext 由本函数分配；热路径请用 OpenInto。
func (s *session) Open(src proto.NodeKey, wire []byte) ([]byte, error) {
	return s.OpenInto(nil, src, wire)
}

// OpenInto 把解密结果追加到 buf（cap 足够时零分配）。
func (s *session) OpenInto(buf []byte, src proto.NodeKey, wire []byte) ([]byte, error) {
	f, err := ParseHeader(wire)
	if err != nil {
		return nil, err
	}
	if f.KeyID != s.keyID {
		return nil, ErrSessionMismatch
	}
	if src != s.peer {
		return nil, ErrSessionMismatch
	}

	s.mu.Lock()
	aead := s.recv // 本地持有，避免 Close 置空后空指针
	closed := s.closed || aead == nil
	s.mu.Unlock()
	if closed {
		return nil, ErrSessionClosed
	}

	sc := scratchPool.Get().(*scratch)
	defer scratchPool.Put(sc)
	sc.nonce = Nonce(f.Counter)
	aad := AppendAAD(sc.aad[:0], wire[:HeaderLen], s.local)
	plaintext, err := aead.Open(buf, sc.nonce[:], f.Payload, aad)
	if err != nil {
		return nil, ErrAuth
	}
	if !s.recvWindow.Accept(f.Counter) {
		s.replayDrops.Add(1)
		return nil, ErrReplay
	}
	s.packetsRecv.Add(1)
	return plaintext, nil
}

func (s *session) Stats() SessionStats {
	return SessionStats{
		KeyID:       s.keyID,
		PacketsSent: s.packetsSent.Load(),
		PacketsRecv: s.packetsRecv.Load(),
		ReplayDrops: s.replayDrops.Load(),
		Established: s.established,
	}
}

func (s *session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.send = nil
	s.recv = nil
	return nil
}

// expired 报告会话是否已到硬阈值，需要重建。
func (s *session) expired() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed || s.sendCounter >= HardRekeyPackets || time.Since(s.established) >= HardRekeyAge
}

// needsRekey 报告是否到达软阈值（供上层选路/保活循环判断）。
func (s *session) needsRekey() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sendCounter >= SoftRekeyPackets || time.Since(s.established) >= SoftRekeyAge
}
