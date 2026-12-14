package relay

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"time"

	"sdwan/internal/proto"
)

type client struct {
	cfg ClientConfig

	mu     sync.Mutex
	conn   net.Conn
	closed bool
}

// NewClient 构造中继客户端；连接在 Connect 中建立。
func NewClient(cfg ClientConfig) (Client, error) {
	if cfg.Addr == "" || len(cfg.Token) == 0 {
		return nil, ErrAuthFailed
	}
	return &client{cfg: cfg}, nil
}

// Connect 建立 TLS/TCP 连接并完成令牌认证。
func (c *client) Connect(ctx context.Context) error {
	dialer := net.Dialer{Timeout: authTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", c.cfg.Addr)
	if err != nil {
		return err
	}

	if err := writeFrame(conn, Frame{Type: FrameClientAuth, Payload: c.cfg.Token}); err != nil {
		_ = conn.Close()
		return err
	}

	_ = conn.SetReadDeadline(time.Now().Add(authTimeout))
	f, err := readFrame(conn)
	if err != nil || f.Type != FrameAuthOK {
		_ = conn.Close()
		return ErrAuthFailed
	}
	_ = conn.SetReadDeadline(time.Time{})

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = conn.Close()
		return ErrClosed
	}
	c.conn = conn
	c.mu.Unlock()
	return nil
}

// Send 把隧道帧按目的公钥交给中继转发。
func (c *client) Send(ctx context.Context, dst proto.NodeKey, frame []byte) error {
	data, err := appendEnvelopeFrame(FrameSend, dst[:], frame)
	if err != nil {
		return err
	}
	conn := c.connOrNil()
	if conn == nil {
		return ErrClosed
	}
	// 发送超时统一取 writeTimeout；ctx 只用于提前取消（下面显式检查）。
	if err := ctx.Err(); err != nil {
		return err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, err = conn.Write(data)
	return err
}

// Recv 读取一条来自对端的隧道帧；心跳与 PeerGone 在内部消化。
func (c *client) Recv(ctx context.Context) (proto.NodeKey, []byte, error) {
	conn := c.connOrNil()
	if conn == nil {
		return proto.NodeKey{}, nil, ErrClosed
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetReadDeadline(dl)
	}

	for {
		f, err := readFrame(conn)
		if err != nil {
			if ctx.Err() != nil {
				return proto.NodeKey{}, nil, ctx.Err()
			}
			var ne net.Error
			if _, hasDeadline := ctx.Deadline(); hasDeadline && errors.As(err, &ne) && ne.Timeout() {
				return proto.NodeKey{}, nil, context.DeadlineExceeded
			}
			return proto.NodeKey{}, nil, err
		}

		switch f.Type {
		case FrameRecv:
			if len(f.Payload) < keyLen {
				return proto.NodeKey{}, nil, ErrShortFrame
			}
			src, frame := f.Payload[:keyLen], f.Payload[keyLen:]
			var key proto.NodeKey
			copy(key[:], src)
			return key, frame, nil
		case FramePing:
			_ = c.write(ctx, Frame{Type: FramePong})
		case FramePeerGone, FramePeerPresent, FrameAuthOK:
			continue
		case FrameClose:
			return proto.NodeKey{}, nil, ErrClosed
		}
	}
}

// SendHome 声明归属中继区域，供服务端做 home 选择。
func (c *client) SendHome(ctx context.Context, region uint32) error {
	var body [4]byte
	binary.BigEndian.PutUint32(body[:], region)
	return c.write(ctx, Frame{Type: FrameNoteHome, Payload: body[:]})
}

// Ping 发送心跳，用于中继链路保活与 RTT 采样。
func (c *client) Ping(ctx context.Context) error {
	return c.write(ctx, Frame{Type: FramePing})
}

func (c *client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
	}
	return nil
}

func (c *client) write(ctx context.Context, f Frame) error {
	conn := c.connOrNil()
	if conn == nil {
		return ErrClosed
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetWriteDeadline(dl)
	}
	return writeFrame(conn, f)
}

func (c *client) connOrNil() net.Conn {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn
}

func writeFrame(conn net.Conn, f Frame) error {
	data, err := encodeFrame(f)
	if err != nil {
		return err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, err = conn.Write(data)
	return err
}
