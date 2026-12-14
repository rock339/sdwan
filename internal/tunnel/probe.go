package tunnel

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net/netip"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/curve25519"
	"golang.org/x/crypto/hkdf"

	"sdwan/internal/proto"
)

// ProbeKeyLabel 是探测密钥的 HKDF 标签。
const ProbeKeyLabel = "SD-PROBE-v1"

// 探测报文长度。
const (
	probeTxIDLen  = 16
	probeBodyLen  = probeTxIDLen + 8
	probeReplyMin = probeBodyLen + 1 + 1 + 2
)

// 探测层错误。
var (
	ErrProbeKey     = errors.New("tunnel: invalid probe key")
	ErrProbePayload = errors.New("tunnel: malformed probe payload")
	ErrProbeFrame   = errors.New("tunnel: not a probe frame")
	ErrProbeAuth    = errors.New("tunnel: probe authentication failed")
	ErrProbeFamily  = errors.New("tunnel: unsupported probe address family")
)

// Probe 是 PROBE 报文内容。
type Probe struct {
	TxID      [probeTxIDLen]byte
	Timestamp int64
}

// ProbeReply 是 PROBE_REPLY 报文内容，Observed 是对端观测到的本端源地址。
type ProbeReply struct {
	TxID      [probeTxIDLen]byte
	Observed  proto.Endpoint
	Timestamp int64
}

// ProbeKey 由静态-静态 ECDH 派生探测密钥，与会话密钥分离：
// K_probe = HKDF(X25519(node_priv, peer_node_pub), "SD-PROBE-v1", 32B)。
func ProbeKey(nodePriv, peerPub proto.NodeKey) ([]byte, error) {
	shared, err := curve25519.X25519(nodePriv[:], peerPub[:])
	if err != nil {
		return nil, ErrProbeKey
	}
	key := make([]byte, 32)
	reader := hkdf.New(newBLAKE2s, shared, nil, []byte(ProbeKeyLabel))
	if _, err := io.ReadFull(reader, key); err != nil {
		return nil, ErrProbeKey
	}
	return key, nil
}

// SealProbe 生成一帧 PROBE。txid 同时决定 nonce，双方按 txid 去重。
func SealProbe(key []byte, self, peer proto.NodeKey, txid [probeTxIDLen]byte, ts int64) ([]byte, error) {
	plaintext := make([]byte, probeBodyLen)
	copy(plaintext[:probeTxIDLen], txid[:])
	binary.BigEndian.PutUint64(plaintext[probeTxIDLen:], uint64(ts))

	return sealProbeFrame(key, FrameProbe, self, peer, binary.BigEndian.Uint64(txid[:8]), plaintext)
}

// OpenProbe 校验并解析 PROBE。
func OpenProbe(key []byte, self, peer proto.NodeKey, wire []byte) (Probe, error) {
	var msg Probe
	body, err := openProbeFrame(key, FrameProbe, self, peer, wire)
	if err != nil {
		return msg, err
	}
	if len(body) != probeBodyLen {
		return msg, ErrProbePayload
	}
	copy(msg.TxID[:], body[:probeTxIDLen])
	msg.Timestamp = int64(binary.BigEndian.Uint64(body[probeTxIDLen:]))
	return msg, nil
}

// SealProbeReply 生成一帧 PROBE_REPLY，携带观测到的源地址。
func SealProbeReply(key []byte, self, peer proto.NodeKey, txid [probeTxIDLen]byte, observed proto.Endpoint, ts int64) ([]byte, error) {
	plaintext := make([]byte, 0, probeBodyLen+24)
	plaintext = append(plaintext, txid[:]...)
	var num [8]byte
	binary.BigEndian.PutUint64(num[:], uint64(ts))
	plaintext = append(plaintext, num[:]...)
	plaintext = appendEndpoint(plaintext, observed)

	return sealProbeFrame(key, FrameProbeReply, self, peer, binary.BigEndian.Uint64(txid[:8]), plaintext)
}

