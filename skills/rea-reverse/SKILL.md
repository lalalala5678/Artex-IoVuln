---
name: rea-reverse
description: "需要静态分析固件组件的二进制或固件容器时调用——加固检查（PIE/NX/RELRO/栈保护）、ELF/PE 结构与 note、导入/导出/符号/字符串、Go/Rust/.NET/IL2CPP 构建元数据、内核模块与设备树、固件容器清点与取文件、两份固件或两个二进制的差异；配置了反编译引擎（Ghidra/IDA/Kuna/Hopper）后再反编译关键函数。全程静态，不运行样本。"
mcps: REA
---

# REA 静态逆向分析

MCP 服务端 `REA` 是 npm 包 `rea-agents`（6.9.0，由本产品以 `rea mcp` 启动）。它只读文件，返回带 `evidence_id` 的证据和 `limitations` / `unknowns`，**不执行样本**。解包后的 ELF / SO / PE / 内核模块 / 设备树要判断“是什么、怎么编的、防护有没有被削弱、关键逻辑在哪”时走这里；解包本身仍按 `firmware-extract`。

## 边界

- 只做静态分析：不调用会启动、附加或观测样本运行的工具（`instrument_with_frida`、`start_frida_session`、`gdb_console`、`rizin_debug_command`、`capture_process_scenario`、`observe_native_calls`、`capture_browser_scenario`），也不要用 Bash 直接或经 qemu-user 运行样本。
- 路径是 artex 进程所在环境的绝对路径（Docker 部署即容器内路径）；`extract_artifact` 的 `output_root` 必须是尚不存在的绝对目录。
- 只写工具输出里真实看到的结论；`limitations` 与 `unknowns` 随结论带回，`confidence` 如实标 `observed` / `inferred`。

## 三类工具

- **自带解析器，直接传 `path`**（不依赖引擎）：`inspect_binary_hardening`、`inspect_elf_notes`、`inspect_elf_unwind_ranges`、`inspect_native_initializers`、`inspect_native_exports`、`inspect_pe_imports`、`inspect_pe_certificates`、`inspect_pe_load_config`、`inspect_pe_resources`、`inspect_go_binary`、`inspect_rust_binary`、`inspect_managed_artifact`、`inspect_managed_members`、`inspect_il2cpp_metadata`、`inspect_kernel_module`、`inspect_kernel_build_config`、`inspect_devicetree`、`inspect_byte_entropy`、`audit_release_exposure`。
- **容器类，作用于 `open_binary` 绑定的当前目标**（不依赖引擎）：`inspect_artifact`、`extract_artifact`；比较两次清点结果的 `compare_artifacts`。
- **引擎类，作用于当前目标**（没配引擎返回 `provider_unavailable`）：`list_strings`、`search_strings`、`list_names`、`list_procedures`、`search_procedures`、`xrefs`、`trace_feature`、`analyze_function`、`procedure_pseudo_code`、`read_function_instructions`、`procedure_callers`、`procedure_callees`、`trace_native_values`、`batch_decompile`、`decompile_all`。

## 目标 → REA 命令（= MCP 工具名）

| 目标 | REA 命令 |
|---|---|
| 固件容器 / 升级包里有什么、取出文件 | `open_binary` → `inspect_artifact`（大容器用 `detail: "summary"`）→ `extract_artifact` |
| 加固：PIE / NX / RELRO / 栈保护 / 控制流标志 / 是否 strip | `inspect_binary_hardening` |
| ELF note（build-id、ABI tag、Android NDK 版本）、init/fini、unwind 函数范围 | `inspect_elf_notes`、`inspect_native_initializers`、`inspect_elf_unwind_ranges` |
| PE 导入表；PE / ELF 导出表与动态符号 | `inspect_pe_imports`、`inspect_native_exports` |
| 字符串、符号、函数清单（需引擎） | `search_strings`、`list_strings`、`list_names`、`search_procedures` |
| Go / Rust / .NET / IL2CPP 的版本与依赖 | `inspect_go_binary`、`inspect_rust_binary`、`inspect_managed_artifact` + `inspect_managed_members`、`inspect_il2cpp_metadata` |
| 内核模块、内核编译配置、设备树 | `inspect_kernel_module`、`inspect_kernel_build_config`、`inspect_devicetree` |
| 某字符串 / 函数被谁引用（需引擎） | `trace_feature`、`xrefs`、`procedure_callers`、`procedure_callees` |
| 反编译、汇编（需引擎） | `analyze_function`、`procedure_pseudo_code`、`read_function_instructions`；批量用 `batch_decompile`、`decompile_all` |
| 两份固件 / 两个二进制的差异 | 各做一次 `inspect_artifact` → `compare_artifacts`；函数级（需引擎）`match_native_functions`、`compare_functions` |
| 是否加密 / 压缩 | `inspect_byte_entropy`（熵分不清加密与压缩） |

