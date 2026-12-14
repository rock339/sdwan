# sdwan 优化前勘察清单

> **状态：本文件是勘察快照，事实以当时代码为准。** 其中的 B0–B5 与数据面热路径项已在
> `feat/complete` 分支修复，前后对比见 [performance-budget.md](performance-budget.md) §3。
>
> 本轮只勘察，**未修改任何代码、未提交**（`git status` 为空，分支 `trae/agent-43005d37905d29d8`）。
> 全部数字来自本机实测或仓库代码事实；需要特权/真机的项已单独标注「未测」并给出命令。
> 实测环境：AMD EPYC 9Y24（5 vCPU，共享）、Linux amd64、Go 1.25.1、SQLite(modernc) WAL、`-benchtime 2s -count 3`。

---

## 0. 结论摘要（先看这 9 条）

1. **Linux agent 的 TUN 虚拟地址从来没被配置**：`NewAddrManager()` 无任何调用方，`Deps` 里也没有 AddrManager，`reconcileAddrs` 永不执行 → netmap 分配的 10.0.0.x 不会落到 `sdwan0`。这是「功能不通」级别，不是性能问题。
2. **OpenWrt / macOS 桌面版一启动就 panic**：`platform_*.go` 里 `NewTunProvider/NewRouteManager/...` 全是 `panic("not implemented")`，而 `openwrt` 的 init 脚本启动的正是 `cmd/agent`。CI 的 cross build 只编译不运行，所以门禁是绿的。
2. **直连选路结果不影响发包**：`sendFrame` 只区分「直连 / 中继」，直连永远发往 netmap 里的 `endpoints[0]`，探测出来的最优候选（含 v6、含学到的 NAT 端点）只参与打分。选路层每 100ms 起的探测协程在直连场景基本是空转。
3. **性能最大头是 GC，不是加密**：每包 5 次分配 / 2887 B；在 `/tmp` 原型里把 2 次 `make` 换成缓冲复用后，密码学路径 1958→1244 ns（**1.55×**）、端到端 7631→6493 ns（**1.18×**），垃圾量 2887→385 B/op（-87%）。
4. **控制面广播是 O(N²) 且持锁做 SQL**：200 成员时一次广播 ≈ 20 ms，全程占着 `s.mu`，期间所有 agent 的认证/心跳都被阻塞。
5. **登录存在 16× 时间侧信道**：存在的用户+错密码 32.6 ms，不存在的用户 2.0 ms（实测），用户名可枚举。
6. **重置令牌默认写进日志**（未配 SMTP 时），等价于把账号重置凭据落盘到 stdout。
7. **净可删 149 行**纯死代码（含 1 个会 panic 的包，另有 23 行测试专用代码可下沉 `_test.go`）；若放弃地址热更新路线则可删 259 行。`internal/compat`、`path.Transport` 参数、`acl.Direction` 属于「只为抽象而抽象」。
8. 前端设计变量执行得很好（`:root` 之外 0 处硬编码色值），缺口集中在**键盘/无障碍、加载态一致性、无 lint/typecheck**。

---

## 1. 代码构成

### 1.1 行数（按模块）

Go 总计 **18108 行 / 108 文件**；其中非测试有效代码 **9789 行**，与 `docs/performance-budget.md` 预算表逐项吻合（唯一差异：`internal/auth` 本机计 267 行，文档 261 行，因新增 `email.go`）。

| 模块 | 有效代码 | 测试 | 形态判断 |
| --- | --- | --- | --- |
| `internal/control` | 2878 | 1718 | 最大；`api.go` 单文件 1262 行，可拆 5 块 |
| `internal/agent` | 1286 | 1406 | 装配层，合理 |
| `internal/tunnel` | 1086 | 952 | 数据面核心，密度高，无冗余 |
| `internal/store`(+sqlite) | 928 | 347 | 迁移+SQL，OK |
| `internal/path` | 636 | 532 | 状态机，OK |
| `internal/relay` | 446 | 164 | OK |
| `internal/platform` | 379 | 195 | 有 3 个未接线实现（见 1.3） |
| `internal/auth` | 267 | 175 | OK |
| `internal/netmap` | 203 | 240 | OK |
| `internal/acl` | 126 | 79 | `Direction` 参数未使用 |
| `internal/mail` | 97 | 0 | 含测试专用 `FakeSender` |
| `internal/dns` | 93 | 56 | 上游转发未实现（参数被丢弃） |
| `internal/token` | 83 | 123 | OK |
| `internal/proto` | 75 | 0 | 含 5 个从未赋值的字段/枚举 |
| `internal/metrics` | 16 | 19 | OK |
| `internal/logging` | 22 | 0 | OK |
| `internal/compat` | 10 | 0 | **整包死代码（panic）** |
| `cmd/*` | 471 | 0 | OK |
| `clients/bridge` (Go) | ~722 | 157 | gomobile 绑定，必要 |

非 Go：`clients/` 38 文件 **4969 行**（Kotlin ≈2120、Swift ≈1675、Go 桥 ≈1046、OpenWrt/脚本），`web/` **2248 行**（`app.js` 1065、`style.css` 504、测试 518、e2e 121），`scripts/` 771，`docs/` 845。

### 1.2 跨端重复实现（同一逻辑写 3 遍）

