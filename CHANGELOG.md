# Changelog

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
