package tunnel

import (
	"bytes"
	"errors"
	"net/netip"
	"testing"

	"sdwan/internal/proto"
)

func TestProbeKeySymmetry(t *testing.T) {
	ka, kb := testKey(3), testKey(11)
	pubA, pubB := mustPub(t, ka), mustPub(t, kb)

	k1, err := ProbeKey(ka, pubB)
	if err != nil {
		t.Fatalf("ProbeKey(A,B): %v", err)
	}
	k2, err := ProbeKey(kb, pubA)
	if err != nil {
		t.Fatalf("ProbeKey(B,A): %v", err)
	}
	if !bytes.Equal(k1, k2) || len(k1) != 32 {
		t.Fatal("探测密钥必须双方一致且为 32B")
	}
}

func TestProbeRoundTrip(t *testing.T) {
	ka, kb := testKey(5), testKey(13)
	pubA, pubB := mustPub(t, ka), mustPub(t, kb)

	keyA, _ := ProbeKey(ka, pubB)
	keyB, _ := ProbeKey(kb, pubA)

	txid := [16]byte{1, 2, 3}
	wire, err := SealProbe(keyA, pubA, pubB, txid, 1700000000)
	if err != nil {
		t.Fatalf("SealProbe: %v", err)
	}
	if len(wire) != HeaderLen+probeBodyLen+TagLen {
		t.Fatalf("wire len = %d", len(wire))
	}

	msg, err := OpenProbe(keyB, pubB, pubA, wire)
	if err != nil {
		t.Fatalf("OpenProbe: %v", err)
	}
	if msg.TxID != txid || msg.Timestamp != 1700000000 {
		t.Fatalf("msg = %+v", msg)
	}
}

func TestProbeRejectsWrongPeer(t *testing.T) {
	ka, kb := testKey(7), testKey(17)
	other := testKey(29)
	pubA, pubB, pubOther := mustPub(t, ka), mustPub(t, kb), mustPub(t, other)

	keyA, _ := ProbeKey(ka, pubB)
	wire, err := SealProbe(keyA, pubA, pubB, [16]byte{9}, 1)
	if err != nil {
		t.Fatalf("SealProbe: %v", err)
	}

	// 用第三方的密钥解，必须失败。
	keyOther, _ := ProbeKey(other, pubA)
	if _, err := OpenProbe(keyOther, pubOther, pubA, wire); !errors.Is(err, ErrProbeAuth) {
		t.Fatalf("err = %v, want ErrProbeAuth", err)
	}
}

func TestProbeRejectsTampered(t *testing.T) {
	ka, kb := testKey(19), testKey(31)
	pubA, pubB := mustPub(t, ka), mustPub(t, kb)
	keyB, _ := ProbeKey(kb, pubA)

	wire, err := SealProbe(keyB, pubB, pubA, [16]byte{1}, 2)
	if err != nil {
		t.Fatalf("SealProbe: %v", err)
	}
	wire[len(wire)-1] ^= 0xff
	if _, err := OpenProbe(keyB, pubB, pubA, wire); !errors.Is(err, ErrProbeAuth) {
		t.Fatalf("err = %v, want ErrProbeAuth", err)
	}
}

func TestProbeReplyRoundTrip(t *testing.T) {
	ka, kb := testKey(23), testKey(37)
	pubA, pubB := mustPub(t, ka), mustPub(t, kb)
	keyA, _ := ProbeKey(ka, pubB)
	keyB, _ := ProbeKey(kb, pubA)

	cases := []proto.Endpoint{
		{Family: proto.FamilyV4, Addr: netip.MustParseAddr("203.0.113.9"), Port: 41641, Kind: proto.EndpointLearned},
		{Family: proto.FamilyV6, Addr: netip.MustParseAddr("2001:db8::9"), Port: 1024, Kind: proto.EndpointLearned},
	}
	for _, observed := range cases {
		wire, err := SealProbeReply(keyB, pubB, pubA, [16]byte{7}, observed, 42)
		if err != nil {
			t.Fatalf("SealProbeReply: %v", err)
		}
		msg, err := OpenProbeReply(keyA, pubA, pubB, wire)
		if err != nil {
			t.Fatalf("OpenProbeReply: %v", err)
		}
		if msg.Observed.Addr != observed.Addr || msg.Observed.Port != observed.Port || msg.Observed.Family != observed.Family {
			t.Fatalf("observed = %+v, want %+v", msg.Observed, observed)
		}
	}
}

func TestOpenProbeRejectsWrongFrameType(t *testing.T) {
	ka, kb := testKey(41), testKey(43)
	pubA, pubB := mustPub(t, ka), mustPub(t, kb)
	keyA, _ := ProbeKey(ka, pubB)

	reply, err := SealProbeReply(keyA, pubA, pubB, [16]byte{1}, proto.Endpoint{
		Family: proto.FamilyV4, Addr: netip.MustParseAddr("10.0.0.1"), Port: 1,
	}, 1)
	if err != nil {
		t.Fatalf("SealProbeReply: %v", err)
	}
	if _, err := OpenProbe(keyA, pubA, pubB, reply); !errors.Is(err, ErrProbeFrame) {
		t.Fatalf("err = %v, want ErrProbeFrame", err)
	}
}