| # | 逻辑 | 三处实现 | 说明 / 可压缩 |
| --- | --- | --- | --- |
| D1 | 设计令牌（颜色） | `web/style.css:1-60`、`clients/android/.../theme/Theme.kt:22-45`、`clients/ios/SdwanApp/Theme.swift:5-24` | 同一套 light/dark 色值在 3 处逐字维护（`0xF6F7F9`/`#F6F7F9`/`LightBgBase`）。建议生成：以 `style.css` 为单一源，脚本产出 Kotlin/Swift 常量。**漂移已存在**：iOS `danger` = `0xC0392B`，Web/Kotlin = `#B42318`。 |
| D2 | 桥接 JSON 组装 | `EngineFacade.kt:157-185`（`engineJson/prepareJson`）、`SdwanModels.swift:157-181`（`engineJSON/prepareJSON`） | 4 个函数体几乎逐行相同，且字段名必须与 `clients/bridge/config.go:36-53` 手动对齐；漏一个字段只在真机报错。 |
| D3 | 桥接 JSON 解析模型 | `clients/bridge/config.go:100-174`(Go) / `EngineFacade.kt:76-145`(Kotlin) / `SdwanModels.swift:114-216`(Swift) | `NetInfo/NetConfig`、`PeerInfo/PeerView`、`EngineStatus`、`KeyMaterial` 四组结构 3 份定义，约 360 行。 |
| D4 | CIDR 拆分 | `AndroidVpnPlatform.kt:58-63`(`splitCidr`)、`SdwanModels.swift:219-225`(`splitCIDR`) | 同逻辑不同命名；`ipv4SubnetMask`(Swift:228-238) 仅 iOS 有，Android 用前缀长度 → 语义已分叉。 |
| D5 | 隧道状态机 | `net/ TunnelController.kt:11-16`(Idle/Establishing/Active/Failed)、`SdwanModels.swift:21-112`(TunnelPhase+StateMachine)、`clients/bridge/config.go:160`(`stopped/connecting/connected/error`) | **三套词表**：Go 发 `connected`，Kotlin 判 `state == "connected"` 后映射到 `Active`。任何一端加状态都会静默错配。 |
| D6 | 节点表渲染 | `web/app.js` DevicesPage、`Screens.kt`、`NodeListView.swift` | 展示字段（key 前 12 字符、addrs、online）一致但格式化各自实现；`shortKey` 在 Kotlin:69 与 Swift:122-124 各写一遍。 |

### 1.3 死代码 / 只为抽象而抽象

`deadcode -test ./internal/... ./cmd/...` 结果（已排除 gomobile 绑定包的假阳性）：

| # | 条目 | 证据 | 可删行数 |
| --- | --- | --- | --- |
| X1 | `internal/compat` 整包：`NewAdapter()` 直接 `panic("not implemented")` | `compat/legacy.go:16`，无调用方 | **10**（含 package 注释） |
| X2 | `platform.NewAddrManager` / `linuxAddrs.SetAddrs` / `rollbackAddrs` / `readInterfaceAddrs`（整个 `addr_linux.go` 仅此一处实现） | `addr_linux.go:13,16,66,76` 全不可达 | **≈82**（整文件；删除前必须先按 B1 接线，二选一） |
| X3 | `platform.MSS` / `clampPositive`（文档已声明 MSS 交给 nft） | `mtu.go:25,34` | **20** |
| X4 | `platform.NewDNSManager` / `NewKeyStore`（linux/darwin/android/openwrt 四份，均无调用方） | `platform_linux.go:6,9`、`platform_darwin.go:12,15`、`platform_android.go`、`platform_openwrt.go` 同名函数 | **≈24** |
| X5 | `mail.FakeSender`（生产文件里的测试替身） | `mail/mail.go:98-121`，仅 `api_test.go` 使用 | **23**（移到 `_test.go`） |
| X6 | `control.NewAdminHandler`（薄包装，cmd 用 WithOptions） | `admin.go:42` | **7** |
| X7 | `control.NewClient`（永远返回 `ErrMissingMachineKey`） | `client.go:58` | **13** |
| X8 | `control/policy.Compile`（7 行的空壳包） | `policy/compile.go:7` | **7** |
| X9 | `dns.NewServer` + `NewResolver` 的 `_ []netip.Addr` 参数 | `dns/contract.go:38`、`dns/resolver.go:23` | **12** |
| X10 | `auth.Limiter.ResetAll`（注释写"运维使用"，实际无入口） | `auth/limiter.go:117` | **7** |
| X11 | `tunnel.AAD`（热路径改用 `AppendAAD`） | `tunnel/frame.go:106` | **5** |
| X12 | `tunnel.NewManager`（无 transport 的构造器，仅测试） | `tunnel/manager.go:55` | **5** |
| X13 | `path.Transport` 接口 + `NewManager(p,s,t Transport)` 的 `t` 参数从未使用 | `path/contract.go:63-64`、`manager.go:75` | **12** |
| X14 | `path.UDPTransport.Endpoint()`（仅测试） | `path/udp.go:52` | **6** |
| X15 | `proto` 从未赋值的字段/枚举：`EndpointSTUN/Mapped`、`Endpoint.Priority/Expires`、`NATPublic/NATADM/NATStateful`、`DNSRoute`/`DNSConfig.Routes`、`Self.Tags` | `proto/types.go:28,29,62,63,40,44,50,98,113`；`ClassifyNAT` 只产出 Blocked/Open/EIM/APDM → `nat.go:39` 两个 case 不可达 | **≈28** |
| X16 | `path.StateFailed` 从未被赋值（只在 `manager.go:307` 读） | `contract.go:30` | **2** |
| X17 | `acl.Direction` 参数被完全忽略（Egress/Ingress 规则无法区分） | `acl/engine.go:32`（`_ Direction`） | 抽象占位，**不能直接删**（要么实现，要么删方向维度） |
| X18 | `relay/client.go:72-75` 连续设置两次 `SetWriteDeadline`，第一次必然被覆盖 | 死语句 | **3** |

