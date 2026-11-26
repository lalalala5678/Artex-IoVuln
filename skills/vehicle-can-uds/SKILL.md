---
name: vehicle-can-uds
description: "拿到车辆 OBD/诊断口或车载以太网接入，需要测试 ECU 与网关的诊断面时调用——CAN 总线被动监听、ISO-TP/UDS 请求、DID 读取、0x27 安全访问（Seed-Key）的取证与算法还原路线、DoIP 发现，以及真车上不能碰的服务（刷写、复位、洪泛）。分析 ECU 固件配合 rea-reverse。"
---

# 车载 CAN / UDS 诊断测试

车端 ECU、网关、T-Box 的诊断接口（UDS，ISO 14229）是实车攻击面里最深的一块：读敏感数据、解开安全访问（Seed-Key）、进而触达受保护的服务。本 skill 在**已授权**前提下，按"先取证、再只读、最后才是还原算法"的顺序推进。

---

## 边界（真车必读）

| 环节 | 允许 | 禁止 |
|---|---|---|
| **总线** | 被动监听、低速单帧请求 | 洪泛、高频扫描、占用带宽影响实车报文 |
| **诊断读** | 读 DID、读 DTC、读版本/零件号、会话切换、Tester Present | — |
| **诊断写** | — | 写 DID（0x2E）、例程控制（0x31）、清码（0x14）、通信控制（0x28）、DTC 设置（0x85） |
| **刷写** | — | 请求下载（0x34）、传输数据（0x36）、退出传输（0x37）、ECU 复位（0x11）、Bootloader 相关 |
| **安全访问** | 请求 Seed（少量）、对**已还原**的算法提交正确 Key | 在线暴力猜 Key、连续错误触发防暴力计数或锁死 |
| **动力域** | — | 对动力、制动、转向、气囊相关 ECU 主动发任何写类报文 |

> 测试时车辆保持通电、静止。ECU 一旦出现异常（新增 DTC、功能异常、无法通信）立即停止并上报，不要自行"修回去"。

---

## 工具

- **can-utils**：`candump`、`cansniffer`、`cansend`、`isotpsend`、`isotprecv`、`isotpserver`、`candump -l`（落日志）。
- **Python**：`python-can`、`can-isotp`、`udsoncan`；`caring-caribou`（发现诊断 ID 与服务）。
- **DoIP**（ISO 13400）：`doipclient`——UDP 13400 车辆发现，TCP 13400 传 UDS。
- **硬件**：PCAN-USB（内核驱动 `peak_usb`，接口名 `can0`）、CANalyst-II、SLCAN 串口卡，或车载以太网口 + DoIP。
- **分析**：拿到的 ECU 固件、诊断数据库（ODX/CDD）、诊断软件交给 `rea-reverse`。

---

## 执行路线图

```
Phase 0 接入 → Phase 1 被动监听 → Phase 2 DoIP 发现 → Phase 3 UDS 基线（会话/DID/NRC）
  → Phase 4 取"未授权"证据 → Phase 5 安全访问算法还原 → 汇报
```

### Phase 0 — 接入与环境

```bash
lsusb                                          # PCAN-USB 常见 ID 0c72:xxxx（PEAK System）
sudo modprobe can can_raw can_isotp peak_usb
sudo ip link set can0 up type can bitrate 500000   # 诊断口常见 500 kbit/s
ip -details link show can0
candump can0 -ta | head -50                    # 只听：有周期报文且无 errorstate = 速率正确
```

- 完全没有流量：依次试 `250000`、`125000`、`1000000`；`ip -s link show can0` 看 rx 计数。
- OBD-II 座子只有 CAN_H（pin 6）/ CAN_L（pin 14），需要转接板引到 PCAN；车载以太网走 OBD 的另两对线或车机/网关的调试口。

### Phase 1 — 被动监听与映射

```bash
candump -ta -l can0                            # 日志 candump-<时间>.log，随报告留档
cansniffer can0                                # 看每个 ID 的周期与变化字节
candump can0 | awk '{print $2}' | sort | uniq -c | sort -rn | head -40
candump -ta can0 | grep -iE ' (18DA|7E[0-9A-F]|7DF)'   # 常见诊断请求/响应 ID
```

- 记下：周期报文 ID 与周期、偶发 ID、29 位扩展 ID、上电/开钥匙瞬间的初始化报文。
- 11 位 ID 的 OBD 对常见 `0x7E0–0x7E7` 请求、`0x7E8–0x7EF` 响应、`0x7DF` 功能寻址；很多车企在网关后改用 29 位 ID（`0x18DA<目标><源>`）。
- OBD 口直连的一般只有网关与排放相关 ECU，其余 ECU 靠网关路由或走 DoIP 逻辑寻址。

