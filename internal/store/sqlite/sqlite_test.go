//go:build !mips && !mipsle && !mips64 && !mips64le

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"sdwan/internal/proto"
	"sdwan/internal/store"
)

func (s *sqliteStore) DB() *sql.DB { return s.db }

func openTemp(t *testing.T) (*sqliteStore, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sdwan.db")
	s, err := Open("sqlite://" + path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s.(*sqliteStore), path
}

func seedNetwork(t *testing.T, s *sqliteStore) {
	t.Helper()
	if _, err := s.DB().Exec(
		"INSERT INTO networks (id, name, dhcp_v4, dhcp_v6) VALUES (1, 'net1', '10.0.0.0/24', 'fd00::/64')",
	); err != nil {
		t.Fatalf("seed network: %v", err)
	}
}

func nodeKey(b byte) proto.NodeKey {
	var k proto.NodeKey
	k[0] = b
	return k
}

func TestOpenRejectsBadDSN(t *testing.T) {
	if _, err := Open(""); !errors.Is(err, store.ErrInvalidDSN) {
		t.Fatalf("空 DSN err = %v", err)
	}
	if _, err := Open("sqlite://"); !errors.Is(err, store.ErrInvalidDSN) {
		t.Fatalf("空路径 err = %v", err)
	}
	if _, err := Open("postgres://localhost/sdwan"); !errors.Is(err, store.ErrUnsupportedDriver) {
		t.Fatalf("postgres err = %v", err)
	}
}

func TestMigrationAndPersistence(t *testing.T) {
	s, path := openTemp(t)
	seedNetwork(t, s)

	var version int
	if err := s.DB().QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatalf("user_version: %v", err)
	}
	if version != len(migrations) {
		t.Fatalf("user_version = %d, want %d", version, len(migrations))
	}

	ctx := context.Background()
	netRec, err := s.Network(ctx, 1)
	if err != nil {
		t.Fatalf("Network: %v", err)
	}
	if netRec.Name != "net1" || netRec.DHCPv4 != "10.0.0.0/24" {
		t.Fatalf("network = %+v", netRec)
	}

	var vmac [16]byte
	vmac[0] = 0xaa
	dev := store.Device{NetID: 1, Key: nodeKey(7), VMAC: vmac, Addr4: "10.0.0.7", Addr6: "fd00::7", Online: true}
	if err := s.UpsertDevice(ctx, dev); err != nil {
		t.Fatalf("UpsertDevice: %v", err)
	}

	got, err := s.DeviceByKey(ctx, 1, nodeKey(7))
	if err != nil {
		t.Fatalf("DeviceByKey: %v", err)
	}
	if got.Addr4 != "10.0.0.7" || got.Addr6 != "fd00::7" || !got.Online || got.VMAC != vmac || got.ID == 0 {
		t.Fatalf("device = %+v", got)
	}

	// 关闭后重开，数据仍在（文件持久化）。
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = s2.Close() }()

	again, err := s2.DeviceByKey(ctx, 1, nodeKey(7))
	if err != nil {
		t.Fatalf("DeviceByKey after reopen: %v", err)
	}
	if again.Addr4 != "10.0.0.7" {
		t.Fatalf("重开后地址 = %q", again.Addr4)
	}
}

func TestMigrationIsIdempotent(t *testing.T) {
	s, path := openTemp(t)
	_ = s.Close()

	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = s2.Close() }()

	var version int
	if err := s2.(*sqliteStore).DB().QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatalf("user_version: %v", err)
	}
	if version != len(migrations) {
		t.Fatalf("重复打开后版本 = %d", version)
	}
}

func TestDeviceNotFound(t *testing.T) {
	s, _ := openTemp(t)
	if _, err := s.DeviceByKey(context.Background(), 1, nodeKey(9)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if _, err := s.Network(context.Background(), 42); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("network err = %v, want ErrNotFound", err)
	}
}

