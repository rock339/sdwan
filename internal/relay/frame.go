package relay

import (
	"encoding/binary"
	"errors"
	"io"
)

// 中继帧上限（终稿 §1.4：64 KiB）。
const (
	maxFrameLen    = 64 << 10
	frameHeaderLen = 5
	keyLen         = 32
)

// 帧编解码错误。
var (
	ErrShortFrame = errors.New("relay: truncated frame")
	ErrFrameLarge = errors.New("relay: frame exceeds 64KiB")
)

// encodeFrame 编码 1B 类型 + 4B 大端长度 + 载荷。
func encodeFrame(f Frame) ([]byte, error) {
	if len(f.Payload) > maxFrameLen {
		return nil, ErrFrameLarge
	}
	out := make([]byte, frameHeaderLen+len(f.Payload))
	out[0] = byte(f.Type)
	binary.BigEndian.PutUint32(out[1:frameHeaderLen], uint32(len(f.Payload)))
	copy(out[frameHeaderLen:], f.Payload)
	return out, nil
}

// readFrame 从连接读一帧；payload 为新分配的切片。
func readFrame(r io.Reader) (Frame, error) {
	var hdr [frameHeaderLen]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	n := binary.BigEndian.Uint32(hdr[1:])
	if n > maxFrameLen {
		return Frame{}, ErrFrameLarge
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return Frame{}, ErrShortFrame
	}
	return Frame{Type: FrameType(hdr[0]), Payload: payload}, nil
}

// decodeEnvelope 解析 Send/Forward 体。
func decodeEnvelope(payload []byte) ([]byte, []byte, error) {
	if len(payload) < keyLen {
		return nil, nil, ErrShortFrame
	}
	return payload[:keyLen], payload[keyLen:], nil
}

// appendEnvelopeFrame 一次分配编码"帧头 + 公钥 + 隧道帧"，
// 用于 Send/Forward/Recv 热路径，避免二次拷贝。
func appendEnvelopeFrame(typ FrameType, key, frame []byte) ([]byte, error) {
	if len(key) != keyLen {
		return nil, ErrShortFrame
	}
	if len(frame) > maxFrameLen-keyLen {
		return nil, ErrFrameLarge
	}
	out := make([]byte, frameHeaderLen+keyLen+len(frame))
	out[0] = byte(typ)
	binary.BigEndian.PutUint32(out[1:frameHeaderLen], uint32(keyLen+len(frame)))
	copy(out[frameHeaderLen:], key)
	copy(out[frameHeaderLen+keyLen:], frame)
	return out, nil
}

// encodeNode 编码单节点公钥帧体（PeerGone/PeerPresent）。
func encodeNode(node []byte) []byte { return append([]byte(nil), node...) }
