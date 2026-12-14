# CLI 使用文档

三个二进制共享同一套约定：`flag` 解析命令行、首次启动自动生成密钥文件、`SIGINT/SIGTERM` 优雅退出。
日志走标准库 `log`（时间戳 + 简要事件），当前不区分日志级别。

## control（控制面）

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-listen` | `127.0.0.1:8443` | WebSocket 控制通道监听地址 |
| `-admin-listen` | `127.0.0.1:8080` | 管理 REST 监听地址，空字符串关闭 |
| `-storage` | `sdwan.db` | SQLite 数据库文件（单写契约） |
| `-token-key` | `token.key` | 中继令牌签名私钥；不存在则生成，并把公钥写入 `token.key.pub` |
| `-web-root` | 空 | Web 控制台静态目录；空表示使用二进制内嵌资源 |
| `-admin-token` | 空 | 兼容用服务令牌（具备管理员权限），常量时间比较 |
| `-smtp-addr` | 空 | SMTP 地址 `host:port`；空表示密码找回邮件写入日志 |
| `-smtp-user` / `-smtp-pass` | 空 | SMTP 认证（可选） |
| `-mail-from` | 空 | 发件人地址；配置 SMTP 时必填 |
| `-admin-user` | 空 | 首个管理员用户名；仅在库中没有任何账户时生效 |
| `-admin-password` | 空 | 首个管理员密码；与 `-admin-user` 必须同时给出 |

> 平台说明：`control` 依赖 SQLite 驱动，**不在 mips/mipsle 上构建**（build tag 排除）；
> OpenWrt 上只部署 `agent`/`relay`。

首次启动会自举网络 `ID=1`（`10.0.0.0/24`，`fd00::/64`），便于 demo 直接使用。

### 首次初始化

- 默认（推荐）：启动后打开 `http://<admin-listen>/`，控制台会引导创建管理员；
  引导完成前旧版 REST（设备/ACL/DNS/区域）临时放行，完成后必须登录。
- 自动化：`-admin-user` 与 `-admin-password` 同时给出时，若库中没有任何账户则直接创建管理员；
  已存在账户时忽略这两个参数。
- 忘记密码：在登录页点「忘记密码」，输入用户名或邮箱获取一次性令牌（默认写入 control 日志；
  配置 SMTP 后发送邮件），令牌 30 分钟有效且只能使用一次。管理员也可在用户管理里直接重置密码。
- 登录保护：默认同一账号连续失败 5 次锁定 15 分钟，同一 IP 失败 20 次锁定 15 分钟；
  阈值/窗口/冷却可在「设置」页调整（存于 SQLite settings 表）。
- 账户恢复：极端情况下可停止进程后删除该用户行，再重启走初始化流程；审计记录保留。

```bash
./bin/control -listen 0.0.0.0:8443 -admin-listen 127.0.0.1:8080 \
  -storage /var/lib/sdwan/sdwan.db -token-key /var/lib/sdwan/token.key
```

管理 REST（最小集）：

```bash
# 写入/更新某区域的中继节点
curl -X PUT http://127.0.0.1:8080/relay-regions \
  -d '{"id":1,"name":"home","hosts":["relay1.example:443","relay2.example:443"]}'

# 查看区域表
curl http://127.0.0.1:8080/relay-regions

# ACL：按节点虚拟网段/协议/端口下发规则（默认拒绝，未命中即丢包）
curl -X PUT http://127.0.0.1:8080/acl -d '{"netId":1,"rules":[
  {"Src":"10.0.0.0/24","Dst":"10.0.0.2/32","Proto":17,"Ports":[{"Lo":53,"Hi":53}]}
]}'
curl 'http://127.0.0.1:8080/acl?net=1'

# DNS：维护虚拟域名记录（A/AAAA）
curl -X PUT http://127.0.0.1:8080/dns -d '{"netId":1,"records":[
  {"Name":"nas.sdwan","Addrs":["10.0.0.2","fd00::2"]}
]}'
curl 'http://127.0.0.1:8080/dns?net=1'
```

返回：`PUT` 成功为 `204 No Content`；`GET` 返回 `[{"ID":1,"Name":"home","Hosts":[...]}]`。
初始化完成后，旧版写接口与设备列表需要登录：会话令牌（`/api/v1/auth/login` 获取）或
`-admin-token` 服务令牌，均通过 `Authorization: Bearer <token>` 传递；`/metrics` 与静态页始终公开。
引导完成前旧接口临时放行，便于完成初始化。

```bash
curl -H 'Authorization: Bearer s3cret' http://127.0.0.1:8080/devices?net=1
```

### Web 控制台

`control` 在同一个管理端口上托管控制台（Vue 3 本地 vendor + 原生 JS + 手写 CSS，无构建步骤，资源已内嵌进二进制）：

