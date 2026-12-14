# 控制台 API v1

`control` 管理面同时提供浏览器控制台与 JSON API。API v1 覆盖账户、用户管理、设置与审计；
设备/ACL/DNS/中继区域沿用旧版 REST（`/devices`、`/acl`、`/dns`、`/relay-regions`），
在系统完成初始化后同样要求登录。

- Base URL：`http://<admin-listen>/api/v1`
- 内容类型：`application/json`（请求与响应）
- 时间：所有时间戳为 Unix 秒
- 请求体上限：1 MiB

## 1. 鉴权

登录后返回会话令牌，后续请求放在请求头：

```
Authorization: Bearer <token>
```

- 会话默认 24 小时有效（管理员可在设置中调整为 1-720 小时），过期或吊销后立即失效。
- `-admin-token` 服务令牌也可作为 Bearer 使用（兼容旧部署，具备管理员权限）。
- 密码使用 Argon2id 存储；令牌在库中只保存 SHA-256 摘要。

## 2. 统一错误

```json
{
  "error": { "code": "invalid_credentials", "message": "用户名或密码错误" },
  "requestId": "5f2c1d9a8b7e6f01"
}
```

响应头始终带 `X-Request-Id`（也可由请求头传入，≤64 字符）。

| HTTP | code | 含义 |
| --- | --- | --- |
| 400 | `invalid_request` | 参数/JSON 非法 |
| 400 | `invalid_username` | 用户名不符合 3-32 位字母数字与 `. _ -` |
| 400 | `weak_password` | 密码少于 8 位或超过 256 位 |
| 400 | `invalid_email` | 邮箱格式非法 |
| 400 | `invalid_token` | 重置令牌无效、过期或已使用 |
| 401 | `unauthorized` | 未登录、令牌无效或已过期 |
| 401 | `invalid_credentials` | 用户名或密码错误 |
| 403 | `forbidden` | 需要管理员权限 |
| 403 | `account_disabled` | 账户已停用 |
| 403 | `registration_closed` | 未开放自助注册 |
| 403 | `self_operation` | 不允许对自己执行该操作（停用/降级/删除） |
| 404 | `not_found` | 资源不存在 |
| 409 | `already_initialized` | 系统已初始化，不能重复引导 |
| 409 | `username_taken` | 用户名已存在 |
| 409 | `last_admin` | 至少要保留一个启用的管理员 |
| 409 | `idempotency_conflict` | 幂等键已用于其它请求 |
| 429 | `too_many_attempts` | 登录/重置申请过于频繁，按 `Retry-After` 重试 |
| 500 | `internal` | 服务端错误 |

## 3. 分页

列表端点统一支持：

| 参数 | 默认 | 约束 |
| --- | --- | --- |
| `page` | 1 | ≥1 |
| `pageSize` | 20 | 1-100 |

响应：

```json
{ "items": [], "page": 1, "pageSize": 20, "total": 0 }
```

## 4. 幂等

变更类请求（创建/更新/删除用户、更新设置等）支持：

```
Idempotency-Key: <客户端生成的唯一字符串，≤128>
```

- 同一用户、同一 key 重放时返回首次的状态码与响应体，并带 `Idempotent-Replayed: true`。
- 同一 key 用于不同方法/路径返回 `409 idempotency_conflict`。
- 记录保留 24 小时（当前实现按需清理，见 `PurgeIdempotency`）。

## 5. 端点

### 5.1 初始化与认证

| 方法 | 路径 | 权限 | 说明 |
| --- | --- | --- | --- |
| GET | `/setup/status` | 公开 | `{initialized, allowRegistration, siteName}` |
| POST | `/setup` | 公开（仅未初始化） | 创建首个管理员并直接登录 |
| POST | `/auth/login` | 公开 | 登录，返回 `{token, expiresAt, user}` |
| POST | `/auth/register` | 公开（需开启注册） | 注册普通用户并登录 |
| POST | `/auth/logout` | 登录 | 吊销当前会话 |
| GET | `/auth/me` | 登录 | 当前用户 |
| POST | `/auth/password` | 登录 | 修改自己的密码（其它会话失效） |
| POST | `/auth/password/forgot` | 公开 | 申请一次性重置令牌（`{identifier}`，用户名或邮箱） |
| POST | `/auth/password/reset` | 公开 | 用令牌重置密码（`{token,newPassword}`） |
| GET | `/auth/sessions` | 登录 | 自己的会话列表（含 `current`） |
| DELETE | `/auth/sessions/{id}` | 登录 | 吊销自己的某个会话 |

