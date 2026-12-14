# 性能与代码量预算（验收门槛）

> 配套评估：地址/路由是否改用 netlink 见 [netlink-assessment.md](netlink-assessment.md)（结论：暂不替换）。
>
> 适用：`phase0/skeleton` 之后的实现阶段。阶段 T1–T3 的直连链路以本文作为性能与规模门槛；
> 后续三路径、中继、移动端沿用同一方法扩展。
> 全部数字均为可复现基准，命令见 §2；机器不同会显著影响绝对值，**判定请以本机基线为准**。

## 1. 门槛与实测

### 1.1 性能预算

| 指标 | 门槛 | 当前实测（中位） | 判定 |
| --- | --- | --- | --- |
| 密码学/帧 `Seal+Open`（1200B） | ≥ 300 MB/s | 443–449 MB/s（2.67–2.71 µs/op） | 通过 |
| 单 peer 直连端到端（1200B） | ≥ 120 MB/s（≈10 万包/秒） | 191–208 MB/s（5.8–6.3 µs/op，≈16–17 万包/秒） | 通过 |
| 每包堆分配（端到端） | ≤ 6 次 | 5 次 | 通过 |
| 帧开销 | 固定 40B（24B 头 + 16B 标签） | 40B | 通过 |
| 默认内层 MTU | 1240（外层 1280） | 1240 | 通过 |

说明：

- “端到端”指 `TUN 读包 → ChaCha20-Poly1305 加密 → loopback UDP → 解密 → 对端 TUN 写包`，
  不含 TUN 驱动与内核协议栈成本，也不含探测/选路开销（选路在独立 goroutine，按 200ms~60s 节奏运行）。
- 实测环境：Intel Xeon 8582C 容器，5 vCPU，Linux amd64，Go 1.25 工具链（`go.mod` 声明 1.22）。
- 该环境为共享 vCPU，同一配置 5 次采样抖动可达 ±20%，因此门槛取保守下沿（120 MB/s）；
  同时保留分配次数作为稳定口径（分配次数不随负载抖动）。

### 1.2 代码量预算

非测试、非空行、非注释的 Go 代码行数（口径由脚本实现）：

| 包 | 预算 | 当前 |
| --- | --- | --- |
| `internal/tunnel` | 1200 | 1086 |
| `internal/control` | 3000 | 2878 |
| `internal/path` | 700 | 636 |
| `internal/agent` | 1350 | 1286 |
| `internal/store`（含 `sqlite` 子包） | 1000 | 928 |
| `internal/platform` | 500 | 379 |
| `internal/netmap` | 260 | 203 |
| `internal/token` | 120 | 83 |
| `internal/auth`（控制台账户） | 320 | 261 |
| `internal/relay` | 520 | 446 |
| `internal/proto` | 80 | 75 |
| `internal/acl` | 160 | 126 |
| `internal/dns` | 120 | 93 |
| `internal/compat` | 40 | 10 |
| `internal/control/policy` | 40 | 3 |
| `cmd/agent` | 170 | 155 |
| `cmd/control` | 250 | 228 |
| `cmd/relay` | 90 | 88 |
| `clients/bridge`（移动端桥接） | 780 | 722 |
| `internal/mail`（密码找回邮件） | 140 | 97 |
| **合计** | **10400** | **9789** |

本轮（完整性补齐：账户体系 + 管理后台）新增 `internal/auth`（密码/令牌原语 121 行）、
SQLite 账户表与查询（约 490 行，计入 `internal/store`）、API v1 与鉴权/错误码/分页/幂等
（约 950 行，计入 `internal/control`）、启动引导与内嵌资源（`cmd/control` +74 行）；
按同样口径上调 `internal/control`（1650→2700）、`internal/store`（400→900）、
`cmd/control`（145→220），新增 `internal/auth`（180），合计 7630→**9700**。

本轮（安全与运维补齐）新增登录失败限流器与用户名/邮箱策略（`internal/auth` +139 行）、
密码重置表与查询（`internal/store` +69 行）、忘记/重置密码与审计统一错误体
（`internal/control` +299 行）、SMTP 标志（`cmd/control` +23 行）与
`internal/mail`（97 行）；按同口径上调 `internal/control`（2700→3000）、
`internal/store`（900→1000）、`internal/auth`（180→320）、`cmd/control`（220→250），
新增 `internal/mail`（140），合计 9700→**10400**。

