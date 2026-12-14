package tunnel

import (
	"bytes"
	"errors"
	"testing"

	"sdwan/internal/proto"
)

func TestHeaderRoundTrip(t *testing.T) {
	want := Frame{Type: FrameData, KeyID: 0x0102030405060708, Counter: 1 << 40}
	hdr, err := MarshalHeader(want)
	if err != nil {
		t.Fatalf("MarshalHeader: %v", err)
	}
	if len(hdr) != HeaderLen {
		t.Fatalf("header len = %d, want %d", len(hdr), HeaderLen)
	}
	if hdr[0] != 'S' || hdr[1] != 'D' {
		t.Fatalf("magic = %#x %#x, want 'S' 'D'", hdr[0], hdr[1])
	}
	if hdr[2] != Version {
		t.Fatalf("version = %d, want %d", hdr[2], Version)
	}

	wire := append(hdr, []byte("ciphertext")...)
	got, err := ParseHeader(wire)
	if err != nil {
		t.Fatalf("ParseHeader: %v", err)
	}
	if got.Type != want.Type || got.KeyID != want.KeyID || got.Counter != want.Counter {
		t.Fatalf("parsed = %+v, want type=%v key=%d counter=%d", got, want.Type, want.KeyID, want.Counter)
	}
	if !bytes.Equal(got.Payload, []byte("ciphertext")) {
		t.Fatalf("payload = %q", got.Payload)
	}
}

func TestParseHeaderErrors(t *testing.T) {
	valid, err := MarshalHeader(Frame{Type: FrameData, Counter: 1})
	if err != nil {
		t.Fatalf("MarshalHeader: %v", err)
	}

	cases := []struct {
		name string
		wire []byte
		want error
	}{
		{"short", make([]byte, HeaderLen-1), ErrShortFrame},
		{"magic", mutate(valid, 0, 'X'), ErrBadMagic},
		{"version", mutate(valid, 2, 9), ErrBadVersion},
		{"hdrlen", mutate(valid, 5, 12), ErrBadHeaderLen},
		{"type", mutate(valid, 3, 0x7f), ErrBadFrameType},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseHeader(tc.wire); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestMarshalHeaderRejectsUnknownType(t *testing.T) {
	if _, err := MarshalHeader(Frame{Type: 0x7f}); !errors.Is(err, ErrBadFrameType) {
		t.Fatalf("err = %v, want ErrBadFrameType", err)
	}
}

func TestMarshalFrame(t *testing.T) {
	payload := []byte("hs-init")
	wire, err := MarshalFrame(Frame{Type: FrameHSInit, Dst: proto.NodeKey{1}, Payload: payload})
	if err != nil {
		t.Fatalf("MarshalFrame: %v", err)
	}
	if len(wire) != HeaderLen+len(payload) {
		t.Fatalf("wire len = %d", len(wire))
	}
	got, err := ParseHeader(wire)
	if err != nil {
		t.Fatalf("ParseHeader: %v", err)
	}
	if got.Type != FrameHSInit || !bytes.Equal(got.Payload, payload) {
		t.Fatalf("got type=%v payload=%q", got.Type, got.Payload)
	}
}

func TestAADBindsDestination(t *testing.T) {
	hdr, err := MarshalHeader(Frame{Type: FrameData, Counter: 7})
	if err != nil {
		t.Fatalf("MarshalHeader: %v", err)
	}
	var dst proto.NodeKey
	dst[0] = 0xab
	dst[31] = 0xcd

	aad := AppendAAD(nil, hdr, dst)
	if len(aad) != HeaderLen+len(dst) {
		t.Fatalf("aad len = %d, want %d", len(aad), HeaderLen+len(dst))
	}
	if !bytes.Equal(aad[:HeaderLen], hdr) {
		t.Fatal("aad 前缀必须是外层头")
	}
	if !bytes.Equal(aad[HeaderLen:], dst[:]) {
		t.Fatal("aad 后缀必须是目的公钥")
	}
}

func TestNonceLayout(t *testing.T) {
	n := Nonce(0x0102030405060708)
	want := [12]byte{0, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8}
	if n != want {
		t.Fatalf("nonce = %x, want %x", n, want)
	}
}

func mutate(in []byte, idx int, v byte) []byte {
	out := append([]byte(nil), in...)
	out[idx] = v
	return out
}
