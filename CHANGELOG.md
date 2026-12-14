# Changelog

## 未发布（feat/complete：账户体系与管理后台）

在 v0.1.0 基础上把控制面补齐为可独立安装运行的产品，引擎与协议行为不变。

### 新增

- **首次初始化**：单二进制内嵌 Web 控制台；首次启动引导创建管理员，也支持
  `-admin-user/-admin-password` 非交互初始化。
- **账户全生命周期**：注册（可开关）、登录、改密、会话列表与吊销、停用/启用、删除；
  Argon2id 密码哈希，令牌只存 SHA-256；管理员与普通用户两级角色。
- **管理后台**：用户管理、系统设置（站点名/注册开关/会话时长）、操作审计（分页/过滤），
  以及原有的概览/设备/ACL/DNS/中继区域；统一 `--ds-*` 设计变量。
- **API v1**：Bearer 鉴权、统一错误码与 `X-Request-Id`、分页、`Idempotency-Key` 幂等、
  API 文档（[docs/api.md](docs/api.md)）。
- **登录保护**：按账号 + IP 的失败限流与锁定，阈值、统计窗口与冷却可在设置页调整；
  锁定响应带 `Retry-After`，成功登录清零计数。
- **密码找回**：可替换邮件 Sender（默认写日志，支持 SMTP 配置）；一次性令牌、过期时间、
  原子消费防重放；申请接口不泄露账号是否存在。
- **审计覆盖**：ACL/DNS/中继区域变更、密码重置申请与完成都会记录；旧版 REST 错误体统一为 JSON。
- **测试**：后端 httptest 覆盖初始化/登录/会话/权限边界/分页/幂等/审计/锁定/重置；
  Web 端 Vitest + jsdom 覆盖登录、找回密码、用户、设置、账户与 Shell 流程；
  Playwright 真实浏览器覆盖主链路与错误密码、权限、锁定三类失败用例。

### 变更

- `control` 默认使用内嵌 Web 资源（`-web-root` 为空）；Vue 3 本地 vendor，不再依赖 CDN。
- 旧版 REST 在初始化完成后要求登录，写接口仅管理员可用；`-admin-token` 保留兼容。
- 代码量预算随功能上调：`internal/control` 2700、`internal/store` 900、`cmd/control` 220、
  新增 `internal/auth` 180，合计 9700。

### 已知限制

- 控制面仍为单实例 SQLite；多副本需要 PostgreSQL 与成员表列表能力。
- 限流状态保存在进程内存，重启后清零；未做验证码/人机校验。
- 密码找回依赖用户已绑定邮箱；未配置 SMTP 时令牌只写入服务日志。
- 生产需配合 TLS 反代与网络 ACL。

## v0.1.0（2026-12-15）

首个功能闭环的技术预览版本。范围是“控制面 + 自研隧道 + 中继 + 三路径选路 + 策略 + 控制台 +
发布物料”，目标是让两个节点在受支持环境下完成注册、直连、中继兜底与跨区切换。

### 新增

- **自研隧道**：24B 外层头 + ChaCha20-Poly1305（40B 固定开销）、Noise IK 1-RTT、
  AAD 绑定目的公钥、2048 位重放窗口、软/硬重密钥与 30s 旧密钥宽限。
- **路径**：直连/对等中继/区域中继统一状态机，探测节奏（200ms×3 → 2s×5 → 5s×12 → 25/60s）、
  评分与升降级阈值、10s 最小驻留、60s 跨区抖动上限、按 RTT 选择归属中继与最近区域。
- **控制面**：机器密钥签名认证、节点密钥握手、netmap 全量/增量（序列号与缺口回退）、
  IPAM（IPv4/IPv6）、密钥轮换、吊销、relay 令牌签发与轮换、SQLite 增量迁移。
- **中继**：DERP 式帧、按节点公钥转发密文、令牌离线验签、PeerGone、home 声明、TLS 可选。
- **策略**：ACL 规则经 netmap 下发、agent 出/入双向执行（默认拒绝）；虚拟域名记录与 hosts 交接。
- **可观测**：control/agent `/metrics`、结构化日志与 `-log-level`、路径遥测（类型/RTT/切换原因）。
- **工程**：三二进制 CLI 与 `-version`、Web 控制台、Docker compose demo、OpenWrt 物料、
  release 脚本（4 目标 + SHA256）、CI（构建/测试/lint/预算/交叉编译/静态校验/release 上传）、
  性能与代码量预算门禁。

### 变更

- 数据面从 candy 的共享口令派生密钥改为每对节点独立会话密钥（无 WireGuard 依赖）。
- 中继从“明文按虚拟 IP 转发”改为“独立进程按公钥转发密文”。

### 已知限制

- Windows 无平台实现（不支持）；macOS/iOS/Android 仅接口桩，无外壳。
- 控制面单实例 SQLite；多副本（PostgreSQL、成员表列举、netmap 版本持久化）未实现。
- DNS 仅 hosts 交接，未内置 UDP 53 服务；ACL 仅节点网段/协议/端口粒度，无组/标签。
- 路径遥测 5s 尽力上报且仅当前生效路径；管理 REST 为单一共享令牌、无用户体系。
- OpenWrt 包、Docker compose、TUN/netns 真机链路与 TLS 中继握手**未在本仓库环境验证**：
  环境无 Docker、非 root、无 `/dev/net/tun`、无 netns 权限、无 OpenWrt SDK/设备。
- 密码学组合、重密钥/重放边界仍需第三方评审与 fuzz/属性测试补强。

### 验证

- 12 个包、149 条测试通过；lint 零告警；交叉编译覆盖 linux/arm64、darwin/arm64、android/arm64、
  openwrt mips/mipsle；代码预算 6777/6850 行。
- 性能（共享 vCPU，1200B）：密码学 Seal+Open ≈450 MB/s（2 allocs），端到端 ≈165 MB/s（5 allocs）。
