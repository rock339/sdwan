package tunnel

import (
	"encoding/binary"
	"errors"

	"sdwan/internal/proto"
)

// Version 是外层头的协议版本。
const Version uint8 = 1

const (
	magic0 = 'S'
	magic1 = 'D'

	offVersion    = 2
	offType       = 3
	offFlags      = 4
	offHeaderLen  = 5
	offReserved   = 6
	offKeyID      = 8
	offCounter    = 16
	offCiphertext = HeaderLen
)

// 帧编解码错误。调用方应丢弃整帧并计数，不做重试。
var (
	ErrShortFrame   = errors.New("tunnel: frame shorter than header")
	ErrBadMagic     = errors.New("tunnel: bad magic")
	ErrBadVersion   = errors.New("tunnel: unsupported version")
	ErrBadHeaderLen = errors.New("tunnel: bad header length")
	ErrBadFrameType = errors.New("tunnel: unknown frame type")
)

// valid 报告帧类型是否在本版本定义内。
func (t FrameType) valid() bool {
	switch t {
	case FrameData, FrameKeepAlive, FrameHSInit, FrameHSResp, FrameProbe, FrameProbeReply, FrameClose:
		return true
	}
	return false
}

// MarshalHeader 按 24B 格式编码外层头；载荷由调用方追加。
// 外层头不带目的公钥，目的公钥只出现在 AAD 中（见 AAD）。
func MarshalHeader(f Frame) ([]byte, error) {
	if !f.Type.valid() {
		return nil, ErrBadFrameType
	}
	hdr := make([]byte, HeaderLen)
	hdr[0] = magic0
	hdr[1] = magic1
	hdr[offVersion] = Version
	hdr[offType] = byte(f.Type)
	hdr[offFlags] = 0
	hdr[offHeaderLen] = byte(HeaderLen)
	binary.BigEndian.PutUint16(hdr[offReserved:offKeyID], 0)
	binary.BigEndian.PutUint64(hdr[offKeyID:offCounter], f.KeyID)
	binary.BigEndian.PutUint64(hdr[offCounter:offCiphertext], f.Counter)
	return hdr, nil
}

// ParseHeader 只解析外层头，Frame.Payload 直接引用 wire 的密文部分，不复制。
func ParseHeader(wire []byte) (Frame, error) {
	var f Frame
	if len(wire) < HeaderLen {
		return f, ErrShortFrame
	}
	if wire[0] != magic0 || wire[1] != magic1 {
		return f, ErrBadMagic
	}
	if wire[offVersion] != Version {
		return f, ErrBadVersion
	}
	if int(wire[offHeaderLen]) != HeaderLen {
		return f, ErrBadHeaderLen
	}
	f.Type = FrameType(wire[offType])
	if !f.Type.valid() {
		return f, ErrBadFrameType
	}
	f.KeyID = binary.BigEndian.Uint64(wire[offKeyID:offCounter])
	f.Counter = binary.BigEndian.Uint64(wire[offCounter:offCiphertext])
	f.Payload = wire[offCiphertext:]
	return f, nil
}

// MarshalFrame 编码握手/控制类明文帧（头 + 载荷）。
// 业务数据帧必须走 Session.Seal，不能使用本函数。
func MarshalFrame(f Frame) ([]byte, error) {
	hdr, err := MarshalHeader(f)
	if err != nil {
		return nil, err
	}
	return append(hdr, f.Payload...), nil
}

// AAD 返回 AEAD 附加认证数据：外层头 ‖ dst_node_pub。
// 目的公钥参与认证，恶意中继改投密文必然解密失败。
func AAD(header []byte, dst proto.NodeKey) []byte {
	out := make([]byte, 0, len(header)+len(dst))
	out = append(out, header...)
	out = append(out, dst[:]...)
	return out
}

// Nonce 由计数器生成 12B nonce：前 4B 为 0，后 8B 为 big-endian counter。
// 每个方向独立计数，绝不复用。
func Nonce(counter uint64) [12]byte {
	var n [12]byte
	binary.BigEndian.PutUint64(n[4:], counter)
	return n
}
