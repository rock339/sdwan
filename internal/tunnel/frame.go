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
	return AppendHeader(make([]byte, 0, HeaderLen), f)
}

// AppendHeader 把 24B 外层头追加到 dst，供"头+密文"一次分配的热路径使用。
func AppendHeader(dst []byte, f Frame) ([]byte, error) {
	if !f.Type.valid() {
		return nil, ErrBadFrameType
	}
	var hdr [HeaderLen]byte
	hdr[0] = magic0
	hdr[1] = magic1
	hdr[offVersion] = Version
	hdr[offType] = byte(f.Type)
	hdr[offFlags] = 0
	hdr[offHeaderLen] = byte(HeaderLen)
	binary.BigEndian.PutUint16(hdr[offReserved:offKeyID], 0)
	binary.BigEndian.PutUint64(hdr[offKeyID:offCounter], f.KeyID)
	binary.BigEndian.PutUint64(hdr[offCounter:offCiphertext], f.Counter)
	return append(dst, hdr[:]...), nil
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
	return AppendAAD(make([]byte, 0, len(header)+len(dst)), header, dst)
}

// AppendAAD 把"外层头 ‖ dst_pub"追加到 dst，便于用栈上数组避免每包分配。
func AppendAAD(dst, header []byte, dstKey proto.NodeKey) []byte {
	dst = append(dst, header...)
	return append(dst, dstKey[:]...)
}

// PeekType 只读外层头前 4 字节做快速分派，不校验完整头部。
// 用于接收热路径：先判断是探测帧还是会话帧，避免重复解析。
func PeekType(wire []byte) (FrameType, error) {
	if len(wire) < offType+1 {
		return 0, ErrShortFrame
	}
	if wire[0] != magic0 || wire[1] != magic1 {
		return 0, ErrBadMagic
	}
	if wire[offVersion] != Version {
		return 0, ErrBadVersion
	}
	t := FrameType(wire[offType])
	if !t.valid() {
		return 0, ErrBadFrameType
	}
	return t, nil
}

// Nonce 由计数器生成 12B nonce：前 4B 为 0，后 8B 为 big-endian counter。
// 每个方向独立计数，绝不复用。
func Nonce(counter uint64) [12]byte {
	var n [12]byte
	binary.BigEndian.PutUint64(n[4:], counter)
	return n
}
