package sdwanmobile

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/netip"
	"os"
	"testing"

	"golang.org/x/sys/unix"

	"sdwan/internal/netmap"
	"sdwan/internal/proto"
)

func TestNetInfoFromMap(t *testing.T) {
	var key proto.NodeKey
	key[0] = 0xAB
	m := netmap.Map{
		Version: 9,
		Self: netmap.Self{Addrs: []netip.Prefix{
			netip.MustParsePrefix("10.0.0.2/32"),
			netip.MustParsePrefix("fd00::2/128"),
		}},
		Peers: []proto.Peer{{
			Key:    key,
			Online: true,
			Addrs:  []netip.Prefix{netip.MustParsePrefix("10.0.0.3/32")},
			Endpoints: []proto.Endpoint{{
				Addr: netip.MustParseAddr("203.0.113.9"),
				Port: 41641,
				Kind: proto.EndpointHost,
			}},
		}},
		Routes: []proto.SubnetRoute{{Dst: netip.MustParsePrefix("192.168.5.0/24")}},
	}

	info := netInfoFromMap(m)
	if info.Version != 9 {
		t.Fatalf("version = %d", info.Version)
	}
	if len(info.SelfAddrs) != 2 {
		t.Fatalf("selfAddrs = %v", info.SelfAddrs)
	}
	// 对端 /32 与子网路由都应进入路由集合，且去重。
	want := map[string]bool{"10.0.0.3/32": true, "192.168.5.0/24": true}
	if len(info.Routes) != len(want) {
		t.Fatalf("routes = %v", info.Routes)
	}
	for _, r := range info.Routes {
		if !want[r] {
			t.Fatalf("unexpected route %q", r)
		}
	}
	if len(info.Peers) != 1 || info.Peers[0].Endpoints != 1 || !info.Peers[0].Online {
		t.Fatalf("peers = %+v", info.Peers)
	}
	if got := info.Peers[0].Key; got != base64.StdEncoding.EncodeToString(key[:]) {
		t.Fatalf("peer key = %q", got)
	}
}

func TestFdTunReadWrite(t *testing.T) {
	// TUN fd 是可读写的；用 AF_UNIX SOCK_DGRAM 模拟（保留包边界）。
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	dev := newFdTun(pair[0], "tun-test", 1500)
	peer := os.NewFile(uintptr(pair[1]), "tun-peer")
	defer peer.Close()

	pkt := []byte{0x45, 0, 0, 20, 0, 0, 0, 0}
	if _, err := peer.Write(pkt); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1600)
	n, err := dev.ReadPacket(context.Background(), buf)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(pkt) || buf[0] != 0x45 {
		t.Fatalf("read n=%d first=%#x", n, buf[0])
	}
	if got := dev.MTU(); got != 1500 {
		t.Fatalf("mtu = %d", got)
	}
	if err := dev.WritePacket(context.Background(), pkt); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(pkt))
	if _, err := peer.Read(got); err != nil {
		t.Fatal(err)
	}
	if got[0] != 0x45 {
		t.Fatalf("write first = %#x", got[0])
	}

	if err := dev.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := dev.ReadPacket(context.Background(), buf); err == nil {
		t.Fatal("closed device should return error")
	}
	if err := dev.WritePacket(context.Background(), pkt); err == nil {
		t.Fatal("closed device should reject write")
	}
}

func TestConfigKeysValidation(t *testing.T) {
	cfg := Config{ControlURL: "wss://x", Network: "1"}
	if err := cfg.validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if _, _, _, err := cfg.keys(); err == nil {
		t.Fatal("empty keys should fail")
	}

	// 合法密钥：机器私钥 64B、节点私钥 32B。
	machine := make([]byte, 64)
	node := make([]byte, 32)
	cfg.MachineKey = base64.StdEncoding.EncodeToString(machine)
	cfg.NodeKey = base64.StdEncoding.EncodeToString(node)
	if _, _, pub, err := cfg.keys(); err != nil {
		t.Fatalf("keys: %v", err)
	} else if pub == (proto.NodeKey{}) {
		t.Fatal("node public key should not be zero")
	}
}

func TestGenerateKeysRoundTrip(t *testing.T) {
	raw, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	var material KeyMaterial
	if err := json.Unmarshal([]byte(raw), &material); err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		ControlURL: "wss://x",
		Network:    "1",
		MachineKey: material.MachineKey,
		NodeKey:    material.NodeKey,
	}
	machine, nodePriv, nodePub, err := cfg.keys()
	if err != nil {
		t.Fatal(err)
	}
	if len(machine) != 64 || nodePriv == (proto.NodeKey{}) {
		t.Fatalf("unexpected keys: machine=%d", len(machine))
	}
	if base64.StdEncoding.EncodeToString(nodePub[:]) != material.NodePub {
		t.Fatal("derived node public key mismatch")
	}
}
