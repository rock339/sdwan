package token

import (
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"time"

	"sdwan/internal/proto"
)

// 令牌格式：ver(1) ‖ node_pub(32) ‖ net_id(4) ‖ exp_unix(8) ‖ sig(64)。
// relay 只需公钥即可离线验签，因此可以无状态扩容。
const (
	tokenVersion = 1
	headerLen    = 1 + 32 + 4 + 8
	sigLen       = ed25519.SignatureSize
	tokenLen     = headerLen + sigLen
)

// 令牌错误。
var (
	ErrInvalidToken   = errors.New("token: malformed token")
	ErrUnsupportedVer = errors.New("token: unsupported token version")
	ErrBadSignature   = errors.New("token: bad signature")
	ErrTokenExpired   = errors.New("token: token expired")
	ErrInvalidKeySize = errors.New("token: invalid key size")
)

type signer struct {
	priv ed25519.PrivateKey
}

type verifier struct {
	pub ed25519.PublicKey
}

// NewSigner 用 Ed25519 私钥构造签发器；接受 32B 种子或 64B 私钥。
func NewSigner(priv []byte) Signer {
	switch len(priv) {
	case ed25519.SeedSize:
		return &signer{priv: ed25519.NewKeyFromSeed(priv)}
	case ed25519.PrivateKeySize:
		return &signer{priv: append(ed25519.PrivateKey(nil), priv...)}
	default:
		panic(ErrInvalidKeySize.Error())
	}
}

// NewVerifier 用 Ed25519 公钥构造验证器。
func NewVerifier(pub []byte) Verifier {
	if len(pub) != ed25519.PublicKeySize {
		panic(ErrInvalidKeySize.Error())
	}
	return &verifier{pub: append(ed25519.PublicKey(nil), pub...)}
}

// Sign 为 (节点, 网络, 过期时间) 签发令牌。
func (s *signer) Sign(node proto.NodeKey, netID uint32, exp time.Time) ([]byte, error) {
	out := make([]byte, tokenLen)
	out[0] = tokenVersion
	copy(out[1:33], node[:])
	binary.BigEndian.PutUint32(out[33:37], netID)
	binary.BigEndian.PutUint64(out[37:45], uint64(exp.Unix()))

	sig := ed25519.Sign(s.priv, out[:headerLen])
	copy(out[headerLen:], sig)
	return out, nil
}

// Verify 校验令牌并返回节点公钥与网络 ID。
func (v *verifier) Verify(tok []byte, now time.Time) (proto.NodeKey, uint32, error) {
	var node proto.NodeKey

	if len(tok) != tokenLen {
		return node, 0, ErrInvalidToken
	}
	if tok[0] != tokenVersion {
		return node, 0, ErrUnsupportedVer
	}
	if !ed25519.Verify(v.pub, tok[:headerLen], tok[headerLen:]) {
		return node, 0, ErrBadSignature
	}

	copy(node[:], tok[1:33])
	netID := binary.BigEndian.Uint32(tok[33:37])
	exp := int64(binary.BigEndian.Uint64(tok[37:45]))
	if !now.Before(time.Unix(exp, 0)) {
		return node, 0, ErrTokenExpired
	}
	return node, netID, nil
}