登录保护（可配置，见 5.3）：

- 按「账号 + IP」双维度统计失败次数，达到阈值后锁定一段时间；
- 锁定期间即使密码正确也返回 `429 too_many_attempts`，并带 `Retry-After`（秒）；
- 成功登录会清零对应账号与 IP 的失败计数；
- 密码重置申请同一 IP 在统计窗口内最多 10 次；
- 计数为进程内存实现，重启后清零；
- IP 取 TCP 对端地址；若部署在反向代理后，所有请求会共享代理 IP，需在代理层限流，
  或在后续版本支持可信 `X-Forwarded-For`。

初始化示例：

```bash
curl -sS -X POST http://127.0.0.1:8080/api/v1/setup \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"change-me-now","siteName":"生产控制台"}'
```

登录示例：

```bash
TOKEN=$(curl -sS -X POST http://127.0.0.1:8080/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"change-me-now"}' | jq -r .token)
```

### 5.2 用户管理（管理员）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/users?page=&pageSize=&q=&status=&role=` | 分页/搜索/过滤 |
| POST | `/users` | 创建用户 `{username,email,password,role}`，`email` 可选但找回密码必需 |
| GET | `/users/{id}` | 用户详情 |
| PATCH | `/users/{id}` | 修改 `{role?,status?,password?}` |
| DELETE | `/users/{id}` | 删除用户及其会话 |
| POST | `/users/{id}/revoke-sessions` | 吊销该用户全部会话 |

约束：

- 不能停用/降级/删除当前登录账户（`self_operation`）。
- 不能把最后一个启用的管理员降级、停用或删除（`last_admin`）。
- 重置密码、停用账户会立即吊销该用户全部会话。

### 5.3 设置（读：登录；写：管理员）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/settings` | `{siteName, allowRegistration, sessionTTLHours, loginMaxFailures, loginIPMaxFailures, loginWindowMinutes, loginLockMinutes, passwordResetTTLMinutes}` |
| PUT | `/settings` | 部分更新上述字段 |

### 5.4 审计（管理员）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/audit?page=&pageSize=&action=&userId=` | 操作记录，倒序 |

记录字段：`id, at, userId, username, action, target, detail, ip, result`。
覆盖动作：`setup/login/login_failed/login_blocked/logout/register/password_change/
password_reset_request/password_reset/user_create/user_update/user_disable/
user_enable/user_delete/session_revoke/sessions_revoke/settings_update/
acl_update/dns_update/relay_region_update`。

### 5.5 概览（登录）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/overview?net=1` | 设备总数/在线、中继区域、ACL/DNS 条目、账户数 |

## 6. 旧版 REST 兼容

| 路径 | 说明 | 鉴权 |
| --- | --- | --- |
| `/devices?net=1` | 设备列表 | 初始化前放行；之后需登录 |
| `/acl?net=1` | ACL 读写 | 同上 |
| `/dns?net=1` | DNS 记录读写 | 同上 |
| `/relay-regions` | 中继区域读写 | 同上 |
| `/metrics` | Prometheus 指标 | 始终公开 |

旧版写操作（ACL/DNS/区域）会记录审计；错误体已统一为 API v1 的 JSON 错误格式。

## 7. 权限矩阵

| 能力 | 普通用户 | 管理员 |
| --- | --- | --- |
| 查看概览/设备/ACL/DNS | ✅ | ✅ |
| 修改 ACL/DNS/中继区域 | ❌（只读） | ✅ |
| 查看设置 | ✅ | ✅ |
| 修改设置 | ❌ | ✅ |
| 用户管理/审计 | ❌ | ✅ |
| 修改自己的密码/会话 | ✅ | ✅ |
