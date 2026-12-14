# sdwan

参考 Tailscale 组网机制、自研控制面与数据面的 SD-WAN 工具（不使用 WireGuard）。
同一仓库产出三个二进制：`agent`（节点）、`control`（协调器 + 管理面 + Web 控制台）、`relay`（区域中继）。
当前版本 **v0.1.0**（见 [VERSION](VERSION) 与 [CHANGELOG](CHANGELOG.md)）。

## 项目简介

candy / cacao 的隧道由共享口令派生密钥、中继明文转发、无握手与重放保护。本项目保留它们的
模块划分与运营模型，把数据面换成**每对节点独立的 Noise IK 会话 + ChaCha20-Poly1305 密文帧**，
控制面重做为**签名认证 + netmap 增量下发 + 可持久化的协调器**，并把中继拆成独立进程，
按公钥转发密文。目标是先打通“单 peer 直连 → 中继兜底 → 三路径选路”的主干，再逐步补齐
ACL、DNS、五端客户端与 OpenWrt。

## 快速开始（单机，单二进制）

```bash
# 1. 构建并启动（默认 127.0.0.1:8080 控制台 / 8443 控制通道，数据写入 ./data）
./scripts/quickstart.sh

# 2. 浏览器打开 http://127.0.0.1:8080/ ，首次进入会引导创建管理员
#    也可以用环境变量非交互初始化（CI/自动化）：
SDWAN_ADMIN_PASSWORD='change-me-now' ./scripts/quickstart.sh

# 3. 添加节点（需要 root 与 /dev/net/tun）：
sudo ./bin/agent -control ws://127.0.0.1:8443 -network 1 -tun sdwan0
```

`control` 是单二进制：SQLite、Web 控制台（Vue 3 已内嵌）与 API 都在同一个进程里，
不依赖外部静态目录或 CDN。默认只监听回环地址；对外提供服务时请置于 TLS 反代之后，
并修改默认管理员密码。

Docker（含 relay 与两个 agent 的完整 demo）：

```bash
cd deploy/docker && ./demo.sh
# 控制台：http://127.0.0.1:8080/  管理员：admin / sdwan-demo-pass（可用
# SDWAN_ADMIN_USER / SDWAN_ADMIN_PASSWORD 覆盖，生产务必修改）
```

## 特性

- **自研隧道**：24B 外层头 + 16B AEAD 标签、Noise IK 1-RTT、AAD 绑定目的公钥、2048 位重放窗口、
  软/硬重密钥（2^30 包/300s、2^31 包/360s）。
- **三路径选路**：直连（v6 优先）、对等中继、区域中继；评分 + 升级/降级阈值 + 10s 驻留 + 60s 抖动上限；
  归属区域全挂时按 RTT 切最近区域。
- **控制面**：机器密钥（Ed25519）挑战签名、节点密钥（X25519）握手、netmap 全量/增量（带序列号与缺口回退）、
  IPAM（v4/v6）、密钥轮换与吊销、SQLite 持久化。
- **中继**：DERP 式 `1B 类型 + 4B 长度` 帧、按节点公钥寻址、令牌离线验签、PeerGone、TLS 可选。
- **策略与命名**：ACL 规则编译进 netmap、agent 出/入双向执行（默认拒绝）；虚拟域名记录 + hosts 交接。
- **账户与安全**：管理员/普通用户两级角色、Argon2id 密码、会话吊销；登录失败按账号+IP 限流锁定；
  密码找回支持一次性令牌与可替换邮件 Sender（默认日志，可配 SMTP）；ACL/DNS/区域变更入审计。
- **可观测**：control/agent 的 `/metrics`、结构化日志（`-log-level`）。
- **交付物**：三二进制 CLI、`-version`、release 脚本（4 目标 + SHA256）、Docker compose demo、
  Web 控制台、OpenWrt 打包物料、Android/iOS 客户端（源码 + gomobile 桥接 + 构建脚本）、
  CI（构建/测试/lint/预算/交叉编译/静态校验/release 上传）。

## 架构

