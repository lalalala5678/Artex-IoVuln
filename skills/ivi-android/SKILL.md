---
name: ivi-android
description: "目标是车机（IVI、座舱、信息娱乐系统）时调用——Android/Android Automotive 与 Linux 车机的接入与提权：工程模式开 ADB、ADB 与网络服务枚举、系统信息与敏感数据定位、WebView 与浏览器内核版本、内置 APK 拉取与逆向（硬编码密钥、导出组件、JS Bridge、TSP 接口），以及从 adb shell 到 system/root 的提权思路。"
---

# 车机（IVI）测试：Android / Linux

车机是整辆车里攻击面最大、也最容易拿到代码执行的部分：系统服务、内置应用、浏览器内核、与 T-Box/网关的本地接口。本 skill 在**已授权**前提下，从"连上车机"一路做到"读受保护数据 / 代码执行"的取证。

---

## 边界（真车必读）

| 环节 | 允许 | 禁止 |
|---|---|---|
| **枚举** | 只读命令、拉取系统 APK、低速端口扫描 | 高速扫描、把车机扫到卡顿 |
| **系统** | 读取分区表、挂载点、属性 | 刷机、改 system/vendor 分区、重启车机 |
| **应用** | 拉取并反编译、调用导出组件做无害验证 | 删除或篡改应用与数据、安装常驻服务、改账号 |
| **数据** | 取证明所需的最小样本 | 批量导出通讯录、轨迹、账号等个人数据 |
| **提权** | 用 `id`、读一个受保护文件的片段来证明 | 以提权后的身份做破坏性操作 |

---

## 接入方式

| 途径 | 说明 |
|---|---|
| ADB over TCP（5555） | 需要先打开 ADB/调试开关（见下）。`adb connect <车机IP>:5555` |
| ADB over USB | 少数车机 USB 口工作在 device 模式；多数是 host（给手机充电），要用网口的 TCP 方式 |
| WiFi | 车机热点或让车机与测试机同网 |
| 蓝牙 | 蓝牙网络共享（PAN）后得到车机 IP |
| 车载以太网 | 诊断/调试口，通常同时承载 DoIP |

### 打开 ADB：工程模式

厂商入口各不相同，依次尝试并**记录进入路径**（能开 ADB 并证明连通，本身就是一项成果）：

- 拨号盘暗码 `*#*#<数字>#*#*`（工程/工厂/测试模式）。
- 设置 → 关于 → 连点版本号或硬件版本。
- 长按面板上的版本信息图标或特定按键组合（常见 5–10 秒）。
- 工程菜单里的"ADB 调试 / USB 调试 / 允许网络 ADB"开关。

---

## 执行路线图

```
Phase 1 ADB 枚举 → Phase 2 网络服务 → Phase 3 权限与提权面 → Phase 4 浏览器/WebView
  → Phase 5 敏感数据定位 → Phase 6 内置 APK 逆向 → 汇报
```

### Phase 1 — ADB 枚举

```bash
adb connect <车机IP>:5555 && adb devices -l
adb shell getprop | grep -E 'ro\.(product\.|build\.version|build\.fingerprint|build\.type|debuggable|secure|boot\.verifiedboot|boot\.flash)'
adb shell id; adb shell getenforce; adb shell uname -a
adb shell 'which su; ls -l /system/xbin/su /system/bin/su /sbin/su /su/bin/su 2>/dev/null'
adb shell pm list packages -f -s | head -100        # 系统 APK 路径
adb shell pm list packages -3                       # 第三方应用
adb shell 'ss -lntup 2>/dev/null || netstat -tlnp'  # 监听端口
adb shell ip addr; adb shell ip route               # 其它网段 = 车内网 / T-Box
adb shell service list
adb shell dumpsys webviewupdate                     # WebView 提供者与版本
adb shell 'ls /dev | grep -iE "can|ttyUSB|diag"'; adb shell 'ip link | grep -i can'
adb shell mount | grep -E ' /(system|vendor|data|odm|product) '
adb shell pm list features | grep -i automotive     # 命中即 Android Automotive
```

拿到的是 `uid=2000(shell)`：**在这个权限下执行命令本身不是漏洞**，价值在于以此为起点拿更高权限或读受保护数据。

### Phase 2 — 网络服务

从测试机对车机做低速全端口扫描，再看每个开放服务：

```bash
nmap -Pn -T2 -sV -p- <车机IP>
```

重点端口：`5555` ADB、`22`/`23`、`80`/`8080`/`8443`（调试或本地 Web 服务）、`13400` DoIP、`1883`/`8883` MQTT、厂商自定义高位端口（T-Box/网关代理、诊断代理、OTA、投屏）。Web 服务交给 `api-recon`，MQTT 交给 `mqtt-iov`。

### Phase 3 — 权限与提权面

