// Package tunnel 实现自研隧道：24B 帧、Noise IK 握手、会话、重放窗口与重密钥。
// 本包只处理字节，不认识选路与控制面。
package tunnel

import (
	"context"
	"time"

	"sdwan/internal/proto"
)

// FrameType 是外层头中的帧类型。
type FrameType uint8

const (
	FrameData       FrameType = 0x01
	FrameKeepAlive  FrameType = 0x02
	FrameHSInit     FrameType = 0x10
	FrameHSResp     FrameType = 0x11
	FrameProbe      FrameType = 0x20
	FrameProbeReply FrameType = 0x21
	FrameClose      FrameType = 0x30
)

const (
	// HeaderLen 是外层头长度（'S' 'D' ver type flags hdrlen reserved key_id counter）。
	HeaderLen = 24
	// TagLen 是 AEAD 认证标签长度。
	TagLen = 16
	// Overhead 是每帧固定开销，MTU 折算依赖它。
	Overhead = HeaderLen + TagLen
)

// Frame 是一帧的解析结果。
type Frame struct {
	Type    FrameType
	KeyID   uint64
	Counter uint64
	Dst     proto.NodeKey
	Payload []byte
}

// SessionStats 是会话的可观测数据。
type SessionStats struct {
	KeyID       uint64
	PacketsSent uint64
	PacketsRecv uint64
	ReplayDrops uint64
	Established time.Time
}

// Session 是一对节点之间的一次握手产物。
// Seal 显式接收目的公钥：AAD 绑定 dst_pub，防止中继改投。
//
// SealInto/OpenInto 供热路径复用调用方缓冲（cap 足够时零分配）；
// Seal/Open 是它们的"每次分配"版本，语义完全相同。
type Session interface {
	KeyID() uint64
	Seal(dst proto.NodeKey, plaintext []byte) ([]byte, error)
	SealInto(buf []byte, dst proto.NodeKey, plaintext []byte) ([]byte, error)
	Open(src proto.NodeKey, wire []byte) ([]byte, error)
	OpenInto(buf []byte, src proto.NodeKey, wire []byte) ([]byte, error)
	Stats() SessionStats
	Close() error
}

// Handshaker 执行 1-RTT Noise IK 握手。
type Handshaker interface {
	Initiate(ctx context.Context, peer proto.NodeKey) ([]byte, error)
	Respond(ctx context.Context, peer proto.NodeKey, msg []byte) ([]byte, error)
	Finish(ctx context.Context, peer proto.NodeKey, msg []byte) (Session, error)
}

// Manager 按 key_id 管理多会话，并负责重密钥。
type Manager interface {
	Session(peer proto.NodeKey) (Session, bool)
	Ensure(ctx context.Context, peer proto.NodeKey) (Session, error)
	Handle(ctx context.Context, from proto.NodeKey, frame []byte) (reply []byte, err error)
	Rekey(ctx context.Context, peer proto.NodeKey) error
	// PeerForKeyID 用外层头的 key_id 反查对端。
	// key_id 由握手 channel binding 派生、只有通信双方知道，因此可用于
	// "源地址未知"（NAT 重绑定）时的归属判断；帧内 AEAD 仍会再做一次认证。
	PeerForKeyID(keyID uint64) (proto.NodeKey, bool)
	Close() error
}

// ReplayWindow 是单方向的重放窗口。
type ReplayWindow interface {
	Accept(counter uint64) bool
}
