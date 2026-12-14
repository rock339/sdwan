//go:build !mips && !mipsle && !mips64 && !mips64le

// Package sqlite 是 store 的 SQLite 后端实现。
// 独立成子包，避免只用到 Store 接口的二进制（agent/relay）把驱动带进依赖树。
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"sdwan/internal/proto"
	"sdwan/internal/store"

	_ "modernc.org/sqlite" // 纯 Go SQLite 驱动，注册名 "sqlite"
)

// migrations 是增量迁移脚本，索引即目标版本（从 1 开始）。
// 只追加、不修改已发布条目；执行版本记录在 PRAGMA user_version。
var migrations = []string{
	`
CREATE TABLE IF NOT EXISTS networks (
	id       INTEGER PRIMARY KEY,
	name     TEXT    NOT NULL UNIQUE,
	dhcp_v4  TEXT    NOT NULL DEFAULT '',
	dhcp_v6  TEXT    NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS devices (
	id       INTEGER PRIMARY KEY AUTOINCREMENT,
	net_id   INTEGER NOT NULL,
	node_key BLOB    NOT NULL,
	vmac     BLOB    NOT NULL DEFAULT x'',
	addr4    TEXT    NOT NULL DEFAULT '',
	addr6    TEXT    NOT NULL DEFAULT '',
	online   INTEGER NOT NULL DEFAULT 0,
	UNIQUE (net_id, node_key)
);

CREATE TABLE IF NOT EXISTS routes (
	id       INTEGER PRIMARY KEY AUTOINCREMENT,
	net_id   INTEGER NOT NULL,
	dst      TEXT    NOT NULL,
	via      TEXT    NOT NULL,
	priority INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_devices_net ON devices (net_id);
CREATE INDEX IF NOT EXISTS idx_routes_net ON routes (net_id);
`,
	// v2：设备吊销标记（T2.3）。新增列而非改建表，保证存量库增量升级。
	`
ALTER TABLE devices ADD COLUMN revoked INTEGER NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_devices_revoked ON devices (net_id, revoked);
`,
	// v3：机器公钥与控制面中继区域表（持久化收口）。
	`
ALTER TABLE devices ADD COLUMN machine_key BLOB NOT NULL DEFAULT x'';
CREATE TABLE IF NOT EXISTS relay_regions (
	id    INTEGER PRIMARY KEY,
	name  TEXT NOT NULL DEFAULT '',
	hosts TEXT NOT NULL DEFAULT ''
);
`,
	// v4：控制台账户体系（用户/会话/审计/设置/幂等）。
	`
CREATE TABLE IF NOT EXISTS users (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	username      TEXT    NOT NULL UNIQUE COLLATE NOCASE,
	password_hash TEXT    NOT NULL,
	role          TEXT    NOT NULL DEFAULT 'user',
	status        TEXT    NOT NULL DEFAULT 'active',
	created_at    INTEGER NOT NULL DEFAULT 0,
	updated_at    INTEGER NOT NULL DEFAULT 0,
	last_login_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS sessions (
	id           TEXT    PRIMARY KEY,
	user_id      INTEGER NOT NULL,
	token_hash   BLOB    NOT NULL UNIQUE,
	created_at   INTEGER NOT NULL,
	expires_at   INTEGER NOT NULL,
	last_seen_at INTEGER NOT NULL,
	user_agent   TEXT    NOT NULL DEFAULT '',
	ip           TEXT    NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions (user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions (expires_at);

CREATE TABLE IF NOT EXISTS audit_log (
	id       INTEGER PRIMARY KEY AUTOINCREMENT,
	at       INTEGER NOT NULL,
	user_id  INTEGER NOT NULL DEFAULT 0,
	username TEXT    NOT NULL DEFAULT '',
	action   TEXT    NOT NULL,
	target   TEXT    NOT NULL DEFAULT '',
	detail   TEXT    NOT NULL DEFAULT '',
	ip       TEXT    NOT NULL DEFAULT '',
	result   TEXT    NOT NULL DEFAULT 'ok'
);

CREATE INDEX IF NOT EXISTS idx_audit_at ON audit_log (at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_action ON audit_log (action);

CREATE TABLE IF NOT EXISTS settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS idempotency (
	user_id    INTEGER NOT NULL,
	key        TEXT    NOT NULL,
	method     TEXT    NOT NULL,
	path       TEXT    NOT NULL,
	status     INTEGER NOT NULL,
	body       BLOB    NOT NULL DEFAULT x'',
	created_at INTEGER NOT NULL,
	PRIMARY KEY (user_id, key)
);
`,
	// v5：邮箱与密码重置令牌（一次性、带过期）。
	`
ALTER TABLE users ADD COLUMN email TEXT NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS password_resets (
	id           TEXT    PRIMARY KEY,
	user_id      INTEGER NOT NULL,
	token_hash   BLOB    NOT NULL UNIQUE,
	created_at   INTEGER NOT NULL,
	expires_at   INTEGER NOT NULL,
	used_at      INTEGER NOT NULL DEFAULT 0,
	requested_ip TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_password_resets_user ON password_resets (user_id);
CREATE INDEX IF NOT EXISTS idx_password_resets_expires ON password_resets (expires_at);
`,
}