- **已是 root（`su` 可用）**：直接转到 Phase 5 读受保护数据。
- **内核**：`uname -r` + `ro.build.version.security_patch` 对照公开的本地提权漏洞；只在能确认无副作用时验证，验证完立刻停。
- **SUID 与系统服务**：`find / -perm -4000 -type f 2>/dev/null`；以 root 运行、监听 TCP 或 Unix socket（`ls /dev/socket /data/local/tmp` 下的 `localabstract`）且无鉴权的原生服务。
- **可写分区**：`mount` 里以 `rw` 挂载的 `/system`、`/vendor`、`/odm`。
- **系统应用的导出组件**：`sharedUserId="android.uid.system"` 的 priv-app 里，`exported="true"` 且没有权限保护的 Service/Receiver/Provider——通过它们让代码以 system 身份执行。
- **代码执行**：拿到 root、system 或任意系统应用身份执行自己的代码，才算系统级代码执行。

### Phase 4 — 浏览器与 WebView 内核

```bash
adb shell dumpsys webviewupdate                         # 当前 WebView 包与版本
adb shell pm dump <浏览器包名> | grep -E 'versionName|minSdk'
```

内核版本偏旧时，查已知的 `file://` 读取、CORS/XSS 绕过类问题，并**真的读到文件内容**才算；只有崩溃不算。看车内浏览器从哪里能被外部触发加载页面（热点门户页、扫码、导航搜索框、第三方应用的链接），再配合下面的 JS Bridge。

### Phase 5 — 敏感数据定位

每一类都要证明"当前可用"，只取最小样本：

| 数据 | 位置线索 | 证明方式 |
|---|---|---|
| 蓝牙配对信息 | `/data/misc/bluedroid/`、`/data/misc/bluetooth/`（需 root） | 用其中的 Link Key 完成一次认证 |
| Wi-Fi 保存口令 | `/data/misc/wifi/`、`/data/misc/apdatadata/` 下的 `WifiConfigStore*.xml`、`wpa_supplicant.conf`（需 root） | 连上该网络 |
| 导航历史与轨迹 | 地图应用的数据库与缓存目录 | 读出并显示条目 |
| 通讯录、通话记录缓存 | 车机连手机后落盘的同步目录 | 读出并显示条目 |
| TSP/账号凭据 | 车机侧应用的私有目录、`shared_prefs` | 用凭据成功登录或调用接口并回显 |
| 车辆证书与密钥 | T-Box 通信模块的客户端证书/私钥 | 以车辆身份连上车辆侧接口 |
| 云端 SSH/FTP/MQTT 凭据 | 配置文件、脚本、环境变量 | 现场登录成功 |

### Phase 6 — 内置 APK 逆向

```bash
adb shell pm path <包名>; adb pull <base.apk 路径> base.apk
jadx -d out/ base.apk                              # 或 apktool d -o out base.apk
grep -rnE 'https?://|wss?://|tcp://|mqtt' out/sources | grep -vE 'schemas\.android|google|apache|github' | head -40
grep -rnEi '(ak|sk|secret|appkey|app_key|signkey|aeskey|hmac|privatekey|password)\s*=\s*"' out/sources | head -40
grep -rn '@JavascriptInterface' out/sources
grep -rnE 'setJavaScriptEnabled|addJavascriptInterface|setAllowFileAccess|setAllowUniversalAccess|setAllowFileAccessFromFileURLs' out/sources
```

- **导出组件**：`AndroidManifest.xml` 里 `exported="true"` 且没有 `permission` 保护的 Activity/Service/Receiver/Provider；Content Provider 的 `openFile` 是否拼接外部传入的路径（目录穿越）。
- **JS Bridge**：`@JavascriptInterface` 方法若能读文件、执行命令，再看哪些可控页面能进到这个 WebView。仅仅"把链接跳转到浏览器"不算利用。
- **签名与加密逻辑**：搜 `Interceptor`、`sign`、`nonce`、`timestamp`、`Cipher.getInstance`、`Mac.getInstance`；密钥在 Java 层直接可见，在 `lib/*.so` 里交给 `rea-reverse`。
- **加固 APK**（梆梆、360、腾讯乐固、爱加密）：`apktool` 后只见壳的包名和 so。脱壳需要真机环境，优先做不依赖脱壳的项目（流量、导出组件行为）。
- 车辆专属应用的进一步测试交给 `tsp-app-api`。

---

## 交付

- 每个确认问题 `report_finding`：提权与代码执行、未授权可读的敏感数据、可用的凭据、导出组件越权、浏览器/WebView 文件读取、未鉴权的本地服务。
- `insert_components` 写入车机组件：系统（`type=other`，版本用 `ro.build.version.release` 与安全补丁级别）、Web 服务（`web`）、ADB/SSH（`ssh`）、MQTT（`mqtt`）等，`component_name` 用应用或服务名。
- 证据：命令输出、APK 哈希与反编译片段、凭据的验证方式。个人数据的正文**不保留**，只记数据类型、条数与所在路径。
