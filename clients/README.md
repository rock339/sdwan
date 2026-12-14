# 移动端客户端（Android / iOS）

移动端只做**外壳**：系统 TUN、socket 保护、登录/节点/连接状态界面、密钥托管。
协议、Noise 握手、路径选择、中继、ACL 全部复用 `internal/agent`，不改引擎行为。

| 平台 | 目录 | 语言 / 框架 | TUN 注入方式 |
| --- | --- | --- | --- |
| Android | [`clients/android`](android) | Kotlin + Compose + `VpnService` | `ParcelFileDescriptor.detachFd()` → Go |
| iOS | [`clients/ios`](ios) | SwiftUI + `NEPacketTunnelProvider` | `NEPacketTunnelFlow` 回调 → Go |
| 桥接层 | [`clients/bridge`](bridge) | Go + `gomobile bind` | 两种 `platform.TunDevice` 适配器 |

---

## 1. 与引擎的边界

勘察结论（代码依据）：

| 能力 | 位置 | 移动端如何处理 |
| --- | --- | --- |
| TUN 抽象 | `internal/platform/contract.go`：`TunProvider` / `TunDevice` | 桥接层实现 fd 型（Android）与 packetFlow 型（iOS） |
| 路由/地址 | `internal/platform/contract.go`：`RouteManager` / `AddrManager` | 建立隧道时一次性交给系统；运行期不增删（见 §5） |
| 密钥 | `cmd/agent/main.go` 从文件加载；`agent.Config.NodeKey` 为 X25519 私钥 | Go 侧生成 → Android Keystore / iOS Keychain 保存 → 启动时以 base64 传入 |
| 控制面 | `internal/control/client.go`：`NewClientWithSigner` + `Netmap()` | 桥接层先取一次 netmap（`Prepare`），再交给 `agent.New` |
| 装配 | `internal/agent/agent.go`：`agent.New(cfg, deps)` | 桥接层等价于 `cmd/agent` 的装配入口 |
| UDP 监听 | `agent.New` 内部 `net.ListenUDP` | 新增可选 `Deps.ListenUDP`，移动端在 bind 前调用 `VpnService.protect` |

引擎侧唯一改动：`internal/agent.Deps` 新增可选的 `ListenUDP`（默认路径仍调用
`net.ListenUDP`，Linux/OpenWrt 行为不变）。

### 两阶段连接

```
登录（Prepare）──► 控制面 AUTH ──► 首个 netmap（Self.Addrs / 路由 / DNS / 对端）
        │
        ▼
系统建 TUN（地址+路由+DNS+MTU）──► detachFd / packetFlow ──► Start(引擎)
```

原因：Android `VpnService.Builder` 与 iOS `NEPacketTunnelNetworkSettings` 都只允许在
建立接口时声明地址与路由，运行期无法逐条修改，因此必须先拿到 netmap 再建 TUN。
控制面按 `NodeKey` 复用已分配地址（`ensureDevice`），所以 Prepare 与 Start 得到的地址一致。

---

## 2. Go 桥接层 `clients/bridge`

包名 `sdwanmobile`，用 `gomobile bind` 产出 Android AAR 与 iOS XCFramework。
所有导出函数只使用 gomobile 支持的类型，参数/返回值用 JSON 字符串。

| 导出 | 作用 |
| --- | --- |
| `GenerateKeys()` | 生成 Ed25519 机器密钥 + X25519 节点密钥（base64 JSON） |
| `Prepare(cfgJSON)` | 连控制面取首个 netmap，返回地址/路由/DNS/对端 JSON |
| `Start(cfgJSON)` | Android：用 `tunFd` 启动引擎 |
| `StartPacketFlow(cfgJSON, flow)` | iOS：用 packetFlow 启动引擎 |
| `Stop()` / `Status()` | 停止 / 取状态 JSON |
| `SetProtector` / `SetLogger` / `SetStatusListener` | 宿主回调（保护 socket、日志、状态） |

实现要点：

- `fdTun`（`tun.go`）：`os.NewFile(uintptr(fd))`，fd 所有权归 Go；`Close` 解阻塞读。
- `flowTun`：把 Swift 的同步 `readPacket/writePacket` 适配成 `platform.TunDevice`。
- `mobileRoutes`：接受 `RouteManager` 调用但不写系统表（运行期路由由系统隧道固定）。
- `protectedListenUDP`：`net.ListenConfig.Control` 在 bind 前调用
  `VpnService.protect(fd)`，失败即启动失败，避免探测/隧道流量回环。