**合计（按行数逐项相加）**：

- **无条件可删 = 149 行**：X1(10) + X3(20) + X4(24) + X6(7) + X7(13) + X8(7) + X9(12) + X10(7) + X11(5) + X12(5) + X14(6) + X15(28) + X16(2) + X18(3)。
- **含轻度重构可删 = 161 行**：再加 X13(12，删 `path.Transport` 与未用参数，`NewManager` 调用点需同步改 1 处)。
- **若放弃「地址热更新」这条路 = 259 行**：再加上 X2(82)，并同步删 `agent.reconcileAddrs`(23) 与 `platform.AddrManager` 接口(5)。
- X5(23) 只是从生产文件下沉到 `_test.go`，不减总行数，但让 `mail` 生产代码干净。
- X17 是抽象占位，**要么实现按方向匹配，要么删掉 `Direction` 维度**，不计入删除行数。

> 结论：**推荐先按 B1 接线（保留 X2）**，此时可零功能损失删除 **149 行**（约占非测试代码 1.5%），并消除 X1 这个 panic 入口。

---

## 2. 性能基线

### 2.1 已测（本机）

| 指标 | 命令 | 结果（中位） | 分配 |
| --- | --- | --- | --- |
| 密码学/帧 `Seal+Open`（1200B） | `go test ./internal/tunnel/ -bench BenchmarkSealOpen -benchtime 2s -count 3 -benchmem` | **1958–2271 ns/op，528–613 MB/s** | 2 allocs，2560 B/op |
| 单 peer 端到端（TUN→加密→loopback UDP→解密→TUN） | `go test ./internal/agent/ -bench BenchmarkDirectPipeline -benchtime 2s -count 3 -benchmem` | **7631–7960 ns/op，150–164 MB/s（≈12.5–13 万包/秒）** | 5 allocs，2887 B/op |
| 帧开销 | 代码常量 `HeaderLen=24 + TagLen=16` | 40 B/包 | — |

门槛对照（`docs/performance-budget.md`）：密码学 ≥300 MB/s（实测 528+，**通过**）；端到端 ≥120 MB/s（实测 150+，**通过**）；每包分配 ≤6（实测 5，**通过**）。

### 2.2 热点 Top10（`BenchmarkDirectPipeline` CPU profile，`-cpuprofile`）

`go test ./internal/agent/ -bench BenchmarkDirectPipeline -benchtime 5s -cpuprofile /tmp/pipe.cpu -o /tmp/pipe.test && go tool pprof -top -nodecount=25 /tmp/pipe.test /tmp/pipe.cpu`

| # | 函数 | flat | 解读 |
| --- | --- | --- | --- |
| 1 | `internal/runtime/syscall.Syscall6` | **29.6%** | UDP 读写系统调用，单 socket 收发（`ReadFromUDPAddrPort`/`WriteToUDPAddrPort`） |
| 2 | `runtime.gcDrain`(cum) | 18.4% | GC 标记，直接由每包 2.5 KB 垃圾驱动 |
| 3 | `runtime.scanobject` | 15.7%(cum) | 同上 |
| 4 | `runtime.findObject` | 5.2%(cum) | 同上 |
| 5 | `runtime.netpoll` | 6.8%(cum) | 等待/唤醒 |
| 6 | `chacha20poly1305.chacha20Poly1305Open` | 3.85% | 解密 |
| 7 | `chacha20poly1305.chacha20Poly1305Seal` | 3.19% | 加密 |
| 8 | `runtime.futex` | 3.6% | 每包 `Ensure` 的 3 次锁 + TUN 协程切换 |
| 9 | `runtime.selectgo` | 7.1%(cum) | TUN 读阻塞/唤醒 |
| 10 | `tunnel.(*replayWindow).shift` | 0.9% | 重放窗口位移（每包一次，非热点） |

分配侧（`-memprofile`，alloc_space）：`session.Seal` **42.8%**、`chacha20poly1305.sliceForAppend`（`Open` 的输出缓冲）**45.3%**，两者合计 88%——即**每包垃圾全部来自两次 `make`**。

### 2.3 每包固定开销分解（实测，逐项可复现）

| 环节 | 代码位置 | 实测 | 说明 |
| --- | --- | --- | --- |
| `PeekType` 分派 | `agent/pipeline.go:111` | **1.7 ns** | 可忽略 |
| `ParseHeader`（收包 + 会话层各一次） | `manager.go:142`、`session.go:148` | 16 ns ×2 | 重复解析仅占 0.2%，**不是性能问题**，只是结构冗余 |
| `routePacket`（目的 IP→对端） | `pipeline.go:56-66` | **34–38 ns**（1/50/200 对端，与规模无关） | map 查找，良好 |
| `Ensure`（每包 3 把锁 + 2 次 map） | `manager.go:101-105` | **88 ns** | `Session`(RLock) + `expired`(mutex) + `needsRekey`(mutex) |
| `peerByEndpoint`（源地址→对端，**线性扫描**） | `netmap.go:162-173` | 1 端 **45 ns** / 10 端 **85 ns** / 50 端 **218 ns** / 200 端 **740 ns** | 每包 O(N peers×endpoints)，200 端时占端到端预算 **10%** |
| `Seal`（加密+一次 make） | `session.go:132` | ~1.0 µs | 1 alloc/1280 B |
| `Open`（解密+一次 make） | `session.go:171` | ~1.05 µs | 1 alloc/1200 B |
| `UDPTransport.Send`（1 次 RLock + 1 次 syscall） | `path/udp.go:60-89` | 见 Syscall6 占比 | — |
| `deliver`（1 次 RLock + TUN 写） | `pipeline.go:134-143` | — | `context.Background()` 每包新建 |

