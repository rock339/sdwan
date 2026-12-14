# 评估：把地址/路由配置从 `ip` 命令换成 netlink

> 结论先行：**本轮不替换**。现有 `ip` 实现满足当前变更频率与预算，netlink 收益不足以覆盖
> 600 行左右的新增代码与测试改造成本。给出触发条件与实施路径，供 T6/T7 决策。

## 1. 现状

| 能力 | 实现 | 位置 |
| --- | --- | --- |
| TUN 创建与地址/MTU/up | `ioctl(TUNSETIFF)` + `ip addr/link` | `internal/platform/tun_linux.go` |
| 地址增删（含回滚） | `ip -o addr show` / `ip addr add|del` | `internal/platform/addr_linux.go` |
| 路由增删改查 | `ip route add|del|replace`、`ip -o addr` | `internal/platform/route_linux.go` |
| MSS 钳制 | `iptables/ip6tables -C/-A` | `internal/platform/mss_linux.go` |

三者都通过可替换的 `commandRunner` 注入，测试用桩验证"命令组合 + 回滚顺序"，无需 root。

## 2. 改动面（若切换到 netlink）

| 项 | 说明 | 预估 |
| --- | --- | --- |
| 消息编解码 | RTM_NEWADDR/DELADDR、RTM_NEWROUTE/DELROUTE/GETROUTE 的 nlmsghdr/ifaddrmsg/rtmsg 与属性对齐 | ~300 行 |
| 错误处理 | `NLMSG_ERROR` → errno 映射（EEXIST/ENODEV/ENOBUFS），与现有 `ErrNotFound` 等语义对齐 | ~60 行 |
| 地址回滚 | 需要自己维护"应用前快照"，netlink 无事务；逻辑与现有 `rollbackAddrs` 等价 | 复用 |
| 路由差异计算 | 需要 RTM_GETROUTE dump 解析，判断哪些路由属于本进程管理 | ~120 行 |
| 测试改造 | 从"命令断言"改为"netlink 消息快照"或 netns 集成测试（需特权） | ~150 行 |
| 合计 | | **约 600–700 行**，platform 预算需再次上调 |

依赖：`golang.org/x/sys/unix`（已在依赖树），无需新第三方库。

## 3. 收益

| 收益 | 量化（估算） |
| --- | --- |
| 去掉 fork/exec | 每次变更省 2–5ms 与一次进程创建；当前地址/路由只在 netmap 变化时触发（低频） |
| 错误码精确 | 可区分 `EEXIST`/`ENODEV`，避免解析 stderr 字符串 |
| 原子批量 | TUN + 地址 + 路由可在一次 netlink 会话内完成，减少中间态 |
| 去 iproute2 依赖 | OpenWrt 精简镜像缺少 `ip` 时仍可用（但 busybox 通常自带） |

当前痛点（需要 netlink 才能解决）尚不存在：变更频率低、失败回滚已有、`ip` 输出解析已覆盖测试。

## 4. 风险与成本

- **预算**：platform 当前 423 行（预算 500），netlink 方案 +600 行会再次突破预算，需要拆分
  `platform/netlink` 子包并重新评估代码量门槛。
- **兼容性**：老内核（OpenWrt 18.06 之前）部分属性缺失，需要降级路径。
- **测试门槛**：netlink 行为只能在 netns/特权环境验证，CI 目前无该能力，测试覆盖会退化。
- **收益错配**：真正的性能热点在数据面（每包加解密与 syscall），地址配置属于控制面低频操作。

## 5. 触发条件（满足任一条再动手）

1. 地址/路由变更频率 > 1 次/秒（例如大规模漂移或频繁重连场景）；
2. 部署环境确认无 `ip`/`iptables`（纯 busybox 且未裁剪）；
3. 需要原子批量配置以消除"先加地址后加路由"的中间态风险；
4. T6 OpenWrt 实测显示 `ip` 调用导致 WAN 重连恢复超出 10s 门槛。

## 6. 实施路径（若触发）

1. 新增 `internal/platform/netlink` 子包，保持 `AddrManager`/`RouteManager` 接口不变；
2. 先替换 `RouteManager`（调用频率更低、逻辑更简单），保留 `ip` 版本做灰度开关；
3. 再替换 `AddrManager`，测试改为"消息快照 + netns 冒烟"；
4. 用 `go test -bench` 对比两版的 `SetAddrs/Replace` 延迟与 CPU，再决定默认实现。

在此之前，`ip` 方案继续作为默认实现，并保留可注入 `commandRunner` 的测试能力。
