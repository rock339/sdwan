package control

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"time"

	"sdwan/internal/netmap"
	"sdwan/internal/proto"
)

// 控制帧封装：1B 类型 + 4B 大端长度 + 载荷。
const (
	frameHeaderLen = 5
	maxFrameLen    = 4 << 20
)

// AUTH 与帧编解码相关错误。
var (
	ErrShortFrame       = errors.New("control: truncated frame")
	ErrFrameTooLarge    = errors.New("control: frame exceeds limit")
	ErrBadAuthPayload   = errors.New("control: malformed auth payload")
	ErrUnsupportedAuth  = errors.New("control: unsupported auth version")
	ErrStaleAuth        = errors.New("control: auth timestamp out of window")
	ErrAuthRejected     = errors.New("control: authentication rejected")
	ErrInvalidSignature = errors.New("control: invalid signature")
	ErrReplayedAuth     = errors.New("control: replayed auth nonce")
)

const (
	// AuthVersion 是 AUTH 帧版本。
	AuthVersion uint16 = 1
	// AuthClockSkew 是 AUTH 时间戳允许的偏差。
	AuthClockSkew = 300 * time.Second
	// authNonceLen 是随机挑战串长度。
	authNonceLen = 16

	authLabel   = "SD-AUTH-v1"
	keyRotLabel = "SD-KEY-v1"

	// authLen 是 AUTH 载荷固定长度。
	authLen = 2 + 4 + 4 + 8 + authNonceLen + 32 + 32 + 8 + ed25519.SignatureSize
)

// GENERAL 帧的子类型。
const (
	GeneralAuthError byte = 1
	GeneralHomeRelay byte = 2
	GeneralProbe     byte = 3
)

// authRequest 是 AUTH 帧的内容。NetID 由 ClientConfig.Network 解析而来。
type authRequest struct {
	Version   uint16
	Caps      uint32
	NetID     uint32
	Timestamp int64
	Nonce     [authNonceLen]byte
	Machine   proto.MachineKey
	Node      proto.NodeKey
	NetmapVer uint64
	Signature []byte
}

// signedBytes 返回被签名的规范字节串（不含签名本身）。
func (a authRequest) signedBytes() []byte {
	out := make([]byte, 0, len(authLabel)+authLen-ed25519.SignatureSize)
	out = append(out, authLabel...)
	var num [8]byte
	binary.BigEndian.PutUint16(num[:2], a.Version)
	out = append(out, num[:2]...)
	binary.BigEndian.PutUint32(num[:4], a.Caps)
	out = append(out, num[:4]...)
	binary.BigEndian.PutUint32(num[:4], a.NetID)
	out = append(out, num[:4]...)
	binary.BigEndian.PutUint64(num[:8], uint64(a.Timestamp))
	out = append(out, num[:8]...)
	out = append(out, a.Nonce[:]...)
	out = append(out, a.Machine[:]...)
	out = append(out, a.Node[:]...)
	binary.BigEndian.PutUint64(num[:8], a.NetmapVer)
	out = append(out, num[:8]...)
	return out
}

func (a *authRequest) sign(priv ed25519.PrivateKey) {
	a.Signature = ed25519.Sign(priv, a.signedBytes())
}

// verify 校验签名，返回发送方机器公钥。
func (a authRequest) verify() error {
	if len(a.Signature) != ed25519.SignatureSize {
		return ErrBadAuthPayload
	}
	if !ed25519.Verify(ed25519.PublicKey(a.Machine[:]), a.signedBytes(), a.Signature) {
		return ErrInvalidSignature
	}
	return nil
}

func encodeAuth(a authRequest) []byte {
	out := make([]byte, authLen)
	binary.BigEndian.PutUint16(out[0:2], a.Version)
	binary.BigEndian.PutUint32(out[2:6], a.Caps)
	binary.BigEndian.PutUint32(out[6:10], a.NetID)
	binary.BigEndian.PutUint64(out[10:18], uint64(a.Timestamp))
	copy(out[18:34], a.Nonce[:])
	copy(out[34:66], a.Machine[:])
	copy(out[66:98], a.Node[:])
	binary.BigEndian.PutUint64(out[98:106], a.NetmapVer)
	copy(out[106:], a.Signature)
	return out
}