**选路查表复杂度小结**：出口 `routePacket` = O(1)；入口 `peerByEndpoint` = **O(对端数×端点数)**，是本轮唯一「随规模变慢」的每包操作。

### 2.4 控制面（httptest + 真实 SQLite，500 用户）

| 端点 | P50 | P95 | P99 |
| --- | --- | --- | --- |
| `GET /api/v1/auth/me`（仅鉴权） | 80 µs | 180 µs | 340 µs |
| `GET /users?page=1&pageSize=20` | 270 µs | 330 µs | 370 µs |
| `GET /users?q=user01`（LIKE 全扫） | **480 µs** | 680 µs | 760 µs |
| `GET /users?page=25`（末页，OFFSET 500） | 270 µs | 320 µs | 370 µs |
| `GET /audit` | 210 µs | 270 µs | 280 µs |
| `GET /overview` | 220 µs | 290 µs | 320 µs |
| `PUT /settings`（幂等，4 次写） | **1.2 ms** | 2.05 ms | 3.22 ms |
| `POST /auth/login`（Argon2id 32 MiB/t=2/p=2） | **42 ms** | 46 ms | — |
| 8 路并发登录（同上） | 总 283 ms（均摊 35 ms） | | |

| netmap 全量构建（`buildMapLocked`，含 2 次 SQL + 排序） | 每次 | 一次广播（N 次构建） |
| --- | --- | --- |
| 1 成员 | 20 µs | 0.02 ms |
| 10 成员 | 21 µs | 0.2 ms |
| 50 成员 | 33 µs | 1.7 ms |
| 200 成员 | **101 µs** | **≈20 ms（全程持 `s.mu`）** |

> 依据：`server.go:542-578` 在 `s.mu.Lock()` 内对每个成员调用一次 `buildMapLocked`，而后者在 `s.mu` 内做 `Store.RelayRegions()` + `Store.Routes()`（`server.go:509,518`）并 `sort.Slice`（`server.go:502`）。SQLite 侧又限制 `SetMaxOpenConns(1)`（`store/sqlite/sqlite.go:167`）。触发条件：任一成员连接/断开/上报端点都会走一次广播（`attach:174`、`detach:368`、`FrameUDP4Conn:382`）。

### 2.5 优化头寸（已在 `/tmp` 副本上做 A/B 原型，**未改动仓库**）

| 原型 | 做法 | 结果 | 提升 |
| --- | --- | --- | --- |
| `BenchmarkSealOpenPooled` | 加密/解密缓冲走 `sync.Pool`，0 分配 | **1244–1277 ns，939–965 MB/s，0 allocs**（原 1958–2086 ns，2 allocs） | **1.55×** |
| `BenchmarkDirectPipeline`（改后） | `Seal`/`Open` 复用缓冲，调用方归还 | **6493–6705 ns，179–185 MB/s，385 B/op**（原 7631–7960 ns，2887 B/op） | **1.18×**，垃圾 **-87%** |

> 生产化前提：需要明确缓冲所有权（建议 `SealInto(dst, peer, pkt)` + 调用方持有，`tunLoop`/`udpLoop` 各持 2 块，单协程独占，比 `sync.Pool` 更快且无归还风险）。上表证明**天花板就在分配上**，不是算法。

### 2.6 未测（需要特权/真机/额外依赖）+ 可直接执行的命令

| 项 | 为什么未测 | 命令 |
| --- | --- | --- |
| 真实 TUN 端到端吞吐、直连→中继→跨区切换 | 需 root + `/dev/net/tun` | `sudo ./scripts/e2e-netns.sh` |
| 隧道 TCP/UDP 吞吐（Mbps） | 同上 | `sudo ./scripts/e2e-netns.sh` 后，在 netns 内 `ip netns exec sdwan-a iperf3 -c 10.0.0.2 -t 30 -P 4` |
| 数据竞争（-race） | 容器无 gcc，`CGO_ENABLED=1` 构建失败（`cgo: C compiler "gcc" not found`） | 装 gcc 后：`CGO_ENABLED=1 go test -race ./internal/...` |
| relay 单跳转发吞吐 | 需 2 台机器 + TLS 证书；且无 relay 侧 benchmark | 起 relay 后 `iperf3` 穿过隧道；或补 `internal/relay` 的 `BenchmarkForward` |
| agent 运行时 pprof | 只暴露 `/metrics`，**没有 `/debug/pprof`** | 需先在 `-metrics-listen` 上挂 `net/http/pprof`（一次改动即可获得线上火焰图） |
| MT7621A / OpenWrt 吞吐 | 需目标硬件 | `./scripts/package-openwrt.sh` 后上机 `iperf3` |
| 移动端内存/峰值 | 需真机 | Android Studio Profiler / Xcode Instruments |
| 前端 lint / typecheck | **仓库里不存在 eslint / tsconfig / prettier**（`web/package.json` 只有 `test`、`e2e`） | `cd web && npx eslint .`（配置需补）；当前仅 `node --check web/app.js` 通过 |