```
                    ┌──────────────────────────────┐
                    │  control（协调器 + 管理面）   │
                    │  WS 认证 · netmap 增量 · IPAM  │
                    │  ACL/DNS 配置 · 令牌签发       │
                    │  /metrics · Web 控制台         │
                    └───────┬──────────────┬───────┘
            控制通道(8443)  │              │  管理 REST(8080)
        ┌───────────────────┘              └──────────────┐
        │                                                 │
┌───────▼────────┐   UDP 41641（密文帧/探测）   ┌──────────▼───────┐
│ agent A        │◄────────────────────────────►│ agent B          │
│ TUN·ACL·DNS    │                              │ TUN·ACL·DNS      │
│ 隧道·选路      │──┐                        ┌──│ 隧道·选路        │
└────────────────┘  │  TLS 443（密文帧）       │  └──────────────────┘
                    └────────► relay ◄─────────┘
                        按节点公钥转发，不可解密
```

| 模块 | 职责 | 目录 |
| --- | --- | --- |
| 数据面 | 帧、Noise 握手、会话、重放、重密钥 | `internal/tunnel` |
| 选路 | 候选、探测、评分、状态机、跨区降级 | `internal/path` |
| 控制面 | WS 客户端/服务端、netmap、策略仓库、管理 REST | `internal/control` |
| 中继 | 密文转发、令牌验签、home | `internal/relay` |
| 平台 | TUN、路由、地址热更新（含回滚） | `internal/platform` |
| 装配 | 唯一同时依赖上述模块的包 | `internal/agent` |

## 目录结构

```
cmd/{agent,control,relay}/   三个进程入口与 flag
internal/proto/              共享值类型
internal/tunnel/             自研隧道（帧/握手/会话/重放）
internal/path/               候选、探测、选路、NAT 分类
internal/netmap/             网络视图与增量应用
internal/acl/                规则执行引擎（默认拒绝）
internal/dns/                虚拟域解析与 hosts 交接
internal/control/            控制面客户端、协调器、管理 REST、策略仓库
internal/relay/              中继客户端/服务端与帧编解码
internal/store/              持久化契约 + SQLite 子包（迁移）
internal/token/              Ed25519 中继令牌
internal/platform/           TUN/路由/地址（平台实现 + 桩）
internal/agent/              装配层与数据流
internal/{metrics,logging}/  最小指标与结构化日志
web/                         Vue3 控制台（内嵌进二进制，含 vendor）
clients/openwrt/             package Makefile、procd、UCI、nft、dnsmasq
clients/android/             Kotlin + Compose + VpnService 客户端
clients/ios/                 SwiftUI + NEPacketTunnelProvider 客户端
clients/bridge/              gomobile 桥接层（Android AAR / iOS XCFramework）
deploy/docker/               compose 一键两节点 demo
docs/                        设计、CLI、runbook、预算、交付清单
scripts/                     构建/发布/校验/冒烟/E2E 脚本
```

## 构建

```bash
go build ./...                  # 编译校验
make check                      # 格式/vet/依赖方向/代码预算/单测
./scripts/release.sh            # 发布包 + SHA256SUMS
./bin/agent -version            # 版本由 ldflags 注入
```

前置条件：Go 1.22+；`iproute2`、`iptables`/`nftables`；运行 agent 需 root（或 `CAP_NET_ADMIN`）
与 `/dev/net/tun`。发布目标：linux amd64/arm64、openwrt mips/mipsle。

实测发布产物：amd64 8.9MB、arm64 8.0MB、mipsle 4.2MB、mips 4.3MB（tar.gz）；
`sha256sum -c SHA256SUMS` 通过。

## CLI 与配置

| 二进制 | 关键参数 |
| --- | --- |
| `control` | `-listen`(8443) `-admin-listen`(8080) `-storage` `-token-key` `-admin-user/-admin-password`(首次引导) `-admin-token`(兼容) `-web-root`(默认内嵌) `-log-level` |
| `relay` | `-listen`(9443) `-region` `-token-pub` `-tls-cert/-tls-key` `-log-level` |
| `agent` | `-listen`(41641) `-control` `-network` `-tun` `-mtu`(1240) `-relay-region` `-machine-key` `-node-key` `-dns-hosts` `-metrics-listen` `-log-level` |

完整说明与 REST 示例见 [docs/cli.md](docs/cli.md)。

## 控制台

