//go:build !mips && !mipsle && !mips64 && !mips64le

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"sdwan/internal/store"
)

// 账户体系：users / sessions / audit_log / settings / idempotency。
// 所有时间参数由调用方传入 unix 秒，存储层不读时钟，便于测试注入。

func (s *sqliteStore) CreateUser(ctx context.Context, u store.User) (store.User, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO users (username, email, password_hash, role, status, created_at, updated_at, last_login_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		u.Username, u.Email, u.PasswordHash, u.Role, u.Status, u.CreatedAt, u.UpdatedAt, u.LastLoginAt)
	if err != nil {
		if isUniqueViolation(err) {
			return store.User{}, store.ErrConflict
		}
		return store.User{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return store.User{}, err
	}
	u.ID = uint64(id)
	return u, nil
}

func (s *sqliteStore) UserByUsername(ctx context.Context, username string) (store.User, error) {
	return s.scanUser(ctx,
		`SELECT id, username, email, password_hash, role, status, created_at, updated_at, last_login_at
		 FROM users WHERE username = ? COLLATE NOCASE`, username)
}

func (s *sqliteStore) UserByID(ctx context.Context, id uint64) (store.User, error) {
	return s.scanUser(ctx,
		`SELECT id, username, email, password_hash, role, status, created_at, updated_at, last_login_at
		 FROM users WHERE id = ?`, id)
}

func (s *sqliteStore) UserByEmail(ctx context.Context, email string) (store.User, error) {
	return s.scanUser(ctx,
		`SELECT id, username, email, password_hash, role, status, created_at, updated_at, last_login_at
		 FROM users WHERE email = ? COLLATE NOCASE AND email <> '' ORDER BY id LIMIT 1`, email)
}

func (s *sqliteStore) scanUser(ctx context.Context, query string, args ...any) (store.User, error) {
	var (
		u            store.User
		id           int64
		created, upd int64
		lastLogin    int64
	)
	err := s.db.QueryRowContext(ctx, query, args...).
		Scan(&id, &u.Username, &u.Email, &u.PasswordHash, &u.Role, &u.Status, &created, &upd, &lastLogin)
	if errors.Is(err, sql.ErrNoRows) {
		return store.User{}, store.ErrNotFound
	}
	if err != nil {
		return store.User{}, err
	}
	u.ID = uint64(id)
	u.CreatedAt, u.UpdatedAt, u.LastLoginAt = created, upd, lastLogin
	return u, nil
}

func (s *sqliteStore) ListUsers(ctx context.Context, f store.UserFilter, p store.Page) ([]store.User, int, error) {
	where, args := userWhere(f)
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM users"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, username, email, password_hash, role, status, created_at, updated_at, last_login_at
		 FROM users`+where+` ORDER BY id LIMIT ? OFFSET ?`,
		append(args, p.PageSize, p.Offset())...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]store.User, 0, p.PageSize)
	for rows.Next() {
		var (
			u            store.User
			id           int64
			created, upd int64
			lastLogin    int64
		)
		if err := rows.Scan(&id, &u.Username, &u.Email, &u.PasswordHash, &u.Role, &u.Status, &created, &upd, &lastLogin); err != nil {
			return nil, 0, err
		}
		u.ID = uint64(id)
		u.CreatedAt, u.UpdatedAt, u.LastLoginAt = created, upd, lastLogin
		out = append(out, u)
	}
	return out, total, rows.Err()
}

func userWhere(f store.UserFilter) (string, []any) {
	var conds []string
	var args []any
	if f.Query != "" {
		conds = append(conds, "(username LIKE ? OR email LIKE ?)")
		args = append(args, "%"+f.Query+"%", "%"+f.Query+"%")
	}
	if f.Status != "" {
		conds = append(conds, "status = ?")
		args = append(args, f.Status)
	}
	if f.Role != "" {
		conds = append(conds, "role = ?")
		args = append(args, f.Role)
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func (s *sqliteStore) UpdateUser(ctx context.Context, u store.User) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE users SET username = ?, email = ?, password_hash = ?, role = ?, status = ?, updated_at = ?, last_login_at = ?
		 WHERE id = ?`,
		u.Username, u.Email, u.PasswordHash, u.Role, u.Status, u.UpdatedAt, u.LastLoginAt, u.ID)
	if err != nil {
		if isUniqueViolation(err) {
			return store.ErrConflict
		}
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

func (s *sqliteStore) DeleteUser(ctx context.Context, id uint64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ?", id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, "DELETE FROM users WHERE id = ?", id)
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
	return tx.Commit()
}

func (s *sqliteStore) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&n)
	return n, err
}

