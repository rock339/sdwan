# sdwan

参考 Tailscale 机制、自研控制面与数据面的组网工具（不用 WireGuard）。
三个二进制：`agent`（节点）、`control`（协调器 + 管理面 + Web 控制台）、`relay`（区域中继）。

## 前置条件

| 项 | 要求 |
| --- | --- |
| 构建 | Go 1.22+（`go.mod` 声明 1.22）；`iproute2`、`iptables`/`nftables` |
| 运行 agent | Linux，root 或 `CAP_NET_ADMIN`，存在 `/dev/net/tun` |
| 端口 | control `8443/tcp`（WS）；agent `41641/udp`；relay `443/tcp`（或自定义） |
| 支持的发布目标 | linux amd64/arm64、openwrt mips/mipsle |

> Windows 不受支持：`internal/platform` 没有 Windows TUN 后端（构造函数会 panic），
> 且 `control` 的 SQLite 驱动在 mips 上按设计排除（control 只跑在服务器架构）。

## 一、构建与版本

```bash
go build ./...                 # 校验
make check                     # 格式/vet/依赖方向/代码预算/单测
./scripts/release.sh           # 产出 dist/sdwan-<version>/ 与 SHA256SUMS
./bin/agent -version           # 版本由 -ldflags 注入：<version> (<commit>, <date>)
```

`scripts/release.sh` 使用 `-X sdwan/internal/version.{Version,Commit,Date}` 注入版本，
构建 linux amd64/arm64（agent+control+relay）与 openwrt mips/mipsle（agent+relay），
并对每个文件与 tar.gz 生成 `SHA256SUMS`。校验：

```bash
cd dist/sdwan-<version> && sha256sum -c SHA256SUMS
```

## 二、从零到首个节点互通

以下示例把 control、relay 放在同一台服务器，两台客户端分别是 `A`、`B`。

### 1. 启动 control

```bash
mkdir -p /var/lib/sdwan
./bin/control \
  -listen 0.0.0.0:8443 \
  -admin-listen 127.0.0.1:8080 \
  -admin-token 'change-me' \
  -storage /var/lib/sdwan/sdwan.db \
  -token-key /var/lib/sdwan/token.key \
  -web-root ./web
```

- 首次启动自动创建网络 `ID=1`（`10.0.0.0/24`、`fd00::/64`），并生成 `token.key` / `token.key.pub`。
- 打开 `http://<服务器>:8080/`（先在控制台顶栏填 `-admin-token` 的值）即可看到控制台。

### 2. 配置中继区域

```bash
curl -H 'Authorization: Bearer change-me' -X PUT http://127.0.0.1:8080/relay-regions \
  -d '{"id":1,"name":"home","hosts":["<服务器公网IP>:443"]}'
```

没有中继也能直连；中继是直连失败时的兜底。

### 3. 启动 relay（可选但建议）

```bash
./bin/relay -listen 0.0.0.0:443 -region 1 \
  -token-pub /var/lib/sdwan/token.key.pub \
  -tls-cert /etc/sdwan/relay.crt -tls-key /etc/sdwan/relay.key
```

不提供证书时为明文 TCP（仅内网/demo）；生产请用 TLS 或前置 TLS 代理，并放行 443/tcp。

### 4. 在 A、B 上启动 agent

```bash
sudo ./bin/agent \
  -listen 0.0.0.0:41641 \
  -control ws://<服务器>:8443 \
  -network 1 \
  -tun sdwan0 -mtu 1240 \
  -relay-region 1
```

- 首次运行自动生成 `machine.key`（Ed25519）与 `node.key`（X25519，0600）。
- agent 会用 netmap 的 `Self.Addrs` 热配置 TUN 地址与路由，并在控制台设备页显示在线状态、
  当前路径（直连/对等中继/区域中继）、RTT 与最近切换原因。

### 5. 验证互通

```bash
# 在 A 上（虚拟地址以控制台/设备接口为准）
ping 10.0.0.2
```

控制台或 `GET /devices` 应看到两台节点在线，`pathKind` 为 0（直连）或 >0（中继）。
若两端都在 NAT 后且直连失败，agent 会在约 15s 内降级到中继，`pathReason` 会记录原因。

### 6. 策略与 DNS（可选）

