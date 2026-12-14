# 交付清单

> 与 [README](../README.md)、[runbook](runbook.md)、[cli](cli.md) 保持一致；数字为最近一次本地实测。

## 1. 已实现能力

| 领域 | 能力 | 位置 |
| --- | --- | --- |
| 数据面 | 自研隧道：24B 头 + ChaCha20-Poly1305、Noise IK 1-RTT、重放窗口、重密钥、AAD 绑目的公钥 | `internal/tunnel` |
| 数据面 | TUN 收发、地址/路由热应用与回滚、MSS 策略计算 | `internal/platform`、`internal/agent` |
| 选路 | 直连/对等中继/区域中继统一状态机、评分与升降级、RTT 选优、跨区降级、抖动上限 | `internal/path`、`internal/agent` |
| 控制面 | WS 认证（机器密钥签名）、netmap 全量/增量、密钥轮换、吊销、地址池、SQLite 持久化 | `internal/control`、`internal/store` |
| 中继 | DERP 式密文转发（按公钥寻址）、令牌离线验签、home、PeerGone、TLS 可选 | `internal/relay` |
| 策略 | ACL 编译下发 + agent 双向执行（默认拒绝）、虚拟域名记录 + hosts 交接 | `internal/acl`、`internal/dns` |
| 可观测 | `/metrics`（control 聚合、agent 运行态）、结构化日志与 `-log-level` | `internal/metrics`、`internal/logging` |
| 交付 | 三二进制 CLI、`-version`、release 脚本 + SHA256、OpenWrt 物料、Docker compose demo、Web 控制台 | `cmd/*`、`scripts/*`、`clients/openwrt`、`deploy/docker`、`web` |

## 2. 已验证项（本仓库环境可复现）

| 项 | 命令 | 结果 |
| --- | --- | --- |
| 单元测试 | `go test ./...` | 12 个包全绿，**149 PASS** |
| 静态检查 | `go vet ./...`、`gofmt -l .` | 通过 / 无输出 |
| Lint | `golangci-lint run`（v1.62.2） | exit 0 |
| 依赖方向 | `./scripts/check-imports.sh` | 通过 |
| 代码预算 | `./scripts/check-codebudget.sh` | **6777 / 6850** |
| 交叉编译 | linux/arm64、darwin/arm64、android/arm64、openwrt mips/mipsle | 通过 |
| 性能门槛 | `./scripts/bench.sh` | 密码学 ~450 MB/s、端到端 ~165 MB/s |
| 发布 | `./scripts/release.sh` + `sha256sum -c` | 4 目标产物，校验通过 |
| 版本注入 | `./bin/agent -version` | `df3676c-dirty (df3676c, …)` |
| 本地冒烟 | `./scripts/smoke-local.sh` | control/REST/relay/控制台/指标 全通 |
| 静态校验 | `./scripts/check-static.sh` | shell 语法 + compose/CI YAML 结构通过 |

## 3. 未验证项与原因

| 项 | 原因 | 影响 |
| --- | --- | --- |
| Docker compose demo | 本环境无 Docker 守护进程 | `deploy/docker/*` 仅静态校验（YAML/脚本） |
| TUN / netns 直连、中继、跨区 | 非 root、无 `/dev/net/tun`、无 netns 权限 | 需 `scripts/e2e-netns.sh` 在特权机执行 |
| OpenWrt 包与真机 | 无 OpenWrt SDK、无 `ar`、无设备 | `clients/openwrt/*` 仅语法/YAML 级校验；ipk 为 tar.gz 回退 |
| Windows | 无平台实现（构造函数不存在），不支持 | `cmd/agent` 在 windows 上无法编译 |
| TLS 中继端到端 | 无证书/域名环境 | 代码支持 `-tls-cert/-tls-key`，未实测握手 |
| 移动端 | 仅接口桩 | 不提供 iOS/Android 外壳 |

## 4. 部署形态

| 形态 | 组成 |
| --- | --- |
| 本地 demo | control + relay + 2 agent（`deploy/docker/docker-compose.yml` 或 netns 脚本） |
| 单区生产 | control ×1（SQLite）+ relay ×2（同区，客户端按 RTT 选 home）+ agent ×N |
| 多区生产 | control ×2 + PostgreSQL（待 T7.2）+ 每区 relay ≥2 + agent 按延迟选 home |
| 边缘 / OpenWrt | 路由器跑 agent（`sdwan-lite` 裁剪待做），就近 relay，条件满足时兼任对等中继 |

## 5. CI 覆盖

`.github/workflows/ci.yml` 包含：`build`（build/vet/test/gofmt/预算）、`arch`（依赖方向）、
`static`（shell + YAML 结构，安装 PyYAML）、`cross`（含 openwrt mips/mipsle）、`lint`、
`release`（push 时构建四个目标、`sha256sum -c`、上传 `dist/**`）。

## 6. 下一步

1. T4：MagicDNS 内建 DNS 服务（当前仅 hosts 交接）与 ACL 组/标签语义。
2. 控制面多副本：netmap 版本持久化、PostgreSQL、成员表列举（T7.2/T7.3）。
3. 移动端与 macOS 外壳（T5），OpenWrt SDK 实测与 `sdwan-lite` 裁剪（T6）。
4. 真机网络矩阵：netns 三场景 + Docker demo 在有特权环境跑通并补入 CI（self-hosted runner）。