---

## 3. Bug 清单

工具门禁结果：`go build ./...` 通过、`go vet ./...` **0 问题**、`golangci-lint v1.62.2`（errcheck/gofmt/goimports/govet/ineffassign/misspell/staticcheck/unused）**0 问题**、`go test ./...` 全绿、前端 Vitest **26/26 通过**。以下问题全部逃过了现有门禁。

### 3.1 高

| # | 位置 | 问题 | 触发条件 / 依据 |
| --- | --- | --- | --- |
| **B0** | `platform/platform_openwrt.go:6,9,13,17`、`platform/platform_darwin.go:6,9,12,15`（`platform_android.go` 同形但 Android 实际走 `clients/bridge`，不受影响） | **OpenWrt 与 macOS 桌面版「能编译、一运行就 panic」**：四个平台构造函数全是 `panic("not implemented")`。`clients/openwrt/files/sdwan.init` 启动的正是 `cmd/agent` → 首次 `NewTunProvider()` 直接 panic。 | 交叉编译门禁只 `go build`、不运行，所以 CI 绿；`./scripts/package-openwrt.sh` 打出的 ipk 装上必然崩。这属于「交付物与宣传不符」，需要在发布说明里降级为实验性，或补 OpenWrt 的 TUN/route 实现。 |
| **B1** | `cmd/agent/main.go:78-82`、`agent/agent.go:210-215`、`platform/addr_linux.go:13` | **netmap 下发的虚拟 IP 从不配置到 TUN（Linux 桌面/服务端）**。`Deps` 只传 `Routes`，`addrMgr` 靠 `deps.Routes.(platform.AddrManager)` 断言，而 `NewRouteManager()` 返回的 `linuxRoutes` 未实现 `SetAddrs`；唯一实现 `NewAddrManager` **无任何调用方**（deadcode 证实）。`cfg.Addrs` 也从未被 cmd 赋值（`TunConfig.Addrs` 因而为空，`configureTun` 什么也不加）。 | 任何 Linux agent 启动即是；`reconcileAddrs` 永远不执行，`ip addr show sdwan0` 只有 IPv6 链路本地地址。`scripts/e2e-netns.sh` 的 ping 场景会被此阻断。 |
| **B2** | `agent/relay.go:371-390`、`agent/netmap.go:51`、`path/manager.go:226-231` | **直连选路结果不参与发包**。`sendFrame` 只在「中继/直连」二选一；直连固定发往 `tr.eps[peer]`，而它只在 applyNetmap 里被设成 `endpoints[0]`。探测得到的更优候选（v6、NAT 学到的端点）仅用于打分。 | 对端同时有 v4/v6 或多个候选时，即使 v6 更优也永远走 v4；`path` 每 100ms 起的探测协程（`schedule`）在直连场景是空转开销。 |
| **B3** | `agent/pipeline.go:103-109`、`agent/netmap.go:162-173` | **源地址不在候选表里就整包丢弃，没有「已认证帧反学端点」**。NAT 重绑定/端口漂移后，对端新源端口不在 `route.endpoints` 中 → `known=false` → netmap 模式下 `continue`，全部丢包。 | 家用 NAT 端口映射刷新、手机切换 Wi-Fi→蜂窝后，直到对端重新上报端点前完全不通（探测也发不出去，因为回包被丢）。建议：解密成功后按 `from` 键反学，或允许「key_id 命中会话即接受」。 |
| **B4** | `control/api.go:548-560` | **登录时间侧信道 16×**：用户不存在时 `UserByUsername` 报错即短路，不跑 Argon2；存在时跑满 32 MiB Argon2id。 | 实测：已存在+错密码 **p50 32.6 ms**，不存在 **p50 2.0 ms**（5 个不同用户名各 1 次，避免触发锁定）。错误文案已统一，但时间没统一 → 可枚举用户名。修法：不存在时也对固定假哈希跑一次 `VerifyPassword`。 |
| **B5** | `cmd/control/main.go:97-103`、`mail/mail.go:41-46`、`api.go:767-775` | **未配 SMTP 时，密码重置令牌以明文写入日志**（`slog.Info("mail (log sender)", "text", ...)` 含 `令牌：%s`）。 | 默认部署即触发；拿到日志的人可直接重置任意账号。日志还会进 journald/容器日志聚合。 |

### 3.2 中