- 登录/初始化：首次启动创建管理员；会话令牌存于浏览器 localStorage；
- 概览：设备/在线/中继/账户/策略统计，可维护中继区域；
- 设备：公钥前缀、虚拟地址、在线、路径类型、RTT、最近切换原因；
- ACL / DNS：在线编辑并通过旧版 REST 下发；
- 用户：分页/搜索/过滤，创建、启停、重置密码、吊销会话、删除（管理员）；
- 设置：站点名称、是否开放注册、会话时长（管理员）；
- 审计：登录/用户/设置等操作记录，分页与动作过滤（管理员）；
- 账户：修改自己的密码、查看并吊销自己的会话。

访问 `http://<admin-listen>/`。Vue 3 使用 `web/vendor/vue.global.prod.js` 本地文件并内嵌进
二进制，无需 CDN。界面遵循 `frontend-ui-spec` 的 `--ds-*` 变量与禁用项
（无玻璃拟态/装饰性渐变/3D）。

路径遥测由 agent 每 5 秒上报（当前生效路径、RTT、最近切换原因），control 汇总后在
`/devices` 与设备表中展示。API v1 的鉴权、错误码、分页与幂等约定见
[api.md](api.md)。

## relay（区域中继）

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-listen` | `127.0.0.1:9443` | 中继监听地址 |
| `-region` | `1` | 所属区域编号 |
| `-token-pub` | `token.key.pub` | control 的令牌验签公钥 |
| `-tls-cert` / `-tls-key` | 空 | 同时给出时启用 TLS 1.3，否则明文 TCP |

```bash
# 明文（demo/内网）
./bin/relay -listen 0.0.0.0:9443 -region 1 -token-pub /var/lib/sdwan/token.key.pub

# TLS
./bin/relay -listen 0.0.0.0:443 -region 1 \
  -token-pub /var/lib/sdwan/token.key.pub \
  -tls-cert /etc/sdwan/relay.crt -tls-key /etc/sdwan/relay.key
```

中继只按节点公钥转发隧道密文，不解析内层、不持有数据库。

## agent（节点）

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-listen` | `0.0.0.0:41641` | 本端 UDP 监听地址 |
| `-control` | `ws://127.0.0.1:8443` | 控制面 WebSocket 地址 |
| `-network` | `1` | 网络名或数字 ID |
| `-machine-key` | `machine.key` | 机器私钥（Ed25519），不存在则生成 |
| `-node-key` | `node.key` | 节点私钥（X25519），不存在则生成 |
| `-tun` | `sdwan0` | TUN 接口名 |
| `-mtu` | `1240` | 内层 MTU（外层 1280） |
| `-relay-region` | `1` | 归属中继区域编号 |
| `-dns-hosts` | 空 | 把虚拟域名写成 hosts 片段；交给 systemd-resolved（/etc/hosts）或 dnsmasq（addn-hosts）加载 |
| `-metrics-listen` | 空 | Prometheus `/metrics` 监听地址（如 `0.0.0.0:9101`） |
| `-log-level` | `info` | 日志级别：debug/info/warn/error（起对 control/relay 同样生效） |

```bash
sudo ./bin/agent -listen 0.0.0.0:41641 -control wss://control.example \
  -network 1 -tun sdwan0 -relay-region 1
```

行为要点：

- 启动后向 control 认证并订阅 netmap；对端、虚拟 IP、relay 候选**全部来自 netmap**。
- 按 netmap `Self.Addrs` 热配置 TUN 地址与路由（失败自动回滚，保留上次成功配置）。
- 直连不通时先走对等中继/归属中继（“先通再优化”）；区域全挂则按 RTT 切最近区域（60s 抖动上限）。
- 需要 root（或 `CAP_NET_ADMIN`）与 `/dev/net/tun`。

## 平台支持矩阵

| 平台 | 构建 | 运行状态 | 验证情况 |
| --- | --- | --- | --- |
| Linux（x86_64 / arm64） | `go build ./cmd/...` | 完整可用（TUN + 路由 + 地址热更新） | `scripts/e2e-netns.sh`（需 root） |
| OpenWrt（mips/mipsle） | `go build -tags openwrt ./cmd/...` | 与 Linux 同一实现（`/dev/net/tun` + `iproute2`）；ipk 依赖 `kmod-tun`、`nftables`、`ip-full` | 仅交叉编译通过，**未上机** |
| macOS（darwin/arm64） | `GOOS=darwin go build ./cmd/...` | 已实现 utun（`AF_SYSTEM/SYSPROTO_CONTROL`）+ `route(8)`/`ifconfig` 地址与路由 | 仅交叉编译通过，**未上机** |
| Android / iOS | `clients/android`、`clients/ios` | 走 `clients/bridge`（VpnService / NEPacketTunnelProvider），不使用 `cmd/agent` | 未上真机 |

`cmd/agent` 的构建约束是 `!android && !ios`：移动端必须用桥接层，交叉编译 `cmd/agent`
到移动平台没有意义（早期实现会编译通过但一运行就 panic，现已用构建约束提前拦住）。

### macOS 桌面端的复现与验证（未上机，按此步骤验证）