移动端桥接层（`clients/bridge`）单独计入预算：它只做系统 TUN（Android fd / iOS
packetFlow）、socket protect、netmap 预取与状态回传，协议/握手/选路全部复用
`internal/agent`；引擎侧仅新增一个可选的 `agent.Deps.ListenUDP`（约 10 行，默认路径不变）。

本轮（compose demo / 指标 / 结构化日志）新增最小指标包（15 行）、control 与 agent 的
`/metrics`（约 85 行）、`-log-level` 与 slog 结构化日志（约 55 行），并删除**无调用方**的
Go 侧 MSS 钳制实现（-24 行，钳制交给 OpenWrt nft 规则）。按 §1.2 上调 `agent`（1250→1350）、
`cmd/agent`（150→170）、`cmd/control`（130→145）与合计（6700→**6850**）。

上一轮（发布与 OpenWrt 收口）新增 `internal/version` 与三个 `-version` 入口（约 18 行），
先精简 relay 信封解析 6 行（内联到收发两处），合计 6688/6700（余 12）。

上一轮（路径遥测 + REST 认证）新增 agent 侧路径上报（约 30 行）、control 遥测仓库与
`/devices` 路径字段（约 45 行）、管理 REST 常量时间令牌认证（约 25 行）；先精简旧代码约 24 行
（重复 DNS 记录拷贝、`netQuery`、MSS 规则拼装、设备构造等），合计预算 6620→**6700**（余 30），
`control` 单项 1550→1650。

上一轮（Web 控制台）Go 侧只加 `/devices` JSON 与静态托管（约 25 行）；为守住余量先精简旧代码 14 行
（ACL 冗余版本字段、DNS 未用上游字段、`platform.OuterMTU`、设备响应构造），
合计预算由 6600 微调至 **6620**（余 17 行），前端 HTML/CSS/JS 不计入 Go 代码预算。

上一轮（ACL + DNS）在 400 行余量内新增：ACL 引擎（131 行）、DNS 解析器与 hosts 交接（96 行）、
netmap/proto 的规则与记录字段（约 20 行）、control 策略仓库与 ACL/DNS REST（约 100 行）、
agent 执行面接线（约 45 行）。因单项逼近上限，按 §1.2 调整 `acl`（60→160）、`dns`（60→120）、
`agent`（1200→1250）、`control`（1450→1550）四项，**合计预算 6600 未上调**。

上一轮（真实链路验证）新增三个 CLI 的可执行入口（control/agent/relay，+241 行）与
relay 区域表的管理 REST（+43 行）、`Store.UpsertNetwork`（+12 行）；
按 §1.2 上调 `cmd/*` 单项预算与合计（6400→6600），其余包未动。

上一轮（收口：持久化 + 增量 netmap + 精简）新增持久化与增量下发后，通过去重（撤销推送复用广播）、
移除未使用字段/函数（`transport`、`switches`、`itoa`、`networkError`、`encodeNode`、`lookupMemberLocked`）、
把测试专用方法移入 `_test.go`，合计从 5900 降到 **5895**，未上调任何预算。

上一轮（地址/路由热应用 + 中继 RTT 选优与故障切换）上调 `agent`（1000→1200）、`platform`（420→500）
与合计（6000→6400）：新增 platform 的地址增删与回滚（+72 行）、agent 的 netmap 自配置协调器（+110 行）、
中继候选池与 RTT 选优/故障切换（+80 行）。

上一轮（control 接入 agent）上调 `agent`（640→1000）与合计（5600→6000）：
新增 netmap 驱动的多对端表、虚拟 IP 路由、区域/对等中继链路管理（含令牌轮换重建），
共 +320 行；control 侧净增 87 行（relay 区域下发、令牌轮换、对等中继广告），仍在 1450 内。

上一轮（T3.3/T3.4/T1.6/T3.6）按 §1.2 流程上调了 `relay`/`platform`/`path`/`agent` 与合计预算：
新增中继服务端与客户端（454 行）、NAT 分类与中继选路（+96 行）、TUN 地址/路由/MSS（+152 行）、
中继接入 agent（+137 行）。未新增抽象层，均为协议与状态机的必要实现。

门禁：`./scripts/check-codebudget.sh`（已接入 `make check` 与 CI）。超限处理顺序：

1. 先拆职责或删除无用抽象（优先）；
2. 确属必要复杂度时，在此文档上调预算并写明理由与替代方案；
3. 不允许只改脚本不改文档。

## 2. 如何复现