type sqliteStore struct {
	db *sql.DB
}

// Open 按 DSN 打开存储。
//   - "sqlite://<path>" 或裸文件路径 → SQLite；
//   - "postgres://…" → 尚未实现（T7.2）。
func Open(dsn string) (store.Store, error) {
	if dsn == "" {
		return nil, store.ErrInvalidDSN
	}
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		return nil, fmt.Errorf("%w: postgres 后端见 T7.2", store.ErrUnsupportedDriver)
	}

	path := strings.TrimPrefix(dsn, "sqlite://")
	if path == "" {
		return nil, store.ErrInvalidDSN
	}

	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	// 单写契约：一个 DSN 只允许一个写进程/一条写连接，避免多副本争抢文件。
	db.SetMaxOpenConns(1)

	s := &sqliteStore{db: db}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// migrate 按 user_version 增量执行迁移。
func (s *sqliteStore) migrate(ctx context.Context) error {
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	for i := version; i < len(migrations); i++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			_ = tx.Rollback()
			return err
		}
		// PRAGMA 不接受占位符，版本号来自内部切片索引，无注入面。
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *sqliteStore) Network(ctx context.Context, id uint32) (store.Network, error) {
	var (
		n   store.Network
		net int64
	)
	err := s.db.QueryRowContext(ctx,
		"SELECT id, name, dhcp_v4, dhcp_v6 FROM networks WHERE id = ?", id).
		Scan(&net, &n.Name, &n.DHCPv4, &n.DHCPv6)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Network{}, store.ErrNotFound
	}
	if err != nil {
		return store.Network{}, err
	}
	n.ID = uint32(net)
	return n, nil
}

func (s *sqliteStore) DeviceByKey(ctx context.Context, netID uint32, key proto.NodeKey) (store.Device, error) {
	var (
		id, net, online int64
		vmac            []byte
		addr4, addr6    string
		nodeKey         []byte
		machine         []byte
	)
	err := s.db.QueryRowContext(ctx,
		"SELECT id, net_id, node_key, vmac, addr4, addr6, online, machine_key FROM devices WHERE net_id = ? AND node_key = ?",
		netID, key[:]).
		Scan(&id, &net, &nodeKey, &vmac, &addr4, &addr6, &online, &machine)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Device{}, store.ErrNotFound
	}
	if err != nil {
		return store.Device{}, err
	}

	var d store.Device
	d.ID = uint64(id)
	d.NetID = uint32(net)
	copy(d.Key[:], nodeKey)
	copy(d.VMAC[:], vmac)
	copy(d.MachineKey[:], machine)
	d.Addr4 = addr4
	d.Addr6 = addr6
	d.Online = online != 0
	return d, nil
}

func (s *sqliteStore) UpsertDevice(ctx context.Context, d store.Device) error {
	online := 0
	if d.Online {
		online = 1
	}

	var id int64
	err := s.db.QueryRowContext(ctx,
		`INSERT INTO devices (net_id, node_key, vmac, addr4, addr6, online, machine_key)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (net_id, node_key) DO UPDATE SET
			vmac = excluded.vmac, addr4 = excluded.addr4, addr6 = excluded.addr6,
			online = excluded.online, machine_key = excluded.machine_key
		 RETURNING id`,
		d.NetID, d.Key[:], d.VMAC[:], d.Addr4, d.Addr6, online, d.MachineKey[:]).Scan(&id)
	if err != nil {
		return err
	}
	return nil
}