`control` 在管理端口托管内嵌控制台（Vue 3 本地 vendor + 原生 JS + 手写 CSS，无构建步骤）：

- 首次启动引导创建管理员；登录后按角色展示页签；
- 概览（设备/在线/中继/账户/策略统计，可维护中继区域）、设备（路径类型、RTT、切换原因）、
  ACL 与 DNS 在线编辑；
- 用户管理（创建、启停、重置密码、吊销会话、删除）、系统设置（站点名/注册开关/会话时长）、
  操作审计（分页 + 动作过滤）、我的账户（改密 + 会话列表/吊销）。

界面遵循 `frontend-ui-spec` 的 `--ds-*` 设计变量，禁用玻璃拟态、装饰性渐变与 3D。
API 说明见 [docs/api.md](docs/api.md)。

## OpenWrt

`clients/openwrt/` 提供 package Makefile、procd init、UCI 配置、独立 nft 表（中继 443 限速 +
TUN MSS 钳制）与 dnsmasq 接入脚本；产物可用 SDK 构建，或用 `scripts/package-openwrt.sh` 从发布
二进制组装 ipk。**未在真机/opkg 验证**（见已知限制）。

## 移动端（Android / iOS）

移动端只做系统外壳：系统 TUN、socket 保护、登录/节点/连接状态界面；协议、Noise 握手、
选路、中继与 ACL 全部复用同一套 Go 引擎（`internal/agent`），引擎行为不变。

| 平台 | 技术栈 | TUN 注入 | 状态 |
| --- | --- | --- | --- |
| Android | Kotlin + Compose + `VpnService` + 前台服务 | `detachFd()` → Go | ✅ `assembleDebug` 与 JVM 单测（10/10）通过；UI 测试源码已写，无模拟器未跑 |
| iOS | SwiftUI + `NEPacketTunnelProvider` + XCTest | `NEPacketTunnelFlow` → Go | ⚠️ 源码与 Xcode 工程已完成，**未编译**（本环境无 Xcode，见下） |

- 桥接层 `clients/bridge` 用 `gomobile bind` 产出 AAR / XCFramework，暴露
  `Prepare`（先取 netmap）、`Start(tunFd)` / `StartPacketFlow`、`Stop`、`Status` 等接口；
  密钥由 Android Keystore / iOS Keychain 保管，Go 侧不落盘。
- 连接分两阶段：先向控制面取 netmap，得到本机虚拟地址、对端与子网路由，再建立 TUN
  （Android/iOS 都只允许在建接口时下发地址与路由）。
- Android 在 bind 前调用 `VpnService.protect()`，并用
  `addDisallowedApplication(自身包名)` 保证控制面/中继流量不回环；运行期路由不可热改，
  netmap 新增路由需重连。
- iOS 通过 App Group 共享非敏感配置，私钥存 Keychain；扩展内存上限约 15MB，
  packetFlow 队列上限 256 包。Network Extension 需要开发者账号与
  `packet-tunnel-provider` entitlement。

构建与实测明细、权限/Entitlement 对照、两端后台限制与风险见
[clients/README.md](clients/README.md)。

真实浏览器 E2E（需要 Chromium；本仓库环境用预装 Chrome 验证）：

```bash
cd web && npm install
CHROMIUM_PATH=/opt/google/chrome/chrome ../scripts/e2e-console.sh
```

```bash
# Android（Linux/macOS，需 JDK 17 + SDK + NDK）
./clients/android/scripts/build-aar.sh
cd clients/android && ./gradlew :app:assembleDebug :app:testDebugUnitTest

# iOS（仅 macOS + Xcode）
./clients/ios/scripts/build-xcframework.sh
cd clients/ios && xcodebuild -project SdwanApp.xcodeproj -scheme SdwanApp build
```

## Docker demo

```bash
cd deploy/docker && ./demo.sh
```

compose 自举网络与区域，起 control + relay + agent-a/agent-b（`NET_ADMIN`、`/dev/net/tun`），
等两节点在线后执行 A ping B 并打印指标。**本仓库环境无 Docker，未执行**。

## 部署形态