func (s *sqliteStore) CountAdmins(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM users WHERE role = ? AND status = ?", store.RoleAdmin, store.StatusActive).Scan(&n)
	return n, err
}

func (s *sqliteStore) CreateSession(ctx context.Context, sess store.Session) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (id, user_id, token_hash, created_at, expires_at, last_seen_at, user_agent, ip)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		sess.ID, sess.UserID, sess.TokenHash, sess.CreatedAt, sess.ExpiresAt, sess.LastSeenAt, sess.UserAgent, sess.IP)
	return err
}

func (s *sqliteStore) SessionByTokenHash(ctx context.Context, hash []byte) (store.Session, error) {
	var (
		sess   store.Session
		userID int64
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT id, user_id, token_hash, created_at, expires_at, last_seen_at, user_agent, ip
		 FROM sessions WHERE token_hash = ?`, hash).
		Scan(&sess.ID, &userID, &sess.TokenHash, &sess.CreatedAt, &sess.ExpiresAt, &sess.LastSeenAt, &sess.UserAgent, &sess.IP)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Session{}, store.ErrNotFound
	}
	if err != nil {
		return store.Session{}, err
	}
	sess.UserID = uint64(userID)
	return sess, nil
}

func (s *sqliteStore) ListSessions(ctx context.Context, userID uint64) ([]store.Session, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, user_id, token_hash, created_at, expires_at, last_seen_at, user_agent, ip
		 FROM sessions WHERE user_id = ? ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []store.Session
	for rows.Next() {
		var (
			sess store.Session
			uid  int64
		)
		if err := rows.Scan(&sess.ID, &uid, &sess.TokenHash, &sess.CreatedAt, &sess.ExpiresAt, &sess.LastSeenAt, &sess.UserAgent, &sess.IP); err != nil {
			return nil, err
		}
		sess.UserID = uint64(uid)
		out = append(out, sess)
	}
	return out, rows.Err()
}

func (s *sqliteStore) DeleteSession(ctx context.Context, id string, userID uint64) (bool, error) {
	res, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE id = ? AND user_id = ?", id, userID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *sqliteStore) DeleteUserSessions(ctx context.Context, userID uint64) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ?", userID)
	return err
}

func (s *sqliteStore) DeleteOtherSessions(ctx context.Context, userID uint64, keepID string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ? AND id <> ?", userID, keepID)
	return err
}

func (s *sqliteStore) TouchSession(ctx context.Context, id string, at int64) error {
	_, err := s.db.ExecContext(ctx, "UPDATE sessions SET last_seen_at = ? WHERE id = ?", at, id)
	return err
}

func (s *sqliteStore) PurgeExpiredSessions(ctx context.Context, now int64) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE expires_at <= ?", now)
	return err
}

func (s *sqliteStore) AppendAudit(ctx context.Context, e store.AuditEntry) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO audit_log (at, user_id, username, action, target, detail, ip, result)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		e.At, e.UserID, e.Username, e.Action, e.Target, e.Detail, e.IP, e.Result)
	return err
}

func (s *sqliteStore) ListAudit(ctx context.Context, f store.AuditFilter, p store.Page) ([]store.AuditEntry, int, error) {
	var conds []string
	var args []any
	if f.Action != "" {
		conds = append(conds, "action = ?")
		args = append(args, f.Action)
	}
	if f.UserID != 0 {
		conds = append(conds, "user_id = ?")
		args = append(args, f.UserID)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}

	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_log"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, at, user_id, username, action, target, detail, ip, result
		 FROM audit_log`+where+` ORDER BY id DESC LIMIT ? OFFSET ?`,
		append(args, p.PageSize, p.Offset())...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]store.AuditEntry, 0, p.PageSize)
	for rows.Next() {
		var (
			e       store.AuditEntry
			id, uid int64
		)
		if err := rows.Scan(&id, &e.At, &uid, &e.Username, &e.Action, &e.Target, &e.Detail, &e.IP, &e.Result); err != nil {
			return nil, 0, err
		}
		e.ID = uint64(id)
		e.UserID = uint64(uid)
		out = append(out, e)
	}
	return out, total, rows.Err()
}