- 密钥不落 Go 侧磁盘；`Prepare` 结束后立即关闭控制面连接，`Start` 重新认证。

构建（Linux 上已验证 Android 目标）：

```bash
export ANDROID_HOME=/opt/android-sdk
export ANDROID_NDK_HOME=/opt/android-sdk/ndk/26.1.10909125
export JAVA_HOME=/path/to/jdk17
./clients/android/scripts/build-aar.sh
# 产物：clients/android/app/libs/sdwanmobile.aar
```

iOS 框架只能在 macOS + Xcode 上构建：

```bash
./clients/ios/scripts/build-xcframework.sh
# 产物：clients/ios/Frameworks/SdwanMobile.xcframework
```

工具链版本要求：Go 1.22+、gomobile `v0.0.0-20241108191957-fa514ef75a0f`
（版本已通过根目录 `tools.go` 固定）、JDK 17、Android SDK 34、NDK 26.1、Gradle 8.7。

桥接层单测（已执行）：

```bash
go test ./clients/bridge/ -v
# PASS: TestNetInfoFromMap / TestFdTunReadWrite / TestConfigKeysValidation / TestGenerateKeysRoundTrip
```

---

## 3. Android

### 结构

```
clients/android/
├── settings.gradle.kts / build.gradle.kts / gradle.properties / gradlew
├── app/build.gradle.kts
├── app/src/main/AndroidManifest.xml
├── app/src/main/java/com/sdwan/client/
│   ├── SdwanApp.kt               # 注册 Go 日志/状态回调
│   ├── MainActivity.kt           # 单 Activity + VPN 授权
│   ├── core/EngineFacade.kt      # AAR 门面 + JSON 模型（NetConfig/EngineStatus/SessionConfig）
│   ├── core/SecureStore.kt       # Android Keystore AES-256-GCM 包装
│   ├── core/EngineStatusBus.kt   # Go 回调 → StateFlow
│   ├── net/TunnelController.kt   # VpnService 生命周期编排（可单测）
│   ├── net/AndroidVpnPlatform.kt # VpnService.Builder / detachFd / protect
│   ├── net/SdwanVpnService.kt    # 前台服务 + 常驻通知
│   └── ui/...                    # Compose 登录页、连接状态页、节点列表页、设计令牌
├── app/src/test/...              # JVM 单测（10 条）
└── app/src/androidTest/...       # Compose UI 测试（源码已写，未执行）
```

生命周期固定为 `establish() → setProtector → engine.start(fd)`；任一步失败都会
`closeTunnel + engine.stop` 回滚，避免 VpnService 泄漏。`onRevoke`（系统撤销/其他 VPN 抢占）
与 `onDestroy` 也走同一清理路径。

### 权限与清单

| 项 | 值 | 说明 |
| --- | --- | --- |
| `INTERNET` / `ACCESS_NETWORK_STATE` | 普通权限 | 控制面/中继/UDP 探测 |
| `POST_NOTIFICATIONS` | Android 13+ 运行时权限 | 前台服务通知；拒绝不影响隧道 |
| `FOREGROUND_SERVICE` | 普通权限 | 常驻服务 |
| `FOREGROUND_SERVICE_SPECIAL_USE` | Android 14+ | 前台服务类型 `specialUse`，附 `PROPERTY_SPECIAL_USE_FGS_SUBTYPE=sdwan-tunnel` |
| `BIND_VPN_SERVICE` | service 级权限 | 只允许系统绑定 VpnService |
| VPN 授权 | `VpnService.prepare()` | 首次连接弹系统确认框，结果码非 OK 不启动 |
| 网络安全配置 | `res/xml/network_security_config.xml` | 默认禁明文，仅放行 `10.0.2.2` / `localhost` / `127.0.0.1` |

### 构建与实测（本环境）

实际使用的工具链：Microsoft JDK 17.0.21、Android SDK（platforms;android-34、
build-tools;34.0.0、NDK 26.1.10909125）、Gradle 8.7、AGP 8.4.2、Kotlin 1.9.24。

