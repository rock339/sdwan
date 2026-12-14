// Package relay 实现 DERP 式区域/对等中继：按节点公钥转发隧道密文帧。
// 令牌验证通过 Verifier 注入，本包不依赖 control 与 store。
package relay

import (
	"context"
	"net"
	"time"

	"sdwan/internal/proto"
)

// FrameType 是中继协议帧类型，帧头为 1B 类型 + 4B 长度。
type FrameType uint8

const (
	FrameServerKey   FrameType = 0x01
	FrameClientAuth  FrameType = 0x02
	FrameAuthOK      FrameType = 0x03
	FrameSend        FrameType = 0x04
	FrameRecv        FrameType = 0x05
	FramePing        FrameType = 0x06
	FramePong        FrameType = 0x07
	FrameNoteHome    FrameType = 0x08
	FramePeerGone    FrameType = 0x09
	FramePeerPresent FrameType = 0x0A
	FrameForward     FrameType = 0x0B
	FrameCallMeMaybe FrameType = 0x0C
	FrameClose       FrameType = 0x0D
)

// Frame 是中继协议的一帧。
type Frame struct {
	Type    FrameType
	Payload []byte
}

// Envelope 是中继转发单元，中继只按公钥投递，不解析内层。
type Envelope struct {
	Src   proto.NodeKey
	Dst   proto.NodeKey
	Frame []byte
}

// Verifier 离线验证 control 签发的中继令牌。
type Verifier interface {
	Verify(token []byte, now time.Time) (node proto.NodeKey, netID uint32, err error)
}

// ServerConfig 是区域中继的服务端配置。
type ServerConfig struct {
	RegionID uint32
	Mesh     []string
}

// Server 是中继服务端，区域中继与对等中继共用同一份实现。
type Server interface {
	Serve(ctx context.Context, ln net.Listener) error
	Close() error
}

// ClientConfig 是中继客户端配置。
type ClientConfig struct {
	Addr  string
	Token []byte
}

// Client 是中继客户端连接。
type Client interface {
	Connect(ctx context.Context) error
	Send(ctx context.Context, dst proto.NodeKey, frame []byte) error
	Recv(ctx context.Context) (proto.NodeKey, []byte, error)
	Close() error
}

// NewServer 构造中继服务端。
func NewServer(cfg ServerConfig, v Verifier) (Server, error) { panic("not implemented") }

// NewClient 构造中继客户端。
func NewClient(cfg ClientConfig) (Client, error) { panic("not implemented") }