| # | 位置 | 问题 | 触发条件 / 依据 |
| --- | --- | --- | --- |
| **B6** | `control/server.go:281-298` + `302-335` | **地址分配 TOCTOU**：`allocate` 在锁内统计 `used`，**解锁后**才 `UpsertDevice`。两个新设备并发认证可拿到同一个 `10.0.0.x`。 | 两个新 agent 同时首次上线（批量部署/镜像克隆）；随后两端虚拟 IP 冲突，表现为「能握手但互相不通」。修法：分配+落库放在同一临界区（或一次性用 `INSERT ... SELECT` 抢占地址）。 |
| **B7** | `control/server.go:542-578`（`buildMapLocked` 在 509/518 做 SQL、502 排序） | 广播在 `s.mu` 内做 N 次 SQL + N 次排序，O(N²)；实测 200 成员 **≈20 ms/次**，期间所有连接阻塞。 | 任一成员上/下线、上报端点都触发；成员越多越慢，且 `SetMaxOpenConns(1)` 放大竞争。修法：`RelayRegions/Routes` 出锁预取；按成员缓存 `netmap` 骨架。 |
| **B8** | `agent/netmap.go:209-215` | **DNS 记录清空后旧 zone 永久生效**：`if len(m.DNSRecords) == 0 { return }` 直接返回，`a.answer` 保留上一次的 zone，`DNSHostsFile` 也不重写。 | 管理员在控制台删除全部虚拟域名后，节点仍在解析已经删除的记录（安全/合规风险：指向已下线的虚拟 IP）。 |
| **B9** | `control/server.go:270-276` + `admin.go:214` + `overview` `api.go:1245` | **设备「在线」状态是持久化脏值**：只在认证时置 `online=1`，断开/结束后**从不置 0**（仅 `Revoke` 会）。netmap 用 `len(mem.conns)>0` 判断（`server.go:499`），两套口径不一致。 | control 重启后 `/devices` 与 `/overview` 把历史上线过的设备全显示「在线」。 |
| **B10** | `cmd/control/main.go:115` | 管理面 `http.ListenAndServe(cfg.AdminListen, handler)` **没有 ReadHeader/Read/Write/Idle 超时**，也没有优雅退出（`go func` 里跑，SIGTERM 直接丢在途请求）。 | 慢速攻击（Slowloris）可占满连接；对比 `control/server.go:103` 的 WS 服务至少设了 `ReadHeaderTimeout`。 |
| **B11** | `control/admin.go:130-134` | **首次初始化前，旧版写接口免鉴权放行**：`CountUsers()==0` 时 `/acl`、`/dns`、`/relay-regions` 的 PUT 直接以 `bootstrap` 身份执行。 | 新部署在「还没建管理员」的窗口期，任何能访问 8080 的人可以改 ACL/DNS/中继表。 |
| **B12** | `agent/netmap.go:207` + `acl/engine.go:43-61` | **ACL 语义反直觉且无校验**：`[]` → `aclOn=false`（等于关闭 ACL）；只要非空 → 默认拒绝一切未命中流量。`FilterRule` 无任何服务端校验，`Ports` 里 `Lo>Hi` 会静默永不匹配。 | 运维在 Web 里把规则清空成 `[]`，以为"清空规则"，实际是关掉 ACL；加一条规则则瞬间全断。Web 端只给一个 JSON 文本框（`web/app.js:490`），没有任何字段提示。 |
| **B13** | 全仓无 `Content-Security-Policy`（`grep` 0 命中）+ `web/app.js:41-49` 令牌存 `localStorage` | **XSS 可直接窃取长期会话令牌**（默认 24h）。反代漏配时无护栏。 | 任何一处 DOM 注入（当前模板都走 Vue 转义，暂无注入点）即可横向。修法：管理面加 CSP/`X-Content-Type-Options`/`Referrer-Policy`，或改 HttpOnly Cookie + CSRF token。 |
| **B14** | `control/api.go:241-258` + `store/accounts.go:89-94` | **`page` 无上限 → OFFSET 溢出**：`(page-1)*pageSize` 为 int，`page=1e18` 时溢出为负；SQLite 把负 OFFSET 当 0，**静默返回第 1 页**（不是报错）。 | `GET /users?page=999999999999999999` → 前端显示"第 N 页"却是首页数据。修法：`page` 上限（如 1e6）+ Offset 用 int64。 |

### 3.3 低 / 存疑

| # | 位置 | 问题 | 依据 |
| --- | --- | --- | --- |
| B15 | `control/api.go:385-390`（`truncate`） | 按**字节**截断，可能切碎 UTF-8（`UserAgent` 200 字节、`IP` 64 字节） | 中文 UA 落在第 200 字节边界时入库非法 UTF-8，JSON 输出变 `\ufffd` |
| B16 | `control/api.go:393-443` | 幂等键**无并发去重**：同 key 并发请求会都执行 `fn` | 双击「创建用户」→ 第二个 409（无副作用泄漏，但语义不符"重放返回原响应"） |
| B17 | `control/server.go:560-562` | ~~`u, _ = deltaUpdate(...)` 吞掉错误~~ **更正**：`deltaUpdate` 第二个返回值是 `bool`（是否退回全量），不是 error，原判断有误；该行本身无缺陷（本轮已改为出锁编码） | 实测签名 `func deltaUpdate(prev, next netmap.Map) (netmap.Update, bool)` |
| B18 | `relay/client.go:72-75` | 连续两次 `SetWriteDeadline`，第一次被覆盖（死语句） | 读代码即可确认 |
| B19 | `store/sqlite/accounts.go:385-387` | `isUniqueViolation` 靠**匹配错误文本** `"UNIQUE CONSTRAINT"` | 驱动升级/换库后 409 退化成 500。**存疑**：modernc 当前版本文本稳定 |
| B20 | `agent/prober.go:151-165` | `PROBE_REPLY` 只按 128 位 txid 匹配，**不校验时间戳/来源公钥**（`ProbeReply.Timestamp` 解析后未用） | 同 txid 重放可污染一次 RTT 采样；影响面小（txid 随机、窗口 500ms） |
| B21 | `path/manager.go:329-331` | 切换频率上限 `1 次/分钟` 与"最优路径升级"共用同一闸门：**即使当前路径刚劣化恢复，也要等满 1 分钟**才有机会升回更优路径 | 抖动场景下会出现「明明 v6 更好却持续走中继」；是否为预期需产品确认。**存疑** |
| B22 | `web/app.js:157,160-163` | 前端把 `net=1` / `netId: 1` **写死**，多网络部署下永远只看网络 1 | `docs/api.md` 明确有 `net` 参数；后端的 `netQuery` 支持任意网络 |
| B23 | `agent/prober.go:170-175` | `Prober.Close()` 只置 `closed=true`，不唤醒在途 `Probe`（靠 500ms 超时自然退出） | 关闭时最多多等 500ms，非泄漏 |
| B24 | `control/client.go:116` | 重连退避用 `time.After` 每次新建定时器（未复用） | 30s 一次，可忽略 |
| B25 | `agent/netmap.go:261-266` | `pathReporter.last` map 只增不删（对端移除后残留） | 每条目 ~40 B，长期运行才可见 |