| 步骤 | 命令 | 结果 |
| --- | --- | --- |
| 桥接 AAR | `./clients/android/scripts/build-aar.sh` | ✅ `sdwanmobile.aar` 23MB（4 个 ABI） |
| 编译 Debug APK | `./gradlew :app:assembleDebug` | ✅ `app-debug.apk` 38MB |
| JVM 单测 | `./gradlew :app:testDebugUnitTest` | ✅ 10/10 通过（TunnelControllerTest 6、BridgeConfigTest 4） |
| androidTest 编译 | `./gradlew :app:assembleDebugAndroidTest` | ✅ 测试 APK 编译通过 |
| Compose UI 测试执行 | `./gradlew :app:connectedDebugAndroidTest` | ❌ **未执行**：本环境无 Android 模拟器/真机（无 KVM、无系统镜像） |
| 真机联调 | — | ❌ **未执行**：无实体设备，控制面/中继未在公网验证 |

`local.properties`（`sdk.dir`）与 `app/libs/*.aar` 均已忽略提交，需本地生成。

### Android 后台与系统限制

- 前台服务在连接期间常驻，通知不可滑除（`setOngoing(true)`）；Android 12+ 从最近任务划掉
  应用通常不会杀死带前台服务的进程，但厂商省电策略仍可能回收，需要引导用户加白名单。
- 省电模式下 Doze 会限制 UDP 探测节奏，路径评分可能变慢；引擎自身的重连/退避可恢复。
- 运行期无法修改 TUN 地址与路由：netmap 新增子网路由后需断开重连（`刷新配置` 只更新
  netmap 缓存与节点列表，不会热改系统路由）。
- `addDisallowedApplication(自身包名)` 让控制面/中继 TCP 与 Go 的 UDP socket 不走 VPN，
  与 `protect()` 构成双保险；代价是本应用自身流量不进隧道（其它应用正常分流）。

---

## 4. iOS

### 结构

```
clients/ios/
├── SdwanApp.xcodeproj/              # 手写工程（3 个 target）+ 共享 scheme
├── project.yml                      # XcodeGen 等价定义（可选重建）
├── SdwanApp/                        # 主 App（SwiftUI）
│   ├── RootView.swift / LoginView.swift / ConnectionView.swift / NodeListView.swift
│   ├── AppModel.swift / TunnelManager.swift / GoBridge.swift / Theme.swift
│   ├── Info.plist / SdwanApp.entitlements
│   └── Shared/SdwanModels.swift, Shared/KeychainStore.swift
├── SdwanPacketTunnel/               # Network Extension
│   ├── PacketTunnelProvider.swift
│   ├── PacketFlowBridge.swift
│   ├── Info.plist / SdwanPacketTunnel.entitlements
├── SdwanTests/                      # XCTest（状态机 + 配置编解码）
└── scripts/build-xcframework.sh
```

- 主 App 负责登录（Prepare）、节点列表、连接/断开；`TunnelManager` 用
  `NETunnelProviderManager` 安装配置并通过 `providerConfiguration["payload"]` 把
  netmap 与会话参数传给扩展。
- 扩展在 `startTunnel` 里构造 `NEPacketTunnelNetworkSettings`（地址、路由、DNS、MTU 1240），
  成功后调用 `GoBridge.startPacketFlow`。
- `PacketFlowBridge` 用 `NSCondition` 把异步 `readPackets` 适配为 Go 需要的同步读，
  队列上限 256 包、超限丢最旧包。

### App Group、Keychain 与共享

| 数据 | 位置 | 说明 |
| --- | --- | --- |
| 控制面地址、网络、netmap 缓存 | App Group `group.com.sdwan.client`（`UserDefaults`） | 非敏感，App 与扩展都可读 |
| 机器私钥、节点私钥 | Keychain（`kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly`） | 仅主 App 持久化；扩展不直接读 |
| 启动参数 | `providerConfiguration["payload"]` | 启动瞬间由系统传给扩展（WireGuard 官方 App 同做法） |

> 若后续需要扩展独立读密钥：两个 target 配置同一 `keychain-access-groups`，并在
> `KeychainStore` 设置 `kSecAttrAccessGroup`。当前实现避免硬编码 Team ID。

### Entitlement

| Target | Entitlement |
| --- | --- |
| SdwanApp | `com.apple.security.application-groups = [group.com.sdwan.client]` |
| SdwanPacketTunnel | 同上 + `com.apple.developer.networking.networkextension = [packet-tunnel-provider]` |