func (s *sqliteStore) Setting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", store.ErrNotFound
	}
	return v, err
}

func (s *sqliteStore) Settings(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT key, value FROM settings")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (s *sqliteStore) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO settings (key, value) VALUES (?, ?)
		 ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (s *sqliteStore) Idempotency(ctx context.Context, userID uint64, key string) (store.IdempotencyRecord, error) {
	var r store.IdempotencyRecord
	var uid int64
	err := s.db.QueryRowContext(ctx,
		`SELECT user_id, key, method, path, status, body, created_at
		 FROM idempotency WHERE user_id = ? AND key = ?`, userID, key).
		Scan(&uid, &r.Key, &r.Method, &r.Path, &r.Status, &r.Body, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return store.IdempotencyRecord{}, store.ErrNotFound
	}
	if err != nil {
		return store.IdempotencyRecord{}, err
	}
	r.UserID = uint64(uid)
	return r, nil
}

func (s *sqliteStore) SaveIdempotency(ctx context.Context, r store.IdempotencyRecord) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO idempotency (user_id, key, method, path, status, body, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (user_id, key) DO NOTHING`,
		r.UserID, r.Key, r.Method, r.Path, r.Status, r.Body, r.CreatedAt)
	return err
}

func (s *sqliteStore) PurgeIdempotency(ctx context.Context, before int64) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM idempotency WHERE created_at < ?", before)
	return err
}

// isUniqueViolation 判断 SQLite UNIQUE 约束冲突（modernc 驱动错误文本）。
func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(strings.ToUpper(err.Error()), "UNIQUE CONSTRAINT")
}

func (s *sqliteStore) CreatePasswordReset(ctx context.Context, r store.PasswordReset) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO password_resets (id, user_id, token_hash, created_at, expires_at, used_at, requested_ip)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.UserID, r.TokenHash, r.CreatedAt, r.ExpiresAt, r.UsedAt, r.RequestedIP)
	return err
}

// ConsumePasswordReset 用 UPDATE ... WHERE used_at=0 实现一次性语义：
// 并发/重放时只有第一个请求能拿到 UsedAt=now 的行。
func (s *sqliteStore) ConsumePasswordReset(ctx context.Context, tokenHash []byte, now int64) (store.PasswordReset, bool, error) {
	var (
		r      store.PasswordReset
		userID int64
	)
	err := s.db.QueryRowContext(ctx,
		`UPDATE password_resets SET used_at = ?
		 WHERE token_hash = ? AND used_at = 0 AND expires_at > ?
		 RETURNING id, user_id, token_hash, created_at, expires_at, used_at, requested_ip`,
		now, tokenHash, now).
		Scan(&r.ID, &userID, &r.TokenHash, &r.CreatedAt, &r.ExpiresAt, &r.UsedAt, &r.RequestedIP)
	if errors.Is(err, sql.ErrNoRows) {
		return store.PasswordReset{}, false, nil
	}
	if err != nil {
		return store.PasswordReset{}, false, err
	}
	r.UserID = uint64(userID)
	return r, true, nil
}

func (s *sqliteStore) PurgePasswordResets(ctx context.Context, before int64) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM password_resets WHERE expires_at < ?", before)
	return err
}

func (s *sqliteStore) DeleteUserPasswordResets(ctx context.Context, userID uint64) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM password_resets WHERE user_id = ?", userID)
	return err
}