---

## 4. 打磨清单

### 4.1 UI 一致性（`--ds-*` / 44px / tabular-nums）

| # | 位置 | 现状 | 改动 |
| --- | --- | --- | --- |
| P1 | `web/style.css` | **`:root` 之外 0 处硬编码色值**，全面走 `--ds-color-*`；无渐变/玻璃拟态/3D | 保持 |
| P2 | `web/style.css:190,209,344,397,482,501` | 6 处硬编码尺寸：`max-width:1280px`、`minmax(180px,1fr)`、`min(420px,100%)`、`140px`、`min(440px,100%)` | 提成 `--ds-content-max`、`--ds-card-min`、`--ds-modal-width`、`--ds-field-sm` |
| P3 | `web/style.css:437-447` `.link-btn` | 视觉高度 ~20px，**没有 44px 命中区**（`.tab/.btn/.icon-btn` 都在 `:164-170` 用伪元素补了） | 给 `.link-btn` 加同样的 `::after`，或改为 `.btn` 变体 |
| P4 | `web/app.js:675`（用户「最后登录」）、`869`（审计「时间」）、`944-947`（会话表三个时间列） | `tabular-nums` 只覆盖 `.num`/指标/`.mono`；ID 列已有 `.num`（好），但**时间列统一用 `.hint`，数字非等宽 → 纵向不对齐** | 加 `.ts { font-variant-numeric: tabular-nums }` 并替换时间列 class |
| P5 | `clients/android/.../Theme.kt:22-45` vs `web/style.css` | `danger` 色 iOS 是 `0xC0392B`，Web/Kotlin 是 `#B42318`（D1 漂移） | 以 Web 为准统一，或做生成脚本 |

### 4.2 错误信息可操作性

| # | 位置 | 现状 | 改动 |
| --- | --- | --- | --- |
| P6 | `web/app.js:490` | ACL 错误提示 `"JSON 解析失败：" + e.message`（浏览器原生 `Unexpected token } in JSON at position 123`，对运维不可操作） | 改为「第 N 行附近、字段 X 非法」；并列出合法字段（`Src/Dst/Proto/Ports`） |
| P7 | `web/app.js:490` + `acl/engine.go` | ACL/DNS 编辑器是**裸 JSON 文本框**，无字段提示、无校验；字段名是 Go 结构体名（`Src`/`Dst`/`Proto`，`proto.FilterRule` 无 json tag） | 改结构化行编辑（DNS 已有行编辑，ACL 没有）；至少加 `placeholder` + 校验按钮 |
| P8 | `control/api.go:508`、`api.go:947-949` | 创建用户失败一律「用户名已存在」，把其它约束错误也映射成同一句 | 按 `store.ErrConflict` vs 其它错误分流 |
| P9 | `control/wire.go:164` | 认证失败把内部 `err.Error()`（可能含 `store: ...`）回传给客户端 | 对外用固定文案，内部记日志 |
| P10 | `web/app.js:84-89` | 成功响应**没有 `X-Request-Id`**（`writeJSON` 不写，`writeAPIError` 写） | 统一在中间件写，前端 toast 附 requestId，便于对日志 |

### 4.3 空态与加载态

| # | 位置 | 现状 | 改动 |
| --- | --- | --- | --- |
| P11 | `web/app.js:425`（Devices 有 `loading`）vs `466`（AclPage 无 `loading`）、`515`（DnsPage 无） | 加载态不一致：ACL/DNS 的「重新加载」按钮无 busy、无骨架/禁用 | 统一 `loading` 字段 + 按钮 disabled + 表格 `aria-busy` |
| P12 | `web/app.js:408,454,687,878,954` | 五个列表都有空态，但都是裸 `<td class="hint">`：无引导动作、文案不统一（「暂无设备」/「没有匹配的用户」/「暂无记录」） | 抽 `<empty-state>`（图标+一句话+主操作），文案统一为「暂无 X + 操作建议」 |
| P13 | `web/index.html:11-13` | 首屏只有「正在加载控制台…」，JS 失败时（Vue 未加载）文案是技术报错（`app.js:13`） | 加超时兜底与「重新加载」按钮 |
| P14 | `web/app.js:32` `store.toast` | 永不自动消失，也不可手动关闭 | 4s 自动清除 + 关闭按钮 + `aria-live="polite"` |

### 4.4 键盘与无障碍

