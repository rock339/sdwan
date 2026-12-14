// Package token 签发与验证中继短期令牌（Ed25519），让 relay 可离线验签。
package token

import (
	"time"

	"sdwan/internal/proto"
)

// Signer 由 control 持有，用于签发令牌。
type Signer interface {
	Sign(node proto.NodeKey, netID uint32, exp time.Time) ([]byte, error)
}

// Verifier 由 relay 持有，用于离线验证令牌。
type Verifier interface {
	Verify(tok []byte, now time.Time) (proto.NodeKey, uint32, error)
}

// NewSigner 用私钥构造签发器。
func NewSigner(priv []byte) Signer { panic("not implemented") }

// NewVerifier 用公钥构造验证器。
func NewVerifier(pub []byte) Verifier { panic("not implemented") }
