# 真机验证 Runbook

> 目标：在具备 root/TUN 的机器上，从零验证 control、relay、agent 的直连、中继与跨区切换，
> 并检查指标与日志。文中「预期输出」为参考样本；标注「未在本仓库环境执行」的步骤需特权环境。

> 交付能力与未验证项总表见 [delivery.md](delivery.md)；CI 会运行单元测试、lint、预算、
> 交叉编译、静态校验（shell/YAML）与 release 产物上传。

## 0. 验证矩阵

| 步骤 | 本仓库环境 | 说明 |
| --- | --- | --- |
| 单元测试 / lint / 预算 | ✅ 已执行 | `make check`、`golangci-lint`、`scripts/check-codebudget.sh` |
| 发布包与校验和 | ✅ 已执行 | `scripts/release.sh` + `sha256sum -c` |
| 本地冒烟（control+REST+relay+控制台） | ✅ 已执行 | `scripts/smoke-local.sh`（非 root） |
| Docker compose 两节点 demo | ❌ 未执行 | 本环境无 docker、无 `/dev/net/tun` |
| netns 直连/中继/跨区 | ❌ 未执行 | 非 root、无 netns 权限 |

## 1. 版本与单元测试

```bash
make check
./scripts/release.sh
(cd dist/sdwan-<version> && sha256sum -c SHA256SUMS)
./bin/agent -version
```

预期：

```
ok  sdwan/internal/tunnel ...
依赖方向检查通过
代码量预算检查通过
df3676c-dirty (df3676c, 2026-12-14T16:38:32Z)
```

## 2. Docker compose 一键 demo

前置：Docker 20.10+；宿主存在 `/dev/net/tun`（`modprobe tun`）；允许容器 `NET_ADMIN`。

```bash
cd deploy/docker && ./demo.sh
```

脚本会：构建镜像 → 起 control/relay/bootstrap → 等两节点在线 → A ping B → 打印 A 指标 → 停止。

预期（节选）：

```
[{"id":1,"key":"8a3f1c2d","addrs":["10.0.0.1"],"online":true,"pathKind":0,"pathRttMs":1,"pathReason":""},
 {"id":2,"key":"5b7e9a01","addrs":["10.0.0.2"],"online":true,"pathKind":0,"pathRttMs":1,"pathReason":""}]

PING 10.0.0.2 (10.0.0.2): 56 data bytes
64 bytes from 10.0.0.2: seq=0 ttl=64 time=0.9 ms
3 packets transmitted, 3 packets received, 0% packet loss

# TYPE sdwan_acl_allowed_total gauge
sdwan_acl_allowed_total 0
# TYPE sdwan_paths_active gauge
sdwan_paths_active 1
# TYPE sdwan_peers gauge
sdwan_peers 1
# TYPE sdwan_tunnel_sessions gauge
sdwan_tunnel_sessions 1
```

失败排查：`docker compose logs agent-a` 若出现 `dial tcp ... connect: connection refused`，
说明 control 未就绪（`bootstrap` 会等待，agent 有 `restart: on-failure`）。
`open /dev/net/tun: no such file` 说明宿主未加载 tun 或未映射设备。

> 说明：当前仓库环境没有 Docker 与 TUN，本步骤**未实测**。

## 3. netns 三场景（真机）

```bash
sudo ./scripts/e2e-netns.sh
```

预期输出（关键行）：

```
== 场景 1：直连
PASS direct
10.0.0.0/24 dev sdwan0 ...
== 场景 2：阻断 UDP，走中继
PASS relay-fallback
== 场景 3：关闭归属中继，跨区切换
PASS cross-region
== 日志摘要
... relay region switch from=1 to=2 addr=10.200.0.1:9444 rtt=... reason="home region unavailable, nearest region"
E2E_OK (logs: /tmp/sdwan-e2e/logs)
```

失败时脚本会 `tail` agent 日志并以非零退出。常见原因：
- `iptables` 未装或 FORWARD 默认 DROP（脚本已插入 `SDWAN_E2E` 链并允许转发）；
- 宿主已有其他 nft 表抢占 443（`nft list tables`）；
- agent 未以 root 运行导致 TUN 创建失败。

> 本仓库环境非 root、无 `/dev/net/tun`、无 netns 权限，**未实测**。

## 4. 指标端点

| 端点 | 指标 |
| --- | --- |
| `control:8080/metrics` | `sdwan_devices_total`、`sdwan_devices_online`、`sdwan_relay_regions`、`sdwan_acl_rules`、`sdwan_dns_records`、`sdwan_paths_kind_<0|1|2>` |
| `agent:9101/metrics`（`-metrics-listen`） | `sdwan_peers`、`sdwan_paths_active`、`sdwan_tunnel_sessions`、`sdwan_acl_allowed_total`、`sdwan_acl_denied_total` |

```bash
curl -H 'Authorization: Bearer demo-token' http://<control>:8080/metrics
curl http://<agent>:9101/metrics
```

`control` 的 `/metrics` 不需要鉴权（便于抓取），其余管理接口需要 Bearer 令牌。

## 5. 结构化日志

统一 `key=value` 字段，格式（slog text handler）：

```
time=2026-12-15T00:43:06.123Z level=INFO msg="control listening" addr=0.0.0.0:8443
time=... level=INFO msg="relay listening" addr=0.0.0.0:443 tls=true region=1
time=... level=INFO msg="agent starting" tun=sdwan0 control=ws://control:8443 network=1
time=... level=INFO msg="relay region switch" from=1 to=2 addr=10.200.0.1:9444 rtt=12ms reason="home region unavailable, nearest region"
```

级别用 `-log-level=debug|info|warn|error` 控制；启动与致命错误走 `error` 级别。

## 6. 收尾检查清单

- [ ] `curl /devices` 两节点 `online=true`，`pathKind` 符合预期（直连 0 / 中继 >0）
- [ ] 阻断 UDP 后 `pathReason` 出现降级原因，ping 不中断
- [ ] 停掉归属中继后 `relay region switch` 日志出现且 ping 恢复
- [ ] `sdwan_acl_denied_total` 在写入拒绝规则后增长
- [ ] `-log-level=debug` 能过滤掉 info 日志
- [ ] 重启 control 后 agent 自动重连（`connected` 日志恢复，netmap 全量重发）