| 形态 | 组成 |
| --- | --- |
| 本地 demo | control + relay + 2 agent（compose 或 netns 脚本） |
| 单区生产 | control ×1（SQLite）+ relay ×2（按 RTT 选 home）+ agent ×N |
| 多区生产 | control ×2 + PostgreSQL（待实现）+ 每区 relay ≥2 + agent 按延迟选 home |
| 边缘 / OpenWrt | 路由器跑 agent，就近 relay，条件满足时兼任对等中继 |

## 指标与日志

- `control` 管理端口 `/metrics`（免令牌）：设备总数/在线、中继区域、ACL/DNS 条目、路径类型分布。
- `agent` `-metrics-listen`：对端数、生效路径数、隧道会话数、ACL 允许/拒绝计数。
- 三个二进制统一 slog 结构化日志（`time/level/msg` + 业务字段），级别由 `-log-level` 控制。

真机验证步骤与预期输出见 [docs/runbook.md](docs/runbook.md)；能力与验证矩阵见
[docs/delivery.md](docs/delivery.md)。

## 版本

当前 **v0.1.0**。版本号以 [VERSION](VERSION) 为准；二进制版本由构建期
`-ldflags -X sdwan/internal/version.{Version,Commit,Date}` 注入，`-version` 可查。

## 许可证

本项目使用仓库根目录的 **GNU GPL v3**（见 [LICENSE](LICENSE)）。

## AI 协作开发

本仓库主要由 AI Agent 在人工设定的目标与约束下实现，措辞与范围如实说明：

- **实现**：需求拆解、包结构、协议实现、测试、文档与脚本均由 AI 生成；每次改动都经过
  `go build`/`go vet`/`go test`/`gofmt`/`golangci-lint`/依赖规则/代码预算/交叉编译的门禁检查。
- **测试与检查**：当前 14 个测试包、173 条 Go 测试、26 条 Web 测试与 4 条 Playwright
  真实浏览器 E2E 通过；
  密码学基准约 450 MB/s、端到端约 165 MB/s；代码预算 9156/9700 行；
  CI 覆盖构建、测试、lint、预算、交叉编译（含 openwrt mips/mipsle）、
  shell/YAML 静态校验与 release 产物上传。
- **需人工复核**：密码学组合与 Noise 用法、重密钥/重放边界的属性测试、ACL 语义与默认拒绝策略、
  生产级 TLS/认证部署、OpenWrt/Docker/移动端真机行为。上述项中，凡本环境无法验证的均在
  [docs/delivery.md](docs/delivery.md) 与 [docs/runbook.md](docs/runbook.md) 标注为“未验证”。
- **不作为生产承诺**：v0.1.0 是功能闭环的技术预览版本，真机网络矩阵尚未跑完。

## 文档索引

| 文档 | 内容 |
| --- | --- |
| [docs/cli.md](docs/cli.md) | 三个二进制的参数、REST 示例、控制台与版本 |
| [docs/api.md](docs/api.md) | 控制台 API v1：鉴权、错误码、分页、幂等与端点 |
| [docs/runbook.md](docs/runbook.md) | 真机验证步骤、预期输出、排错清单 |
| [docs/delivery.md](docs/delivery.md) | 能力清单、已验证/未验证项与原因、部署形态、下一步 |
| [docs/performance-budget.md](docs/performance-budget.md) | 性能与代码量预算、基准方法、优化记录 |
| [docs/netlink-assessment.md](docs/netlink-assessment.md) | 是否用 netlink 替换 `ip` 命令的评估 |
| [CHANGELOG.md](CHANGELOG.md) | v0.1.0 范围与已知限制 |

## 已知限制

- Windows 无平台实现，不支持；macOS 无客户端。Android/iOS 客户端已提供源码与构建脚本，
  Android 完成编译与 JVM 单测，iOS 未编译（无 Xcode），真机网络矩阵均未验证。
- 控制面单实例 SQLite；多副本需 PostgreSQL 与成员表列表能力（未实现）。
- DNS 目前只提供 hosts 交接，未内置 UDP 53 服务；ACL 仅按节点虚拟网段/协议/端口匹配。
- 路径遥测为 5s 尽力上报，仅当前生效路径；控制面为单实例 SQLite，账户会话与审计也存于同一库。
- Docker compose、TUN/netns 链路、OpenWrt ipk 与 TLS 中继握手未在本环境验证，原因见交付清单。
