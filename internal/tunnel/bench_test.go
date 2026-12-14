package tunnel

import (
	"context"
	"testing"

	"sdwan/internal/proto"
)

func contextForBench() context.Context { return context.Background() }

// BenchmarkSealOpen 测纯密码学 + 帧编解码开销（不含 socket 与选路）。
func BenchmarkSealOpen(b *testing.B) {
	_, pubA, _, pubB, in, res := handshakeFixture(b)

	payload := make([]byte, 1200)
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		wire, err := in.Seal(pubB, payload)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := res.Open(pubA, wire); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkSealOpenInto 测热路径口径：加密/解密都复用调用方缓冲（零分配）。
// 与 BenchmarkSealOpen 的差值即为"每包两次 make"的 GC 成本。
func BenchmarkSealOpenInto(b *testing.B) {
	_, pubA, _, pubB, in, res := handshakeFixture(b)

	payload := make([]byte, 1200)
	wireBuf := make([]byte, 0, HeaderLen+len(payload)+TagLen)
	plainBuf := make([]byte, 0, len(payload))
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		wire, err := in.SealInto(wireBuf[:0], pubB, payload)
		if err != nil {
			b.Fatal(err)
		}
		wireBuf = wire[:0]

		plain, err := res.OpenInto(plainBuf[:0], pubA, wire)
		if err != nil {
			b.Fatal(err)
		}
		plainBuf = plain[:0]
	}
}

func handshakeFixture(tb testing.TB) (proto.NodeKey, proto.NodeKey, proto.NodeKey, proto.NodeKey, *session, *session) {
	tb.Helper()
	ctx := contextForBench()

	inPriv, resPriv := testKey(1), testKey(9)
	inPub, resPub := mustPub(tb, inPriv), mustPub(tb, resPriv)

	hi := NewHandshaker(inPriv)
	hr := NewHandshaker(resPriv)

	msg1, err := hi.Initiate(ctx, resPub)
	if err != nil {
		tb.Fatalf("Initiate: %v", err)
	}
	msg2, err := hr.Respond(ctx, inPub, msg1)
	if err != nil {
		tb.Fatalf("Respond: %v", err)
	}
	si, err := hi.Finish(ctx, resPub, msg2)
	if err != nil {
		tb.Fatalf("Finish(in): %v", err)
	}
	sr, err := hr.Finish(ctx, inPub, nil)
	if err != nil {
		tb.Fatalf("Finish(res): %v", err)
	}
	return inPriv, inPub, resPriv, resPub, si.(*session), sr.(*session)
}