MCP 工具名就是 CLI 子命令名把 `-` 换成 `_`（`rea inspect-binary-hardening` ↔ `inspect_binary_hardening`）；不同名的几个：`rea function` ↔ `analyze_function`、`rea decompile` ↔ `procedure_pseudo_code`、`rea instructions` ↔ `read_function_instructions`、`rea search` ↔ `search_strings` / `search_procedures`、`rea trace` ↔ `trace_feature`。

## 一个组件二进制的典型流程

1. 容器：`open_binary(path=<固件 / 升级包>)` → `inspect_artifact` → 记下要的 `occurrence_id` → `extract_artifact(output_root=…)`。
2. 总览：对目标 ELF / PE 跑 `inspect_binary_hardening`，按需加 `inspect_elf_notes`、`inspect_native_initializers`、`inspect_native_exports`；Go / Rust 程序用 `inspect_go_binary` / `inspect_rust_binary` 拿依赖版本。
3. 定位（需引擎）：`open_binary(path=<ELF>, provider_id=<引擎>)` 后 `search_strings` 找命令、URL、密钥、格式串，`trace_feature` / `xrefs` 找到引用它们的函数。
4. 反编译（需引擎）：只对真正关键的几个函数调 `analyze_function`（先 `detail: "summary"` 看规模），要指令级细节再 `read_function_instructions`；看完 `close_binary`。
5. 写回：新识别的组件用 `insert_components`；加固缺失、硬编码凭据、可疑的命令拼接等观察合并成一两条 `record_fact`（`evidence` 写命令加关键输出，`component_ids` 挂对应组件）；能说清触发条件与影响的再 `report_finding`（`evidence` 给可验证证据）。

## 引擎与证据

- 没配引擎时第 3、4 步做不了，只有自带解析器的静态检查可用。引擎靠环境变量指路：Ghidra `GHIDRA_INSTALL_DIR`（12.x，≥12.1 的解压目录）、IDA `REA_IDA_MCP_CONFIG`（上游 IDA MCP 注册 JSON 的绝对路径）、Kuna `REA_KUNA_COMMAND`（kuna 可执行文件绝对路径）、Hopper `HOPPER_LAUNCHER_PATH`；`REA_ANALYSIS_PROVIDER` 指定默认引擎，不设则自动选择。变量要能被 `rea mcp` 进程读到：写进部署环境，或在「系统 → MCP」里写进 REA 服务器的 env。`provider_unavailable` 的错误体里列着四个引擎各缺什么。
- IDA 另有一条现成的路：任务详情「反编译」页签（无头 `idat` + `INP.py`）把一个二进制的函数索引和 `.c` 整体导出，适合通读；REA 适合围绕某个函数追问。
- 返回里带 `normalized_result.parent_evidence_id` 的，用 `inspect_analysis_view(source={kind:"retained-evidence", evidence_id}, view={kind, collection, offset, limit})` 翻页，不要为看下一页重跑分析；`coverage.exhausted` 为 `false` 说明没翻完。要落盘留证用 `export_evidence_bundle`。
- REA 的 `inspect_firmware_regions` / `extract_firmware` 要另外用 `REA_BINWALK_COMMAND`（Binwalk 3.1.x）、`REA_UNBLOB_COMMAND`（Unblob 26.6.x）指定工具，镜像与默认安装都没有；`inspect_binary_layout` 要 `REA_PWNTOOLS_PYTHON`；`inspect_macho` / `inspect_signature` 只在 macOS 可用。
