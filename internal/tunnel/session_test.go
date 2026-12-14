package tunnel

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/crypto/curve25519"

	"sdwan/internal/proto"
)

// testKey 生成可复现的 X25519 私钥。
func testKey(seed byte) proto.NodeKey {
	var k proto.NodeKey
	for i := range k {
		k[i] = seed + byte(i)
	}
	return k
}

func mustPub(tb testing.TB, priv proto.NodeKey) proto.NodeKey {
	tb.Helper()
	pub, err := curve25519.X25519(priv[:], curve25519.Basepoint)
	if err != nil {
		tb.Fatalf("derive pub: %v", err)
	}
	var out proto.NodeKey
	copy(out[:], pub)
	return out
}

// handshakePair 完成一次完整 IK 握手，返回双方公钥与两个方向已就绪的会话。
func handshakePair(t *testing.T) (inPub, resPub proto.NodeKey, in, res *session) {
	t.Helper()
	ctx := context.Background()

	inPriv, resPriv := testKey(1), testKey(9)
	inPub, resPub = mustPub(t, inPriv), mustPub(t, resPriv)

	hi := NewHandshaker(inPriv)
	hr := NewHandshaker(resPriv)

	msg1, err := hi.Initiate(ctx, resPub)
	if err != nil {
		t.Fatalf("Initiate: %v", err)
	}
	msg2, err := hr.Respond(ctx, inPub, msg1)
	if err != nil {
		t.Fatalf("Respond: %v", err)
	}
	si, err := hi.Finish(ctx, resPub, msg2)
	if err != nil {
		t.Fatalf("Finish(initiator): %v", err)
	}
	sr, err := hr.Finish(ctx, inPub, nil)
	if err != nil {
		t.Fatalf("Finish(responder): %v", err)
	}
	return inPub, resPub, si.(*session), sr.(*session)
}

func TestHandshakeProducesMatchingKeyID(t *testing.T) {
	_, _, in, res := handshakePair(t)
	if in.KeyID() != res.KeyID() {
		t.Fatalf("key id 不一致: %d vs %d", in.KeyID(), res.KeyID())
	}
	if in.KeyID() == 0 {
		t.Fatal("key id 不应为 0")
	}
	if in.Stats().Established.IsZero() {
		t.Fatal("Established 未设置")
	}
}

