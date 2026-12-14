package token

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"sdwan/internal/proto"
)

func newKeypair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return pub, priv
}

func nodeKey(b byte) proto.NodeKey {
	var k proto.NodeKey
	k[0] = b
	return k
}

func TestSignerVerifierRoundTrip(t *testing.T) {
	pub, priv := newKeypair(t)
	s, v := NewSigner(priv), NewVerifier(pub)

	exp := time.Now().Add(15 * time.Minute)
	tok, err := s.Sign(nodeKey(9), 7, exp)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	node, netID, err := v.Verify(tok, time.Now())
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if node != nodeKey(9) || netID != 7 {
		t.Fatalf("node/netID = %x/%d", node[0], netID)
	}
}

func TestVerifyAcceptsSeed(t *testing.T) {
	pub, priv := newKeypair(t)
	s := NewSigner(priv.Seed())
	tok, err := s.Sign(nodeKey(1), 1, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if _, _, err := NewVerifier(pub).Verify(tok, time.Now()); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestVerifyRejectsExpired(t *testing.T) {
	pub, priv := newKeypair(t)
	tok, err := NewSigner(priv).Sign(nodeKey(1), 1, time.Now().Add(-time.Second))
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if _, _, err := NewVerifier(pub).Verify(tok, time.Now()); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("err = %v, want ErrTokenExpired", err)
	}
}

func TestVerifyRejectsTampered(t *testing.T) {
	pub, priv := newKeypair(t)
	tok, err := NewSigner(priv).Sign(nodeKey(1), 1, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	tok[1] ^= 0xff // 改节点公钥
	if _, _, err := NewVerifier(pub).Verify(tok, time.Now()); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("err = %v, want ErrBadSignature", err)
	}
}

func TestVerifyRejectsForeignKey(t *testing.T) {
	_, priv := newKeypair(t)
	otherPub, _ := newKeypair(t)
	tok, err := NewSigner(priv).Sign(nodeKey(1), 1, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if _, _, err := NewVerifier(otherPub).Verify(tok, time.Now()); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("err = %v, want ErrBadSignature", err)
	}
}

func TestVerifyRejectsMalformed(t *testing.T) {
	pub, _ := newKeypair(t)
	v := NewVerifier(pub)
	if _, _, err := v.Verify([]byte{1, 2, 3}, time.Now()); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("短令牌 err = %v", err)
	}

	_, priv := newKeypair(t)
	tok, err := NewSigner(priv).Sign(nodeKey(1), 1, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	tok[0] = 9
	if _, _, err := v.Verify(tok, time.Now()); !errors.Is(err, ErrUnsupportedVer) {
		t.Fatalf("版本 err = %v", err)
	}
}

func TestConstructorsPanicOnBadKey(t *testing.T) {
	for _, fn := range []func(){func() { NewSigner([]byte{1}) }, func() { NewVerifier([]byte{1}) }} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("非法密钥长度应 panic")
				}
			}()
			fn()
		}()
	}
}