```bash
# 端到端 + 密码学基准（默认 3 次、每次 2s）
./scripts/bench.sh

# 严格模式：低于门槛即失败（用于发版前）
STRICT=1 ./scripts/bench.sh

# 代码量预算
./scripts/check-codebudget.sh
```

基准实现位置：

- `internal/tunnel/bench_test.go`：`BenchmarkSealOpen`（纯密码学 + 帧编解码）。
- `internal/agent/agent_test.go`：`BenchmarkDirectPipeline`（内存 TUN + 真实 loopback UDP + 真实握手）。

`BenchmarkDirectPipeline` 的测量方式：注入侧以“在途包窗口 128”限速，保证内核 UDP 缓冲不溢出丢包、
管道保持饱和；发送完成后等待接收计数达到 `b.N`，因此统计的是**端到端完成吞吐**而非发送速率。

注意：`-cpu=1` 时基准侧的忙等会与 agent 抢同一核，数值（约 70 µs/包）不代表单核成本，不作为门槛依据。

## 3. 优化记录

| # | 改动 | 依据 | 效果（同机 A/B） |
| --- | --- | --- | --- |
| 1 | `Session.Seal` 由“先分配 24B 头 + AEAD 再分配一次”改为**一次分配**（`AppendHeader` 直接写入目标缓冲，AEAD 复用其剩余容量） | 每包两次分配、两次长度检查 | 端到端分配 10 → 9 次；密码学路径 7 → 6 次 |
| 2 | `nonce` 与 `AAD` 改为 `sync.Pool` 复用（`scratch`） | 栈上数组传入接口后逃逸，每包 4 次小分配 | 密码学 6 → **2** 次分配；端到端 9 → **5** 次 |
| 3 | 接收热路径先 `PeekType` 分派，探测帧不再进入会话层 | 原先每包先走一次探测解析（完整头部解析 + 2 次 map 查找）再进会话层 | 每包少一次完整解析；CPU 收益小于测量噪声，保留以简化数据流 |
| 4 | 层级遗漏修复：`Session.Seal/Open` 在 `Close` 并发时可能读到已置空的 AEAD | 代码审查发现（close 与发送并发） | 消除潜在 panic；不加锁热路径，仅在锁内复制接口值 |
| 5 | 依赖隔离：SQLite 驱动从 `internal/store` 拆到 `internal/store/sqlite` 子包，并加 mips 构建约束 | `agent` 经 `control → store` 把整条驱动链拖进二进制；OpenWrt/mips 直接构建失败 | `agent` 二进制 8.6MB → **1.9MB**；`GOOS=linux GOARCH=mipsle -tags openwrt` 可构建；`control`/`relay` 依赖树不含数据库 |

A/B 原始数据（同机连续测量，1200B）：

```
优化前  BenchmarkSealOpen        7 allocs/op   2504–2595 ns/op   462–479 MB/s
优化后  BenchmarkSealOpen        2 allocs/op   2510–2542 ns/op   472–478 MB/s

优化前  BenchmarkDirectPipeline 10 allocs/op   5154–5227 ns/op   229–233 MB/s
优化后  BenchmarkDirectPipeline  5 allocs/op   5059–6209 ns/op   193–237 MB/s
```

结论：端到端吞吐在共享 vCPU 噪声内（±5%），**分配次数减半**是稳定收益，保留 #1/#2；
#3 属于结构简化（少一层无谓解析），同样保留。

## 4. 后续阶段的门槛（待启用）

| 阶段 | 指标 | 建议门槛 |
| --- | --- | --- |
| T3.3/T3.4 中继 | 单中继转发吞吐 | 本机单跳观测 120–200 MB/s（共享 vCPU 抖动大），暂不设门禁；生产 4 vCPU ≥500 MB/s 待专用机校准后再固化为门槛 |
| T3.3 对等中继 | 切换时丢包 | < 0.1%（切换 10 次统计） |
| T3.6 双栈 | v6/v4 候选探测收敛 | v6 首个 PONG ≤ 1s，v4 ≤ 1.5s |
| T5 移动端 | 常驻内存 / 峰值 | iOS ≤ 50MB，Android ≤ 50MB，桌面 ≤ 60MB |
| T6 OpenWrt | MT7621A 吞吐 | ≥ 100 Mbps（用户态，未启用多路径） |

门槛落地方式与本文一致：先加基准，再在 CI 或发版脚本中以 `STRICT=1` 执行。
