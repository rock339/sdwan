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