func (s *sqliteStore) Routes(ctx context.Context, netID uint32) ([]store.Route, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT net_id, dst, via, priority FROM routes WHERE net_id = ? ORDER BY priority, dst", netID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []store.Route
	for rows.Next() {
		var (
			r    store.Route
			net  int64
			prio int64
		)
		if err := rows.Scan(&net, &r.Dst, &r.Via, &prio); err != nil {
			return nil, err
		}
		r.NetID = uint32(net)
		r.Priority = int(prio)
		out = append(out, r)
	}
	return out, rows.Err()
}

// NetworkByName 按网络名查找网络。
func (s *sqliteStore) NetworkByName(ctx context.Context, name string) (store.Network, error) {
	var (
		n   store.Network
		net int64
	)
	err := s.db.QueryRowContext(ctx,
		"SELECT id, name, dhcp_v4, dhcp_v6 FROM networks WHERE name = ?", name).
		Scan(&net, &n.Name, &n.DHCPv4, &n.DHCPv6)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Network{}, store.ErrNotFound
	}
	if err != nil {
		return store.Network{}, err
	}
	n.ID = uint32(net)
	return n, nil
}

// UpsertNetwork 写入或更新一个网络（bootstrap 与运维使用）。
func (s *sqliteStore) UpsertNetwork(ctx context.Context, n store.Network) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO networks (id, name, dhcp_v4, dhcp_v6) VALUES (?, ?, ?, ?)
		 ON CONFLICT (id) DO UPDATE SET name = excluded.name, dhcp_v4 = excluded.dhcp_v4, dhcp_v6 = excluded.dhcp_v6`,
		n.ID, n.Name, n.DHCPv4, n.DHCPv6)
	return err
}

// Devices 列出一个网络的全部设备（含已吊销），按地址排序保证输出稳定。
func (s *sqliteStore) Devices(ctx context.Context, netID uint32) ([]store.Device, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, net_id, node_key, vmac, addr4, addr6, online, machine_key
		 FROM devices WHERE net_id = ? ORDER BY addr4, id`, netID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []store.Device
	for rows.Next() {
		var (
			id, net, online int64
			nodeKey, vmac   []byte
			machine         []byte
			addr4, addr6    string
		)
		if err := rows.Scan(&id, &net, &nodeKey, &vmac, &addr4, &addr6, &online, &machine); err != nil {
			return nil, err
		}
		var d store.Device
		d.ID = uint64(id)
		d.NetID = uint32(net)
		copy(d.Key[:], nodeKey)
		copy(d.VMAC[:], vmac)
		copy(d.MachineKey[:], machine)
		d.Addr4 = addr4
		d.Addr6 = addr6
		d.Online = online != 0
		out = append(out, d)
	}
	return out, rows.Err()
}

// Revoke 把设备标记为吊销；设备不存在时返回 ErrNotFound。
func (s *sqliteStore) Revoke(ctx context.Context, netID uint32, key proto.NodeKey) error {
	res, err := s.db.ExecContext(ctx,
		"UPDATE devices SET revoked = 1, online = 0 WHERE net_id = ? AND node_key = ?", netID, key[:])
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

// Revoked 列出已吊销的节点公钥。
func (s *sqliteStore) Revoked(ctx context.Context, netID uint32) ([]proto.NodeKey, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT node_key FROM devices WHERE net_id = ? AND revoked = 1 ORDER BY id", netID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []proto.NodeKey
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var k proto.NodeKey
		copy(k[:], raw)
		out = append(out, k)
	}
	return out, rows.Err()
}

// RelayRegions 返回持久化的中继区域表。
func (s *sqliteStore) RelayRegions(ctx context.Context) ([]store.RelayRegion, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, name, hosts FROM relay_regions ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []store.RelayRegion
	for rows.Next() {
		var (
			r     store.RelayRegion
			id    int64
			hosts string
		)
		if err := rows.Scan(&id, &r.Name, &hosts); err != nil {
			return nil, err
		}
		r.ID = uint32(id)
		for _, h := range strings.Split(hosts, ",") {
			if h = strings.TrimSpace(h); h != "" {
				r.Hosts = append(r.Hosts, h)
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpsertRelayRegion 写入或更新一个中继区域。
func (s *sqliteStore) UpsertRelayRegion(ctx context.Context, r store.RelayRegion) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO relay_regions (id, name, hosts) VALUES (?, ?, ?)
		 ON CONFLICT (id) DO UPDATE SET name = excluded.name, hosts = excluded.hosts`,
		r.ID, r.Name, strings.Join(r.Hosts, ","))
	return err
}

func (s *sqliteStore) Close() error { return s.db.Close() }