func decodeAuth(b []byte) (authRequest, error) {
	var a authRequest
	if len(b) != authLen {
		return a, ErrBadAuthPayload
	}
	a.Version = binary.BigEndian.Uint16(b[0:2])
	a.Caps = binary.BigEndian.Uint32(b[2:6])
	a.NetID = binary.BigEndian.Uint32(b[6:10])
	a.Timestamp = int64(binary.BigEndian.Uint64(b[10:18]))
	copy(a.Nonce[:], b[18:34])
	copy(a.Machine[:], b[34:66])
	copy(a.Node[:], b[66:98])
	a.NetmapVer = binary.BigEndian.Uint64(b[98:106])
	a.Signature = append([]byte(nil), b[106:]...)
	return a, nil
}

// newAuthRequest 生成一个带随机 nonce 的 AUTH 请求。
func newAuthRequest(netID uint32, machine ed25519.PrivateKey, node proto.NodeKey, version uint64) authRequest {
	pub := machine.Public().(ed25519.PublicKey)
	a := authRequest{
		Version:   AuthVersion,
		NetID:     netID,
		Timestamp: time.Now().Unix(),
		NetmapVer: version,
		Node:      node,
	}
	copy(a.Machine[:], pub)
	if _, err := rand.Read(a.Nonce[:]); err != nil {
		panic("control: crypto/rand unavailable: " + err.Error())
	}
	a.sign(machine)
	return a
}

// keyRotation 是节点密钥轮换请求：新节点公钥由机器密钥签名。
type keyRotation struct {
	Node      proto.NodeKey `json:"node"`
	Timestamp int64         `json:"ts"`
	Signature []byte        `json:"sig"`
}

func (k keyRotation) signedBytes() []byte {
	out := make([]byte, 0, len(keyRotLabel)+40)
	out = append(out, keyRotLabel...)
	out = append(out, k.Node[:]...)
	var num [8]byte
	binary.BigEndian.PutUint64(num[:], uint64(k.Timestamp))
	return append(out, num[:]...)
}

// generalBody 是 GENERAL 帧的 JSON 体。
type generalBody struct {
	Code    int    `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Region  uint32 `json:"region,omitempty"`
}

// relayTokenBody 是 RELAY_TOKEN 帧的 JSON 体。
type relayTokenBody struct {
	Token   []byte `json:"token"`
	Expires int64  `json:"exp"`
}

// encodeFrame 编码一帧。
func encodeFrame(f Frame) ([]byte, error) {
	if len(f.Payload) > maxFrameLen {
		return nil, ErrFrameTooLarge
	}
	out := make([]byte, frameHeaderLen+len(f.Payload))
	out[0] = byte(f.Type)
	binary.BigEndian.PutUint32(out[1:frameHeaderLen], uint32(len(f.Payload)))
	copy(out[frameHeaderLen:], f.Payload)
	return out, nil
}

// decodeFrame 解码一帧。
func decodeFrame(b []byte) (Frame, error) {
	if len(b) < frameHeaderLen {
		return Frame{}, ErrShortFrame
	}
	n := binary.BigEndian.Uint32(b[1:frameHeaderLen])
	if int(n) > len(b)-frameHeaderLen {
		return Frame{}, ErrShortFrame
	}
	if n > maxFrameLen {
		return Frame{}, ErrFrameTooLarge
	}
	return Frame{Type: FrameType(b[0]), Payload: b[frameHeaderLen : frameHeaderLen+int(n)]}, nil
}

// encodeUpdate 生成 NETMAP 帧载荷。
func encodeUpdate(u netmap.Update) ([]byte, error) { return json.Marshal(u) }

// decodeUpdate 解析 NETMAP 帧载荷。
func decodeUpdate(b []byte) (netmap.Update, error) {
	var u netmap.Update
	err := json.Unmarshal(b, &u)
	return u, err
}

// encodeGeneral 生成 GENERAL 帧载荷：子类型 + JSON 体。
func encodeGeneral(sub byte, body generalBody) ([]byte, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return append([]byte{sub}, raw...), nil
}

// decodeGeneral 解析 GENERAL 帧载荷。
func decodeGeneral(b []byte) (byte, generalBody, error) {
	var body generalBody
	if len(b) == 0 {
		return 0, body, ErrBadAuthPayload
	}
	if len(b) == 1 {
		return b[0], body, nil
	}
	err := json.Unmarshal(b[1:], &body)
	return b[0], body, err
}