```bash
# 1) 交叉编译（CI 已覆盖，仅证明可构建）
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./cmd/agent

# 2) 上机运行（需要 root：创建 utun 与修改路由表）
sudo ./bin/agent -control ws://<control>:8443 -network 1 -tun utun9 -relay-region 1

# 3) 期望现象
ifconfig utun9 | grep 'inet '        # 出现 netmap 下发的虚拟 IP（10.0.0.x）
netstat -rn -f inet | grep utun9     # 出现对端 /32 路由
ping <对端虚拟 IP>                    # 通
```

**修复依据**（代码位置）：

- `internal/platform/platform_darwin.go`：`openUtun()` 用 `CTLIOCGINFO` 取控制通道 ID、
  `connect(sockaddr_ctl)` 绑定 `utunN`，读时剥离 4B 地址族头、写时补齐；
  `darwinRoutes` 用 `route -n add|delete`，`darwinAddrs` 用 `ifconfig ... alias`。
- 原先该文件是 4 个 `panic("not implemented")`，`cmd/agent` 在 darwin 上**一启动即 panic**；
  CI 的 cross job 只 `go build` 不运行，所以门禁一直是通过的。

### OpenWrt 的复现与验证（未上机）

```bash
# 1) 交叉编译
GOOS=linux GOARCH=mipsle CGO_ENABLED=0 go build -tags openwrt ./cmd/...

# 2) 打包并在设备上安装（需 OpenWrt SDK 或使用已产出的 ipk）
./scripts/package-openwrt.sh
opkg install sdwan_*.ipk        # 会自动带上 kmod-tun / nftables / ip-full

# 3) 期望现象
/etc/init.d/sdwan start
ip -o addr show sdwan0          # 出现 netmap 下发的虚拟 IP
ip route show table all | grep sdwan0
```

修复依据：`platform_openwrt.go` 原本也是 4 个 panic 桩，现删除该文件，把
`tun_linux.go`/`route_linux.go`/`exec_linux.go`/`addr_linux.go` 的构建约束从
`linux && !android && !openwrt` 放宽为 `linux && !android`，OpenWrt 直接复用同一套
`/dev/net/tun` + `iproute2` 实现；`clients/openwrt/Makefile` 的 `DEPENDS` 补上 `ip-full`
（busybox 的 `ip` 不支持 `route replace`）。

## 版本与发布

三个二进制都支持 `-version`（构建期由 `-ldflags -X` 注入）：

```bash
./bin/agent -version        # 例：df3676c-dirty (df3676c, 2026-12-14T16:38:32Z)
./scripts/release.sh        # dist/sdwan-<version>/ 与 SHA256SUMS
./scripts/package-openwrt.sh  # 用 release 产物组装 ipk（需 OpenWrt SDK/真机验证）
```

## 指标与日志

- `control` 在管理端口暴露 `/metrics`（无需令牌），含设备在线数、中继区域、ACL/DNS 条目、路径类型分布。
- `agent` 用 `-metrics-listen` 暴露对端数、生效路径数、隧道会话数、ACL 允许/拒绝计数。
- 三个二进制统一结构化日志（slog text）：`time/level/msg` + 业务字段，级别由 `-log-level` 控制。

`deploy/docker/docker-compose.yml` 提供一键两节点 demo（control + relay + 两个 agent，
`NET_ADMIN` 与 `/dev/net/tun`，compose 内自举网络与区域），见 `deploy/docker/demo.sh`。
真机验证步骤见 [runbook.md](runbook.md)。

## 一键 demo 与验证脚本

| 脚本 | 权限 | 内容 |
| --- | --- | --- |
| `scripts/smoke-local.sh` | 普通用户 | 构建、启动 control + 管理 REST、写入区域表、启动 relay 并检查监听 |
| `scripts/e2e-netns.sh` | root + `/dev/net/tun` | 两个 netns 各起一个 agent，验证直连 → 阻断 UDP 走中继 → 关闭归属中继后跨区切换 |
| `scripts/demo.sh` | root | `e2e-netns.sh` 的包装，一条命令跑完整 demo |

```bash
./scripts/smoke-local.sh     # 无需 root
sudo ./scripts/demo.sh       # 需要 root 与 /dev/net/tun，日志在 /tmp/sdwan-e2e/logs
```

### 本仓库环境的实际验证情况

- ✅ `scripts/smoke-local.sh`：已在本环境执行通过（非 root）。实测输出见下。
- ❌ `scripts/e2e-netns.sh`：**未执行**。当前开发沙箱 `uid=1000`、无 `/dev/net/tun`、
  无创建 netns 权限（`mkdir /run/netns: Permission denied`），无法创建 TUN 与网络命名空间。
  脚本已做前置检查并给出明确报错；请在具备 root 的机器上运行。

`smoke-local.sh` 实测输出（本机）：

```
== build ==
built: agent control relay
== control ==
-- PUT /relay-regions
HTTP 204
-- GET /relay-regions
[{"ID":1,"Name":"home","Hosts":["127.0.0.1:29914"]}]

== relay ==
relay listening on 127.0.0.1:29914 (plain TCP, region 1)
-- relay TCP reachable
OK
SMOKE_OK
```