```bash
TOKEN='Authorization: Bearer change-me'
# ACL：只允许 A(10.0.0.1) 访问 B(10.0.0.2) 的 22/tcp
curl -H "$TOKEN" -X PUT http://127.0.0.1:8080/acl -d '{"netId":1,"rules":[
  {"Src":"10.0.0.1/32","Dst":"10.0.0.2/32","Proto":6,"Ports":[{"Lo":22,"Hi":22}]}
]}'

# DNS：虚拟域名
curl -H "$TOKEN" -X PUT http://127.0.0.1:8080/dns -d '{"netId":1,"records":[
  {"Name":"nas.sdwan","Addrs":["10.0.0.2"]}
]}'
```

agent 可加 `-dns-hosts /tmp/sdwan-hosts` 生成 hosts 片段，交给 systemd-resolved 或 dnsmasq。

## 三、OpenWrt

物料在 `clients/openwrt/`：

| 文件 | 作用 |
| --- | --- |
| `Makefile` | 包定义（`golang.mk`，依赖 `kmod-tun`、`nftables`） |
| `files/sdwan.config` | UCI 默认配置（`/etc/config/sdwan`） |
| `files/sdwan.init` | procd 启动：agent 常驻、relay 可选、respawn |
| `files/sdwan-nft.sh` | 独立 `table inet sdwan`，放行/限速中继 443；`fw4 reload` 不清除 |
| `files/sdwan-dnsmasq.sh` | 写 `/tmp/dnsmasq.d/sdwan.conf`（`addn-hosts` + `rebind-domain-ok`） |

用 OpenWrt SDK 构建：

```bash
# 在 SDK 目录
cp -r <repo> package/sdwan && cd package/sdwan/clients/openwrt
make package/sdwan/compile V=s
```

或先用 `./scripts/release.sh` 生成 mips 产物，再组装 ipk：

```bash
ARCH=mips_24kc TARGET=linux-mipsle ./scripts/package-openwrt.sh
```

UCI 示例（`/etc/config/sdwan`）：

```sh
config sdwan 'main'
	option enabled '1'
	option control_url 'wss://control.example'
	option network '1'
	option relay_region '1'
	option dns_domain 'sdwan.internal'
	option relay_enabled '0'
```

然后 `/etc/init.d/sdwan enable && /etc/init.d/sdwan start`。

> **未验证**：本仓库的 CI/开发环境没有 OpenWrt SDK、也没有 opkg/目标设备，因此
> `clients/openwrt/Makefile`、ipk 组装与 `opkg install` 未实测；`scripts/package-openwrt.sh`
> 在没有 `ar` 时会退化为 tar.gz 形式的 `.ipk`（opkg 可能不接受）。需在 SDK 或真机上验证。

## 四、Docker 一键 demo

```bash
cd deploy/docker && ./demo.sh
```

compose 内自举网络与区域，起 control + relay + agent-a/agent-b（`NET_ADMIN` + `/dev/net/tun`），
等待两节点在线后自动执行 A ping B 并打印 agent 指标。指标端点与结构化日志见
[docs/cli.md](docs/cli.md)；真机验证清单见 [docs/runbook.md](docs/runbook.md)。

## 五、交付状态

能力清单、已验证/未验证项与原因、部署形态、CI 覆盖与下一步见
[docs/delivery.md](docs/delivery.md)。当前本地验证：149 个测试通过、代码预算 6777/6850、
交叉编译（含 openwrt mips/mipsle）与发布校验通过；Docker compose 与 TUN/netns 链路因环境
无 Docker/特权未实测。

## 六、验证脚本

| 脚本 | 权限 | 内容 |
| --- | --- | --- |
| `scripts/smoke-local.sh` | 普通用户 | 构建、control/REST/relay、控制台静态页 |
| `scripts/e2e-netns.sh` / `scripts/demo.sh` | root + `/dev/net/tun` | 双 netns 直连 → 阻断 UDP 走中继 → 跨区切换 |
| `scripts/release.sh` | 普通用户 | 发布包 + SHA256SUMS |
| `scripts/package-openwrt.sh` | 普通用户 | 用发布产物组装 ipk |

## 七、已知限制

- Windows 无平台实现；macOS/iOS/Android 仅有接口桩，未接系统隧道。
- 控制面为单实例 SQLite；多副本需要 PostgreSQL（T7.2）与成员表列举。
- 路径遥测为 5s 尽力上报，仅当前生效路径。
- 管理 REST 为单一共享令牌；生产需 TLS/反代与更细粒度鉴权。