func TestUpsertDeviceUpdatesInPlace(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()

	dev := store.Device{NetID: 1, Key: nodeKey(3), Addr4: "10.0.0.3"}
	if err := s.UpsertDevice(ctx, dev); err != nil {
		t.Fatalf("insert: %v", err)
	}
	first, err := s.DeviceByKey(ctx, 1, nodeKey(3))
	if err != nil {
		t.Fatalf("DeviceByKey: %v", err)
	}

	dev.Addr4 = "10.0.0.33"
	dev.Online = true
	if err := s.UpsertDevice(ctx, dev); err != nil {
		t.Fatalf("update: %v", err)
	}
	second, err := s.DeviceByKey(ctx, 1, nodeKey(3))
	if err != nil {
		t.Fatalf("DeviceByKey: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("ID 变化 %d → %d（应原地更新）", first.ID, second.ID)
	}
	if second.Addr4 != "10.0.0.33" || !second.Online {
		t.Fatalf("更新未生效: %+v", second)
	}
}

func TestRoutesOrdered(t *testing.T) {
	s, _ := openTemp(t)
	if _, err := s.DB().Exec(
		`INSERT INTO routes (net_id, dst, via, priority) VALUES
			(1, '192.168.9.0/24', '10.0.0.2', 20),
			(1, '192.168.1.0/24', '10.0.0.1', 10),
			(2, '172.16.0.0/16', '10.0.0.3', 5)`,
	); err != nil {
		t.Fatalf("seed routes: %v", err)
	}

	routes, err := s.Routes(context.Background(), 1)
	if err != nil {
		t.Fatalf("Routes: %v", err)
	}
	if len(routes) != 2 {
		t.Fatalf("routes = %d, want 2", len(routes))
	}
	if routes[0].Dst != "192.168.1.0/24" || routes[1].Dst != "192.168.9.0/24" {
		t.Fatalf("排序错误: %+v", routes)
	}
}

// TestConcurrentUpserts 验证单写连接 + busy_timeout 下不会出现 database is locked。
func TestConcurrentUpserts(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()

	const workers, perWorker = 8, 10
	var wg sync.WaitGroup
	errCh := make(chan error, workers)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				key := nodeKey(byte(w*perWorker + i))
				dev := store.Device{NetID: 1, Key: key, Addr4: fmt.Sprintf("10.0.1.%d", i)}
				if err := s.UpsertDevice(ctx, dev); err != nil {
					errCh <- err
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("并发写失败: %v", err)
	}
}

func TestNetworkByName(t *testing.T) {
	s, _ := openTemp(t)
	seedNetwork(t, s)

	got, err := s.NetworkByName(context.Background(), "net1")
	if err != nil {
		t.Fatalf("NetworkByName: %v", err)
	}
	if got.ID != 1 || got.DHCPv6 != "fd00::/64" {
		t.Fatalf("network = %+v", got)
	}
	if _, err := s.NetworkByName(context.Background(), "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestDevicesList(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()

	if got, err := s.Devices(ctx, 1); err != nil || len(got) != 0 {
		t.Fatalf("空网络 devices = %v, err = %v", got, err)
	}

	for _, d := range []store.Device{
		{NetID: 1, Key: nodeKey(2), Addr4: "10.0.0.2"},
		{NetID: 1, Key: nodeKey(1), Addr4: "10.0.0.1"},
		{NetID: 2, Key: nodeKey(3), Addr4: "10.1.0.1"},
	} {
		if err := s.UpsertDevice(ctx, d); err != nil {
			t.Fatalf("UpsertDevice: %v", err)
		}
	}

	got, err := s.Devices(ctx, 1)
	if err != nil {
		t.Fatalf("Devices: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("devices = %d, want 2", len(got))
	}
	if got[0].Addr4 != "10.0.0.1" || got[1].Addr4 != "10.0.0.2" {
		t.Fatalf("排序错误: %+v", got)
	}
}

func TestRevokePersists(t *testing.T) {
	s, path := openTemp(t)
	ctx := context.Background()

	dev := store.Device{NetID: 1, Key: nodeKey(5), Addr4: "10.0.0.5", Online: true}
	if err := s.UpsertDevice(ctx, dev); err != nil {
		t.Fatalf("UpsertDevice: %v", err)
	}
	if err := s.Revoke(ctx, 1, nodeKey(5)); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if err := s.Revoke(ctx, 1, nodeKey(5)); err != nil {
		t.Fatalf("重复吊销应幂等: %v", err)
	}
	if err := s.Revoke(ctx, 1, nodeKey(6)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("未知设备 err = %v, want ErrNotFound", err)
	}

	revoked, err := s.Revoked(ctx, 1)
	if err != nil {
		t.Fatalf("Revoked: %v", err)
	}
	if len(revoked) != 1 || revoked[0] != nodeKey(5) {
		t.Fatalf("revoked = %x", revoked)
	}

	// 重启后吊销状态仍在。
	_ = s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = s2.Close() }()
	again, err := s2.(*sqliteStore).Revoked(ctx, 1)
	if err != nil || len(again) != 1 {
		t.Fatalf("重开后 revoked = %v, err = %v", again, err)
	}
}

func TestMachineKeyAndRelayRegionsPersist(t *testing.T) {
	s, path := openTemp(t)
	ctx := context.Background()

	mk := proto.MachineKey{1, 2, 3}
	dev := store.Device{NetID: 1, Key: nodeKey(11), Addr4: "10.0.0.11", MachineKey: mk}
	if err := s.UpsertDevice(ctx, dev); err != nil {
		t.Fatalf("UpsertDevice: %v", err)
	}
	got, err := s.DeviceByKey(ctx, 1, nodeKey(11))
	if err != nil {
		t.Fatalf("DeviceByKey: %v", err)
	}
	if got.MachineKey != mk {
		t.Fatalf("machine key 未持久化: %x", got.MachineKey[:3])
	}

	region := store.RelayRegion{ID: 7, Name: "cn", Hosts: []string{"a:443", "b:443"}}
	if err := s.UpsertRelayRegion(ctx, region); err != nil {
		t.Fatalf("UpsertRelayRegion: %v", err)
	}
	_ = s.Close()

	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = s2.Close() }()

	regions, err := s2.(*sqliteStore).RelayRegions(ctx)
	if err != nil {
		t.Fatalf("RelayRegions: %v", err)
	}
	if len(regions) != 1 || regions[0].ID != 7 || len(regions[0].Hosts) != 2 {
		t.Fatalf("regions = %+v", regions)
	}
}