### Phase 2 — DoIP（车载以太网）

```bash
nmap -Pn -p 13400 --open <车机/网关IP>
python -c "import doipclient; print(doipclient.request_vehicle_identification('<广播地址>'))"
```

- 车辆发现响应里带逻辑地址与 VIN；之后 UDS 请求封装在 DoIP 里，跳过 ISO-TP 步骤。

### Phase 3 — ISO-TP 与 UDS 基线

ISO TP（ISO 15765-2）：单帧 `0x0n`、首帧 `0x1nNN`、连续帧 `0x2n`、流控帧 `0x3n`；一帧 CAN 最多带 7 字节数据。下面以请求 `0x7E0`、响应 `0x7E8` 为例，收发各开一个终端：

```bash
isotprecv -s 7E8 -d 7E0 can0 &                 # 收
isotpsend -s 7E0 -d 7E8 can0 1003              # 扩展会话 → 50 03 …
isotpsend -s 7E0 -d 7E8 can0 3E80              # Tester Present（抑制正响应）
isotpsend -s 7E0 -d 7E8 can0 22F187            # 读 DID → 62 F187 <值>
isotpsend -s 7E0 -d 7E8 can0 19 02 09          # 读 DTC → 59 02 …
```

标准 DID（具体支持情况因 ECU 而异）：`F186` 当前会话、`F187` 零件号、`F188` ECU 序列号、`F18E` 供应商软件版本、`F190` VIN、`F191` 硬件号、`F195` 软件号；厂商自定义 DID 多在 `0x01xx–0x9Fxx`，定义要从诊断数据库或固件里取。枚举 DID 要低速（约 20 次/秒），按 NRC 判断：

| NRC | 含义 | 用法 |
|---|---|---|
| `11`/`12`/`7F` | 服务/子功能不支持（当前会话） | 该 ECU 没有这个服务 |
| `31` | 超出范围 | DID 不存在 |
| `33` | 安全访问被拒 | **DID 存在但受保护**——重点目标 |
| `22` | 条件不满足 | 需要先切会话或车辆状态 |
| `21`/`78` | 忙 / 稍后响应 | 等待，不要连发 |
| `24` | 顺序错误 | 需要先完成上一步 |

### Phase 4 — 取"未授权"证据（务必最先做）

在尝试任何解锁之前，先把受保护状态录下来，后面才能证明"原本是锁着的"：

```bash
isotpsend -s 7E0 -d 7E8 can0 22 <受保护DID>     # → 7F 22 33
isotpsend -s 7E0 -d 7E8 can0 2701               # 请求 Seed → 67 01 <seed>
```

保存这几帧的 `candump` 原始日志（带时间戳）。顺带观察：每次 `27 01` 的 Seed 是否恒定或可预测（恒定 Seed 意味着之前捕获的 Key 可以重放）。

### Phase 5 — 安全访问算法还原（核心价值）

1. **拿样本**：ECU 固件（OTA 包、车机/T-Box 里的升级包）、厂商诊断/工程软件（PC 端或 APP）、ODX/CDD 诊断数据。交给 `rea-reverse`。
2. **定位处理函数**：搜 UDS 服务分发表（`0x27`）、NRC `0x35`/`0x36` 的引用；Seed 通常来自定时器或随机寄存器（LFSR、CRC 变体）。
3. **识别 Key 算法**：常见是"256 字节查表 + 异或 + 循环移位"、CRC 变体、以固件内固定密钥做 AES 或自定义 Feistel。特征是 4 字节入、4 字节出，附近有常量表。
4. **复现**：写脚本对**新** Seed 算 Key → `27 02 <key>` → `67 02` 正响应。只提交算出来的那一个 Key，错了不要连试（`0x36` 超次数、`0x37` 需等待）。
5. **证明影响**：解锁后读取受保护 DID 或执行需要安全访问的**只读**服务，把前后对比记下来。

常见设计缺陷：Seed 恒定/可预测；Key 与 Seed 无关（固定 Key）；算法与密钥硬编码在诊断软件里；解锁状态不随会话或点火周期复位。`0x29`（Authentication，基于证书的挑战应答）的缺陷多在证书校验（不验签名/过期、挑战固定）。

---

## 交付

- 每个确认问题 `report_finding`：未授权可读的敏感 DID、安全访问算法还原（附伪代码、脚本、固件偏移）、Seed 可重放、本应受保护却未校验安全访问的服务。
- `insert_components` 写入 ECU/网关：`type=other`，`component_name` 用 ECU 名或逻辑地址，`version` 用读到的软件版本号。
- 证据：`candump` 日志、请求与响应原始字节、脚本、固件偏移与伪代码。从车辆读到的个人或隐私数据**不保留正文**，只记字段名与事实。