| # | 位置 | 现状 | 改动 |
| --- | --- | --- | --- |
| P15 | `web/app.js:318-345` | 登录/初始化/找回密码**没有 `<form>`，输入框无 `@keyup.enter`** → 按回车不提交 | 包 `<form @submit.prevent>` |
| P16 | `web/app.js:698,718,729` | 弹窗 `role="dialog"` 但**无 `aria-modal`、无焦点陷阱、无 Esc 关闭、无焦点归还**；`app.js` 全文无 `keydown` | 抽一个 `Modal` 组件统一处理 |
| P17 | `web/app.js:990-994` | `role="tablist"/"tab"` + `aria-selected` 已有，但缺 `aria-controls`/`role="tabpanel"`，**不支持左右方向键切换、无 roving tabindex** | 补齐 WAI-ARIA Tabs 模式 |
| P18 | `web/app.js:490,545` | ACL/DNS 的 `.form-error` **没有 `role="alert"`**（登录页有） | 统一加 `role="alert"` |
| P19 | `web/app.js:440` 等 | 图标按钮有 `aria-label`（好）；但 `★ 主题` 文案为纯文字「主题」，含义不明确 | 改「深色模式/浅色模式」动态文案 |
| P20 | 全局 | 无 `prefers-reduced-motion` 之外的焦点样式检查；`index.html:2` 固定 `data-theme="light"`，不跟随系统 | 首屏用 `prefers-color-scheme` 初始化 |

### 4.5 文档与自检脚本缺口

| # | 位置 | 现状 | 改动 |
| --- | --- | --- | --- |
| P21 | `Makefile:11` `check: fmt-check build vet arch budget test` | **不含 `lint`、不含前端测试、不含 static 校验**；`ci.yml` 也**没有 web job** → `web/tests` 26 个用例在 CI 里从不执行 | `check` 增加 `lint static webtest`；CI 加 npm ci + vitest |
| P22 | `web/package.json:7-10` | 只有 `test`/`e2e`，**没有 `lint`/`typecheck`**，仓库无 eslint/tsconfig/prettier | 加 `eslint`（`no-unused-vars`/`vue/no-*`）+ `node --check` 作为 CI 门禁 |
| P23 | `docs/api.md` | 端点表完整（含 forgot/reset/sessions），并已声明"IP 取 TCP 对端、反代需自行限流" | 保持；补充 B14 的 `page` 上限、B9 的 `online` 口径差异 |
| P24 | `docs/performance-budget.md` | 门槛/预算与实测一致（本次复核逐项吻合） | 补 2.4 的控制面基线与 2.5 的分配收益，作为下一轮门槛 |
| P25 | `agent/serveMetrics`（`netmap.go:271-286`） | 只有 `/metrics`，**无 `/debug/pprof`** → 线上无法取火焰图 | 加 `-pprof-listen`（默认关）挂 `net/http/pprof` |
| P26 | `scripts/` | 有 e2e-netns/e2e-console/bench/budget/static/release，**缺一次性「体检」脚本**（vet+lint+web+bench 汇总） | 加 `scripts/healthcheck.sh`，本轮清单可直接转成它的断言 |

---

## 5. 建议的下一轮顺序（每条都能独立成一次改动）

1. **修 B0 + B1 + B3**（panic / 功能不通 / 丢包）：OpenWrt 与 macOS 要么补实现、要么在发布说明里标实验性；agent 接线 `AddrManager`；入口按会话反学端点。→ 先让链路真的能跑。
2. **修 B2**（选路生效）：把 `paths.Active(peer).Endpoint` 回写 `tr.SetEndpoint`，或发送时直接取 active 端点。
3. **做 2.5 的缓冲复用**（1.18–1.55×，收益最大且可 A/B 复现）。
4. **修 B4/B5/B10/B13**（安全面，单点小改动）。
5. **修 B7 + B6**（控制面 N² 与分配竞态），先出锁预取 SQL，再缩临界区。
6. **删 149 行死代码**（X1、X3、X4、X6–X16、X18；保留 X2 待 B1 接线），同步在 `scripts/check-codebudget.sh` 下调对应包预算。
7. **打磨 P1–P26**，其中 P21/P22 先做（让门禁覆盖前端）。

---

### 附：本轮用到的实测命令

```bash
go build ./... && go vet ./...                      # 0 问题
/tmp/bin/golangci-lint run --timeout=5m             # 0 问题（v1.62.2）
go test ./...                                       # 全绿
go test ./internal/tunnel/ -bench BenchmarkSealOpen -benchtime 2s -count 3 -benchmem
go test ./internal/agent/  -bench BenchmarkDirectPipeline -benchtime 2s -count 3 -benchmem
go test ./internal/agent/  -bench BenchmarkDirectPipeline -benchtime 5s -cpuprofile /tmp/pipe.cpu -memprofile /tmp/pipe.mem -o /tmp/pipe.test
go tool pprof -top -nodecount=25 /tmp/pipe.test /tmp/pipe.cpu
go tool pprof -top -sample_index=alloc_space -nodecount=20 /tmp/pipe.test /tmp/pipe.mem
cd web && npm ci && npx vitest run                   # 26/26
node --check web/app.js                             # 语法 OK
go run golang.org/x/tools/cmd/deadcode@latest ./internal/... ./cmd/...
```
（控制面 P50/P95、`buildMapLocked`、`peerByEndpoint`、样板池 A/B 的测量代码写在 `/tmp/deadscan` 的临时副本里，**未进入仓库**。）