// OpenProbeReply 校验并解析 PROBE_REPLY。
func OpenProbeReply(key []byte, self, peer proto.NodeKey, wire []byte) (ProbeReply, error) {
	var msg ProbeReply
	body, err := openProbeFrame(key, FrameProbeReply, self, peer, wire)
	if err != nil {
		return msg, err
	}
	if len(body) < probeReplyMin {
		return msg, ErrProbePayload
	}
	copy(msg.TxID[:], body[:probeTxIDLen])
	msg.Timestamp = int64(binary.BigEndian.Uint64(body[probeTxIDLen:probeBodyLen]))

	ep, err := decodeEndpoint(body[probeBodyLen:])
	if err != nil {
		return msg, err
	}
	msg.Observed = ep
	return msg, nil
}

func sealProbeFrame(key []byte, typ FrameType, self, peer proto.NodeKey, counter uint64, plaintext []byte) ([]byte, error) {
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, ErrProbeKey
	}
	hdr, err := MarshalHeader(Frame{Type: typ, Counter: counter})
	if err != nil {
		return nil, err
	}
	nonce := Nonce(counter)
	return aead.Seal(hdr, nonce[:], plaintext, probeAAD(hdr, self, peer)), nil
}

func openProbeFrame(key []byte, want FrameType, self, peer proto.NodeKey, wire []byte) ([]byte, error) {
	f, err := ParseHeader(wire)
	if err != nil {
		return nil, err
	}
	if f.Type != want {
		return nil, ErrProbeFrame
	}
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, ErrProbeKey
	}
	nonce := Nonce(f.Counter)
	body, err := aead.Open(nil, nonce[:], f.Payload, probeAAD(wire[:HeaderLen], self, peer))
	if err != nil {
		return nil, ErrProbeAuth
	}
	return body, nil
}

// probeAAD 绑定双方公钥：按字典序拼接，使收发两侧可算出同一 AAD。
func probeAAD(header []byte, a, b proto.NodeKey) []byte {
	first, second := a, b
	if bytes.Compare(first[:], second[:]) > 0 {
		first, second = second, first
	}
	out := make([]byte, 0, len(header)+64)
	out = append(out, header...)
	out = append(out, first[:]...)
	out = append(out, second[:]...)
	return out
}

// appendEndpoint 编码地址族 + 地址 + 端口。
func appendEndpoint(dst []byte, ep proto.Endpoint) []byte {
	if ep.Family == proto.FamilyV6 && ep.Addr.Is6() {
		dst = append(dst, byte(proto.FamilyV6))
		a := ep.Addr.As16()
		dst = append(dst, a[:]...)
	} else {
		dst = append(dst, byte(proto.FamilyV4))
		a := ep.Addr.As4()
		dst = append(dst, a[:]...)
	}
	var port [2]byte
	binary.BigEndian.PutUint16(port[:], ep.Port)
	return append(dst, port[:]...)
}

// decodeEndpoint 解码 appendEndpoint 的输出。
func decodeEndpoint(b []byte) (proto.Endpoint, error) {
	var ep proto.Endpoint
	if len(b) < 1 {
		return ep, ErrProbePayload
	}
	switch proto.Family(b[0]) {
	case proto.FamilyV4:
		if len(b) != 1+4+2 {
			return ep, ErrProbePayload
		}
		var a [4]byte
		copy(a[:], b[1:5])
		ep.Family = proto.FamilyV4
		ep.Addr = netip.AddrFrom4(a)
		ep.Port = binary.BigEndian.Uint16(b[5:7])
	case proto.FamilyV6:
		if len(b) != 1+16+2 {
			return ep, ErrProbePayload
		}
		var a [16]byte
		copy(a[:], b[1:17])
		ep.Family = proto.FamilyV6
		ep.Addr = netip.AddrFrom16(a)
		ep.Port = binary.BigEndian.Uint16(b[17:19])
	default:
		return ep, ErrProbeFamily
	}
	return ep, nil
}