主 App 的 `Info.plist` 无需 `UIBackgroundModes`：隧道由扩展持有，扩展由系统按需拉起。

### 构建与验证状态（重要）

| 步骤 | 状态 |
| --- | --- |
| SwiftUI / 扩展 / XCTest 源码 | ✅ 已完成（含手写 `project.pbxproj` 与共享 scheme） |
| `gomobile bind -target=ios` 生成 XCFramework | ❌ **未执行**：需要 macOS + Xcode（`clang`/iOS SDK），本环境为 Linux |
| `xcodebuild build` / `xcodebuild test` | ❌ **未执行**：无 Xcode、无 iOS 模拟器 |
| 真机（Network Extension 需要开发者账号与 provisioning profile） | ❌ **未执行** |

因此 iOS 侧代码属于“已写完、未编译、未运行”。首次在 macOS 上打开时需要：

1. `./clients/ios/scripts/build-xcframework.sh` 生成 `Frameworks/SdwanMobile.xcframework`；
   若 Xcode 报 `No such module 'SdwanMobile'`，按 xcframework 内实际 `.framework` 名
   （gomobile 可能按 Go 包名生成 `Sdwanmobile.framework`）调整 `GoBridge.swift` 的 import
   与工程引用，其余代码不受影响；
2. 在 Xcode 中为两个 target 选择 Team，确认 App Group 与 Network Extension entitlement
   在开发者账号下可用；
3. `xcodebuild -project SdwanApp.xcodeproj -scheme SdwanApp -destination 'generic/platform=iOS' build`；
4. 单元测试：`xcodebuild test -project SdwanApp.xcodeproj -scheme SdwanApp \
   -destination 'platform=iOS Simulator,name=iPhone 15'`。

### iOS 限制与已知风险

- 扩展内存上限通常约 15MB（因机型/系统而异）：Go 运行时、隧道缓冲区与 256 包队列都在
  这个预算内；超限会被系统以 `jetsam` 杀掉，表现为隧道反复重建。
- 系统可能在后台回收扩展；`NETunnelProviderManager` 的 on-demand 未启用，掉线后需用户手动重连。
- `NEPacketTunnelProvider` 只允许一个活动隧道；其它 VPN 应用启动会顶掉本连接（`onRevoke` 路径）。
- `providerConfiguration` 中的私钥由系统保存的 VPN 配置承载，安全性弱于 Keychain；
  生产建议改用共享 Keychain access group（见上表）。
- 扩展链接的 `SdwanMobile.framework` 由 gomobile 生成，未显式设置
  `APPLICATION_EXTENSION_API_ONLY`，上架前需确认无受限 API。
- `xcodeproj` 为手写，未在 Xcode 中打开验证；`project.yml` 是等价定义，可用于重建。

---

## 5. 两端共同的已知限制

1. **运行期路由不可变**：netmap 新增子网路由需要重连；Android 无法绕过（非 root），
   iOS 需重建 `NEPacketTunnelNetworkSettings`（可作为后续增强）。
2. **DNS 只在建隧道时下发**：引擎的 `DNSManager` 在移动端是空实现；虚拟域名解析依赖
   系统 DNS 配置，未内置 53 服务。
3. **UDP 固定端口**：默认监听 `0.0.0.0:41641`；同一网络内多台设备可能冲突（可后续改为随机端口 +
   控制面回填）。
4. **引擎的 `internal/platform` 移动端桩未动**：`platform_android.go` / `platform_darwin.go`
   仍是 `panic("not implemented")`。移动端 TUN 适配放在 `clients/bridge`，避免改变引擎的
   平台注入契约；若要让 `cmd/agent` 直接在 Android 上跑，需要另行实现这两个桩。
5. **无真机验证**：Android 仅在本环境完成编译与 JVM 单测；iOS 仅完成源码与工程文件。

---

## 6. 后续建议

1. 轮换移动端密钥（`control.Client.RotateNodeKey` 已具备接口），并在 Keychain/Keystore
   中记录密钥版本。
2. 增加 Android `connectedDebugAndroidTest`（需要模拟器）与 iOS 真机 UI 测试。
3. 引入共享 Keychain access group，去掉 `providerConfiguration` 中的私钥。
4. 对 netmap 路由变化实现“提示重连”，或在 iOS 上重建隧道设置。
