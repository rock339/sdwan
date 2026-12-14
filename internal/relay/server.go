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

// 服务端错误。
var (
	ErrAuthFailed = errors.New("relay: authentication failed")
	ErrClosed     = errors.New("relay: closed")
)

const (
	authTimeout  = 10 * time.Second
	writeTimeout = 10 * time.Second
)

type server struct {
	cfg      ServerConfig
	verifier Verifier

	mu     sync.RWMutex
	conns  map[proto.NodeKey]*serverConn
	closed bool
	ln     net.Listener
	wg     sync.WaitGroup
}

type serverConn struct {
	conn  net.Conn
	node  proto.NodeKey
	netID uint32
	home  uint32

	mu sync.Mutex
}

// NewServer 构造中继服务端。RegionID 与 Mesh 用于同区一跳与路由，
// 本阶段只实现同区单跳：跨区转发需 T7.3 的 mesh 链路。
func NewServer(cfg ServerConfig, v Verifier) (Server, error) {
	if v == nil {
		return nil, ErrAuthFailed
	}
	return &server{cfg: cfg, verifier: v, conns: make(map[proto.NodeKey]*serverConn)}, nil
}

// Serve 接受 TLS/TCP 连接直到 ctx 取消。
func (s *server) Serve(ctx context.Context, ln net.Listener) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.ln = ln
	s.mu.Unlock()

	go func() {
		<-ctx.Done()
		_ = s.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handle(conn)
		}()
	}
}

func (s *server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	ln := s.ln
	conns := make([]*serverConn, 0, len(s.conns))
	for _, c := range s.conns {
		conns = append(conns, c)
	}
	s.conns = make(map[proto.NodeKey]*serverConn)
	s.mu.Unlock()

	if ln != nil {
		_ = ln.Close()
	}
	for _, c := range conns {
		_ = c.conn.Close()
	}
	s.wg.Wait()
	return nil
}

func (s *server) handle(conn net.Conn) {
	peer, err := s.authenticate(conn)
	if err != nil {
		_ = conn.Close()
		return
	}
	defer func() {
		s.unregister(peer)
		_ = conn.Close()
	}()

	for {
		f, err := readFrame(conn)
		if err != nil {
			return
		}
		switch f.Type {
		case FrameSend, FrameForward:
			dst, frame, err := decodeEnvelope(f.Payload)
			if err != nil {
				return
			}
			s.forward(peer, dst, frame)
		case FramePing:
			_ = peer.write(Frame{Type: FramePong})
		case FrameNoteHome:
			if len(f.Payload) == 4 {
				peer.home = binary.BigEndian.Uint32(f.Payload)
			}
		case FrameClose:
			return
		}
	}
}

// authenticate 读取 ClientAuth 并用 control 签发的令牌离线验签。
func (s *server) authenticate(conn net.Conn) (*serverConn, error) {
	_ = conn.SetReadDeadline(time.Now().Add(authTimeout))
	f, err := readFrame(conn)
	if err != nil {
		return nil, err
	}
	if f.Type != FrameClientAuth {
		return nil, ErrAuthFailed
	}
	node, netID, err := s.verifier.Verify(f.Payload, time.Now())
	if err != nil {
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Time{})

	peer := &serverConn{conn: conn, node: node, netID: netID}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ErrClosed
	}
	if old := s.conns[node]; old != nil {
		_ = old.conn.Close() // 同节点重连：顶掉旧连接
	}
	s.conns[node] = peer
	s.mu.Unlock()

	if err := peer.write(Frame{Type: FrameAuthOK}); err != nil {
		s.unregister(peer)
		return nil, err
	}
	return peer, nil
}

// forward 按目的公钥一跳转发；目标不在线时回报 PeerGone。
func (s *server) forward(from *serverConn, dst []byte, frame []byte) {
	var key proto.NodeKey
	copy(key[:], dst)

	s.mu.RLock()
	target := s.conns[key]
	s.mu.RUnlock()

	if target == nil || target.netID != from.netID {
		_ = from.write(Frame{Type: FramePeerGone, Payload: encodeNode(dst)})
		return
	}

	data, err := appendEnvelopeFrame(FrameRecv, from.node[:], frame)
	if err != nil {
		return
	}
	if err := target.writeRaw(data); err != nil {
		_ = from.write(Frame{Type: FramePeerGone, Payload: encodeNode(dst)})
	}
}

func (s *server) unregister(peer *serverConn) {
	s.mu.Lock()
	if s.conns[peer.node] == peer {
		delete(s.conns, peer.node)
	}
	s.mu.Unlock()
}

// write 串行化同一连接的写。
func (p *serverConn) write(f Frame) error {
	data, err := encodeFrame(f)
	if err != nil {
		return err
	}
	return p.writeRaw(data)
}

// writeRaw 写入已编码好的帧数据。
func (p *serverConn) writeRaw(data []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	_ = p.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, err := p.conn.Write(data)
	return err
}