func TestSessionBidirectional(t *testing.T) {
	inPub, resPub, in, res := handshakePair(t)

	wire, err := in.Seal(resPub, []byte("ping"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if len(wire) != HeaderLen+len("ping")+TagLen {
		t.Fatalf("wire len = %d", len(wire))
	}
	pt, err := res.Open(inPub, wire)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !bytes.Equal(pt, []byte("ping")) {
		t.Fatalf("plaintext = %q", pt)
	}

	back, err := res.Seal(inPub, []byte("pong"))
	if err != nil {
		t.Fatalf("Seal back: %v", err)
	}
	pt, err = in.Open(resPub, back)
	if err != nil {
		t.Fatalf("Open back: %v", err)
	}
	if !bytes.Equal(pt, []byte("pong")) {
		t.Fatalf("plaintext = %q", pt)
	}

	if in.Stats().PacketsSent != 1 || res.Stats().PacketsRecv != 1 {
		t.Fatalf("stats = %+v / %+v", in.Stats(), res.Stats())
	}
}

func TestSessionRejectsTamperedCiphertext(t *testing.T) {
	inPub, resPub, in, res := handshakePair(t)
	wire, err := in.Seal(resPub, []byte("payload"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	wire[len(wire)-1] ^= 0xff
	if _, err := res.Open(inPub, wire); !errors.Is(err, ErrAuth) {
		t.Fatalf("err = %v, want ErrAuth", err)
	}
}

func TestSessionRejectsWrongDestination(t *testing.T) {
	inPub, _, in, res := handshakePair(t)
	var other proto.NodeKey
	other[0] = 0x42

	wire, err := in.Seal(other, []byte("payload"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if _, err := res.Open(inPub, wire); !errors.Is(err, ErrAuth) {
		t.Fatalf("err = %v, want ErrAuth（AAD 绑定 dst 失败）", err)
	}
}

func TestSessionRejectsReplay(t *testing.T) {
	inPub, resPub, in, res := handshakePair(t)
	wire, err := in.Seal(resPub, []byte("once"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if _, err := res.Open(inPub, wire); err != nil {
		t.Fatalf("首次 Open: %v", err)
	}
	if _, err := res.Open(inPub, wire); !errors.Is(err, ErrReplay) {
		t.Fatalf("err = %v, want ErrReplay", err)
	}
	if got := res.Stats().ReplayDrops; got != 1 {
		t.Fatalf("ReplayDrops = %d, want 1", got)
	}
}

func TestSessionRejectsForeignKeyID(t *testing.T) {
	_, _, in, _ := handshakePair(t)
	_, resPub2, _, res2 := handshakePair(t)

	wire, err := in.Seal(resPub2, []byte("payload"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if _, err := res2.Open(resPub2, wire); !errors.Is(err, ErrSessionMismatch) {
		t.Fatalf("err = %v, want ErrSessionMismatch", err)
	}
}

func TestSessionClose(t *testing.T) {
	inPub, resPub, in, res := handshakePair(t)
	wire, err := in.Seal(resPub, []byte("payload"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	if err := res.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := res.Open(inPub, wire); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("Open err = %v, want ErrSessionClosed", err)
	}
	if _, err := res.Seal(inPub, []byte("x")); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("Seal err = %v, want ErrSessionClosed", err)
	}
}

func TestSessionHardLimits(t *testing.T) {
	_, resPub, in, _ := handshakePair(t)

	in.mu.Lock()
	in.sendCounter = HardRekeyPackets
	in.mu.Unlock()
	if _, err := in.Seal(resPub, []byte("x")); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("包数硬阈值 err = %v, want ErrSessionExpired", err)
	}

	in.mu.Lock()
	in.sendCounter = 0
	in.established = time.Now().Add(-HardRekeyAge - time.Second)
	in.mu.Unlock()
	if _, err := in.Seal(resPub, []byte("x")); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("时长硬阈值 err = %v, want ErrSessionExpired", err)
	}
	if !in.expired() {
		t.Fatal("expired() 应为 true")
	}
}

func TestSessionSoftRekeyThreshold(t *testing.T) {
	_, _, in, _ := handshakePair(t)
	if in.needsRekey() {
		t.Fatal("新会话不应触发软重密钥")
	}
	in.mu.Lock()
	in.sendCounter = SoftRekeyPackets
	in.mu.Unlock()
	if !in.needsRekey() {
		t.Fatal("到达软阈值应触发重密钥")
	}
	if in.expired() {
		t.Fatal("软阈值不应视为过期")
	}
}

func TestHandshakeRejectsReplayedInit(t *testing.T) {
	ctx := context.Background()
	inPriv, resPriv := testKey(3), testKey(11)
	inPub, resPub := mustPub(t, inPriv), mustPub(t, resPriv)

	msg1, err := NewHandshaker(inPriv).Initiate(ctx, resPub)
	if err != nil {
		t.Fatalf("Initiate: %v", err)
	}
	hr := NewHandshaker(resPriv)
	if _, err := hr.Respond(ctx, inPub, msg1); err != nil {
		t.Fatalf("Respond: %v", err)
	}
	if _, err := hr.Respond(ctx, inPub, msg1); !errors.Is(err, ErrReplayHandshake) {
		t.Fatalf("err = %v, want ErrReplayHandshake", err)
	}
}

func TestHandshakeRejectsPrologueMismatch(t *testing.T) {
	ctx := context.Background()
	inPriv, resPriv := testKey(5), testKey(13)
	inPub := mustPub(t, inPriv)
	wrongPeer := mustPub(t, resPriv)

	msg1, err := NewHandshaker(inPriv).Initiate(ctx, wrongPeer)
	if err != nil {
		t.Fatalf("Initiate: %v", err)
	}
	// 响应方认为发起方是另一把公钥，prologue 不一致，握手必须失败。
	var impostor proto.NodeKey
	impostor[0] = 0x99
	if _, err := NewHandshaker(resPriv).Respond(ctx, impostor, msg1); err == nil {
		t.Fatal("prologue 不一致必须失败")
	}
	_ = inPub
}

func TestCheckHandshakeTime(t *testing.T) {
	now := time.Now().Unix()
	good := make([]byte, 8)
	putUint64(good, uint64(now))
	if err := checkHandshakeTime(good); err != nil {
		t.Fatalf("当前时间戳应通过: %v", err)
	}

	stale := make([]byte, 8)
	putUint64(stale, uint64(now-int64(HandshakeClockSkew/time.Second)-1))
	if err := checkHandshakeTime(stale); !errors.Is(err, ErrStaleHandshake) {
		t.Fatalf("err = %v, want ErrStaleHandshake", err)
	}

	if err := checkHandshakeTime([]byte{1, 2}); !errors.Is(err, ErrBadHandshakePayload) {
		t.Fatalf("err = %v, want ErrBadHandshakePayload", err)
	}
}

func putUint64(b []byte, v uint64) {
	for i := 7; i >= 0; i-- {
		b[i] = byte(v)
		v >>= 8
	}
}
