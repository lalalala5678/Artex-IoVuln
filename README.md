<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/logo-dark.png">
  <img src="images/logo-light.png" alt="Artex-IoVuln" width="560">
</picture>

**面向物联网与车联网的 LLM 多 Agent 漏洞挖掘与固件审计平台**

[![License](https://img.shields.io/badge/License-AGPL--3.0-b7f542?labelColor=151b24)](LICENSE)
![Go](https://img.shields.io/badge/Go-1.26%2B-e9eef5?labelColor=151b24)
![PostgreSQL](https://img.shields.io/badge/PostgreSQL-16-e9eef5?labelColor=151b24)

[功能](#功能) · [界面预览](#界面预览) · [安装](#安装) · [配置](#配置) · [更新与升级](#更新与升级) · [系统技术架构](#系统技术架构) · [许可与免责声明](#许可与免责声明)

</div>

Artex-IoVuln 把一次物联网漏洞挖掘的完整流程放进同一个控制台：**上传固件或登记目标设备 → 解包、梳理组件 → 二进制逆向 → Agent 自主发现并验证漏洞 → 复测、录屏、归档报告**。它面向车联网（车机、T-Box、TSP / APP 接口）和路由器、摄像头、网关、工控等 IoT 设备的固件与联网服务。大模型驱动的多 Agent 在「探索图 + 组件库」上自主推进，人随时可以在环路里介入。

## 功能

- **固件与组件**：上传固件、解包（binwalk / unsquashfs / jffs2 / ubifs），把固件里一个个可指认的组件（httpd、busybox、upnpd、MQTT 服务……）登记进组件库；按固件内容记录厂商与版本；按组件跟踪测试覆盖度，生成组件覆盖图。
- **二进制逆向**：在任务内发起 IDA 9 无头反编译，直接在网页里读函数列表和伪代码；[REA](https://github.com/morluto/rea) 静态逆向经 MCP 接入——ELF / PE 结构与加固、字符串、符号、设备树、内核模块、两份固件或两个二进制的差异。
- **自主挖掘**：planner 在探索图上派意图，worker 领一条意图用真实工具执行，把组件、事实、漏洞写回两图；worker 之间可以检索彼此的执行过程，planner 持有跨轮共享的攻击链待办。
- **验证与复现**：PoC 生成与复现录屏；复测 Agent 给出「已修复 / 仍可复现 / 无法确认」；漏洞案例归并；报告与任务归档。
- **平台能力**：计划任务、拦截规则与审批记录（命令、参数、命中规则与放行理由都可展开查看）、任务文件浏览、请求重发、一键备份与迁移、MCP 服务端、通知推送。
- **内置技能**：`firmware-extract`（固件解包）、`iot-protocols`（CoAP / Modbus / BLE / Zigbee / UPnP / mDNS …）、`mqtt-iov`（MQTT 与车联网后端）、`satcom-recon`（卫星通信）、`api-recon`（API 接口收集）、`rea-reverse`（REA 静态逆向）、`playwright-cli`（浏览器自动化）、`artex-auth-rce`（识别被植入后门的 ARTEX 实例）。都挂在 [skills/](skills/) 下，可以自己增删。

后端是 Go 单体服务（Next.js 前端静态导出后内嵌，单二进制部署），数据存 PostgreSQL；Agent 能力由 [`norma`](https://github.com/Autumn-27/norma) SDK 提供。界面语言：任务、审批、设置、计划任务等页面支持中英切换，组件库、复测与录屏、反编译、固件厂商与版本等页面目前是中文。

## 界面预览

> 截图取自前端内置的演示数据集（`NEXT_PUBLIC_MOCK=1`），只用来展示界面，不是真实目标的测试结果。

![仪表盘](screenshots/dashboard.png)

| **执行过程** — 会话列表与每一步工具调用 | **探索链路** — 起点、目标、意图、事实、漏洞连成的血缘图 |
|:---:|:---:|
| <img src="screenshots/sessions.png" alt="执行过程"> | <img src="screenshots/graph.png" alt="探索链路"> |
| **发现** — 按严重程度列出漏洞及其状态 | **复测** — 历次结论、修复版本与证据 |
| <img src="screenshots/findings.png" alt="发现"> | <img src="screenshots/retest.png" alt="复测"> |
| **组件覆盖图** — 组件类型 → 组件两层，已测高亮 | **组件库** — 组件版本、二进制、固件、厂商，支持 DSL 查询 |
| <img src="screenshots/coverage.png" alt="组件覆盖图"> | <img src="screenshots/components.png" alt="组件库"> |
| **人在环路对话** — 向 Agent 提问、注入 hint | **任务情报** — 挂在组件上的凭据与情报条目 |
| <img src="screenshots/chat.png" alt="人在环路对话"> | <img src="screenshots/intelligence.png" alt="任务情报"> |
| **审批记录** — 命令、参数、命中规则与放行理由 | **Agent 管理** — 提示词、LLM、工具与运行预算 |
| <img src="screenshots/approvals.png" alt="审批记录"> | <img src="screenshots/agents.png" alt="Agent"> |
| **任务流量** — 录制的请求与响应，可关联为漏洞证据 | **系统配置** — 更新、备份与迁移、访问验证等开关 |
| <img src="screenshots/traffic.png" alt="任务流量"> | <img src="screenshots/settings.png" alt="系统配置"> |

## 安装

> 依赖 **PostgreSQL**；探索需要配置 **LLM**（`ANTHROPIC_API_KEY`、`OPENAI_API_KEY` 或 `GEMINI_API_KEY`，也可以在界面里配）。从源码安装需要 Go 1.26+ 与 Node.js / npm；录屏、解包和 REA 的系统依赖见[本地运行与测试](#本地运行与测试)。想用 Docker 见 [Docker 部署](#docker-部署)。

### 方式一：一键安装脚本（推荐）

```bash
git clone https://github.com/lalalala5678/Artex-IoVuln.git
cd Artex-IoVuln
./install.sh
```

脚本会引导你填写 PostgreSQL 连接 → 生成 `config.json` → 用 `go` 编译内嵌前端的单二进制 → 启动。装好后打开 **http://localhost:8787**（首次进入 `/setup` 设置管理员密码）。

### 方式二：下载预编译二进制（Releases）

> 本仓库目前还没有发布 Release，请先用方式一或方式三。

Release 工作流在推送 `v*` tag 时生成各平台的 zip，解压后得到 `artex` + `start.sh`（Windows 为 `start.bat`）+ `skills/` + `config.example.json`：

```bash
cp config.example.json config.json   # 填好 database 连接
./start.sh                           # → http://localhost:8787
```

> 请用 `start.sh` / `start.bat` 启动，而不是直接跑 `./artex`。它是个守护脚本：程序退出后按退出码决定是否重新拉起，换装更新也要靠它完成。后台常驻：`nohup ./start.sh >artex.log 2>&1 &`。

### 方式三：从源码编译单二进制

```bash
# 1) 前端静态导出
cd web && npm ci && npm run build:static && cd ..
# 2) 拷进内嵌目录（先删旧的，否则 dist 已存在时会嵌套成 dist/out）
mkdir -p server/webui && rm -rf server/webui/dist && cp -r web/out server/webui/dist
# 3) 编译（-tags embedui 才内嵌前端）
CGO_ENABLED=0 go build -tags embedui -o artex ./cmd/artex
./start.sh
```

### 方式四：构建跨平台 Release 压缩包

`build.sh` 会先构建并嵌入前端，再用 Go linker 去掉调试信息，并把发布文件压成 zip。默认生成 Linux amd64/arm64、macOS amd64/arm64 和 Windows amd64：

```bash
./build.sh --release
# 产物：dist/artex-<版本>-<os>-<arch>.zip
# 版本取自 ARTEX_BUILD_VERSION；不设置时用 git describe（仓库没有 tag 时是提交哈希）。
# 例如 ARTEX_BUILD_VERSION=v0.3.17 → dist/artex-0.3.17-linux-amd64.zip
```

UPX 自解压二进制可能与部分 Linux 内核、虚拟化环境或安全策略不兼容，因此默认不启用。可用 `ARTEX_TARGETS` 自定义目标；确认目标运行环境兼容时，可显式传入 `--upx` 进一步缩小二进制：

```bash
ARTEX_TARGETS=linux/amd64,windows/amd64 ./build.sh --release
./build.sh --target linux/amd64 --upx
```

## Docker 部署

镜像里不编译：`Dockerfile` 只装运行环境，再放进**预编译好的二进制**，位置固定是构建上下文里的 `dist/<arch>/artex`。本仓库不发布 Docker Hub 镜像，`docker-compose.yml` 默认的 `artex-iovuln:latest` 需要自己构建。在仓库根目录执行（Linux amd64；arm64 机器把两处 `amd64` 换成 `arm64`）：

```bash
# 1) 前端静态导出，拷进内嵌目录
cd web && npm ci && npm run build:static && cd ..
mkdir -p server/webui && rm -rf server/webui/dist && cp -r web/out server/webui/dist
# 2) 编译二进制到 Dockerfile 期望的位置
CGO_ENABLED=0 GOARCH=amd64 go build -tags embedui -o dist/amd64/artex ./cmd/artex
# 3) 构建镜像（需要 BuildKit：Docker 23+ 默认开启；Docker 20.10 在命令前加 DOCKER_BUILDKIT=1）
docker build -t artex-iovuln:latest .
# 4) 启动：先在 .env 里至少改掉 POSTGRES_PASSWORD
cp .env.example .env
docker compose up -d
# → http://localhost:8787
```

- 数据库是 compose 里的 `postgres:16`（数据卷 `pgdata`）；`./data` 与 `./skills` 从仓库根目录绑定挂载进容器，改 skill 不用重建镜像。
- 端口：`8787`（前端 + API，默认对宿主机的所有地址开放）、`8788`（流量录制代理，只绑定 `127.0.0.1`）。
- `.env`：`ARTEX_IMAGE` / `ARTEX_TAG` 默认 `artex-iovuln` / `latest`；`POSTGRES_*` 给数据库；`ANTHROPIC_API_KEY` / `OPENAI_API_KEY` / `GEMINI_API_KEY`、`ARTEX_LLM_*`、`ARTEX_HTTP_USER_AGENT` 会传进容器，留空则到界面里配。
- 忘记登录密码：`./reset-password.sh -m docker`（在 postgres 容器里执行重置）。
- **镜像里有**：常用工具（ripgrep / curl / vim / nmap …）、Node 24、Playwright MCP + Chromium、录屏依赖（`Xvfb`、`tmux`、`xterm`、`ffmpeg`、`x11-utils`）、固件解包（`binwalk`、`unsquashfs`）、二进制检视（`binutils` 的 `strings` / `readelf` / `objdump`，以及 `file`）、`procps`，以及 REA 6.9.0（见 [REA 逆向工具](#rea-逆向工具)）。
- **镜像里没有**：`google-chrome`——PoC 复现录屏的 `terminal` 模式可用，`chrome` 模式会报「缺少依赖 google-chrome，无法录制」。反编译引擎（Ghidra / IDA 等）同样要自己装。

## 配置

**数据库**（`config.json`，或用环境变量 `ARTEX_PG_DSN` 覆盖）：

```json
{
  "database": {
    "host": "127.0.0.1", "port": 5432,
    "user": "artex", "password": "yourpass",
    "dbname": "artex", "sslmode": "disable"
  }
}
```

**LLM**：`export ANTHROPIC_API_KEY=sk-...`（或 `OPENAI_API_KEY`、`GEMINI_API_KEY`），也可在界面的「LLM」页填写。
可选：`ARTEX_LLM_PROVIDER` / `ARTEX_LLM_MODEL` / `ARTEX_LLM_BASE_URL` / `ARTEX_LLM_PROXY`。

**并发**：全局 work agent 数在「系统设置」里配置（默认 3）；每个任务还能在任务详情里单独设 Worker 数（0 = 跟随全局，1–50），运行中修改不会打断正在执行的意图。

**出站 User-Agent**：内置 WebFetch 等出站 HTTP 请求默认从一组桌面浏览器 UA 里随机选取；`ARTEX_HTTP_USER_AGENT` 可固定为指定值。排查范围见 [HTTP_USER_AGENT.md](HTTP_USER_AGENT.md)。

**访问验证与 MCP 服务端**：可选的 HTTP Basic Auth 在「系统配置」里开启，网页、静态资源和 API 都受保护；供外部智能体编排任务的 `/mcp` 端点不走 Basic Auth，只认访问令牌，同样在「系统配置」里开启。

**常用参数**：`./start.sh -addr :8787 -proxy :8788`（`-addr` 前端 + API，`-proxy` 流量录制代理）。启动脚本会把参数原样透传给 `artex`。

### 反向代理部署（HTTPS / 只开放 443）

前端和 API / SSE 都由同一个后端端口（默认 `:8787`）提供，实时活动流默认走**同源**地址，因此**无需配置 `NEXT_PUBLIC_SSE_BASE`**，公网只开放 443、把 8787 留在内网即可。

SSE 是长连接 + 持续推送，反代**必须关闭缓冲**，否则浏览器能连上却收不到事件（表现为活动流一直转圈）。Nginx 示例：

```nginx
server {
    listen 443 ssl;
    server_name your.domain.com;
    # ssl_certificate / ssl_certificate_key ...

    location / {
        proxy_pass http://127.0.0.1:8787;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;

        # SSE 关键项：关缓冲、长超时、HTTP/1.1
        proxy_buffering off;
        proxy_cache off;
        proxy_read_timeout 3600s;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
    }
}
```

> 仅当 SSE 需要走与页面不同的来源（如独立子域）时，才在**构建期**设置 `NEXT_PUBLIC_SSE_BASE`（该变量在 `next build` 时固化进静态包，容器运行时再设无效）。

## 更新与升级

> 升级只换程序、不动数据：`./data`（jwt.key / SQLite 等）、`./skills` 与你的 PostgreSQL 都会保留。**数据库迁移无需手动执行**——`artex` 每次启动会幂等重跑 `schema.sql`（含 `ADD COLUMN` / `CREATE INDEX IF NOT EXISTS`），即「重启即迁移」。升级前仍建议先备份 `./data` 与数据库，或在「系统配置」里下载一份完整备份。

升级有两种方式：本仓库发布正式 Release 之后，可以在页面上**一键更新**；在此之前，或者想自己控制每一步，用**手动升级**。

### 页面一键更新

更新源是本仓库自己的 Releases（`lalalala5678/Artex-IoVuln`）。在**系统配置**页（侧边栏「系统配置」→ `/system/settings`）的**版本与更新**卡片里可以直接检查并安装新版本，无需登录服务器。本仓库发布第一个正式 Release 之前，这里会提示「尚未发布正式版本」，请先用下面的[手动升级](#手动升级)。

点「更新」后：下载当前平台的发布包 → 比对 Release 的 `SHA256SUMS` → 用 `-h` 冒烟测试新二进制 → 暂存为 `artex.new` → 程序退出，由 `start.sh` / `start.bat` 重新拉起并完成换装。页面会自动等到新版本上线后刷新。

- **失败不会留下坏程序**：校验或冒烟不通过就丢弃暂存件、继续跑当前版本；换装后的新版若连续 3 次启动失败，会自动回滚到 `artex.old`（失败的那个留作 `artex.failed` 供排查）。
- **随时可回退**：上一版本保留为 `artex.old`，卡片上有「回滚到上一版本」。注意数据库结构不会回退。
- **更新会中断正在运行的任务**——更新即重启，请在空闲时进行。
- **开发构建不给更新**：版本号是 `dev` 或 `git describe` 带后缀时禁用，避免正式版覆盖掉本地调试的二进制。
- **Docker 部署要留意**：容器内更新只替换程序本身，不更新镜像里的 playwright / nmap 等工具链，而且重建容器后会退回镜像自带的版本；需要连镜像一起升级时用 `docker compose pull`。
- 访问 GitHub 需要代理时，在同一页面配置**全局代理**即可，更新链路会走它。更新只从 GitHub 域名下载并强制 HTTPS。

### 手动升级

- **源码安装**：`./update.sh`。脚本先可选 `git pull` 拉取最新代码，再重建前端静态产物 → 重新编译 `./artex`，完成后重启进程生效。
- **预编译二进制**：到 Releases 下载新版本 zip，停掉旧进程后覆盖 `artex` 与 `skills/`（保留你的 `config.json` 与 `data/`），重启即可。

  ```bash
  cp -r <解压目录>/skills ./ && cp <解压目录>/artex ./
  ./start.sh
  ```

- **自己编译**：

  ```bash
  git pull
  cd web && npm ci && npm run build:static && cd ..
  mkdir -p server/webui && rm -rf server/webui/dist && cp -r web/out server/webui/dist
  CGO_ENABLED=0 go build -tags embedui -o artex ./cmd/artex
  # 重启 ./start.sh
  ```

### 从 RuoJi6/ARTEX 或 ARTEX-IOT 升级到本版本

两个上游的数据库都可以直接用本版本打开，迁移在启动时自动完成（重启即迁移）：

1. **先备份**：`pg_dump` 整库，并留存 `./data` 与 `./skills`。迁移会删除一部分旧数据且不可回退（见下表）。
2. 用本版本的 `artex` 与 `skills/` 替换旧程序，按上面任一方式启动；首次启动会多花几秒做一次性迁移。
3. 启动后到「Agent」页看一眼：内置 Agent 的提示词、内置工具的说明与参数已经一次性对齐到本版本的默认值，提示词的旧版本保留在版本历史里，可随时切回；内置工具的默认绑定只补齐缺少的默认 Agent，不删已有绑定。**升级前改过内置工具说明或参数的，这次对齐会覆盖它们**，需要保留的请先在「工具」页记下。你自己建的 Agent、自定义工具不受影响。

| 数据库来自 | 首次启动发生的变化 |
|---|---|
| RuoJi6/ARTEX | `assets` 表原地改名为 `components`，网络资产专用列被删除，没有组件语义的行（域名 / IP / 子域 / APP / 端点 / 服务）被删除；**指向这些行的锚点（`exploration_anchors`）和任务关联（`task_asset_links`）随之级联删除**——事实 / 意图 / 漏洞节点本身保留，只是不再挂在资产上，漏洞与任务情报里指向这些行的关联也一并移除；`task_asset_links` 改名为 `task_component_links`；任务的 `share_global_assets` 改名为 `share_global_components`，开关状态保留；资产合集（`asset_collections` / `asset_collection_members`）与资产拦截规则表（全局 `asset_intercept_rules`、任务级 `task_intercept_rules`）被删除；内置的「资产梳理」Agent（`asset_mapper`）由「组件梳理」（`component_mapper`）接替。 |
| ARTEX-IOT | 新建 RuoJi6 的表（漏洞案例、任务情报、计划任务、MCP 访问令牌等）；内置的「漏洞审计」Agent（`auditor`）及其工具被移除，重复漏洞改由漏洞案例归并；此前已合并出的漏洞保留为普通漏洞。 |
| 两者 | 内置 Agent 的提示词、内置工具的说明与参数一次性对齐到本版本默认值；内置工具的默认绑定补齐缺少的默认 Agent，不删已有绑定。升级前对内置工具说明或参数的修改会被覆盖。 |
| 保留不动 | 上游留下的旧列（如 `findings.audit_result`、`components.extra`）只放宽约束、不删除数据；RuoJi6 库里已有的 ScopeSentry MCP 条目保持原状（ScopeSentry 资产同步功能已移除）。 |

### 内置更新源

更新源写死在 `selfupdate/github.go` 的 `const Repo`，指向本仓库（`lalalala5678/Artex-IoVuln`）。这里刻意不做成运行时可配项：更新源可配等于给任何能改配置的人一条替换二进制的通道，对一个安全平台来说这个口子不能开。Go module 路径同样沿用上游（`github.com/Autumn-27/artex`），不影响升级。

页面只认更新源仓库的**正式 Release**（非 draft、非 prerelease），附件需要 `artex-<版本>-<os>-<arch>.zip` 与 `SHA256SUMS`。它们由 Release 工作流（`.github/workflows/release.yml`，推送 `v*` tag 或手动指定一个已存在的 tag 触发）生成，同时发布 Docker Hub 镜像；工作流要求先在仓库里配置 Actions 变量 `ARTEX_DOCKER_IMAGE` 和密钥 `DOCKERHUB_USERNAME` / `DOCKERHUB_TOKEN`。流程跑完后 Release 自动转为正式发布，一键更新才能看到它。

更新源仓库为私有时，要给运行 artex 的后端进程设置 `ARTEX_UPDATE_GITHUB_TOKEN`（只需该仓库的 **Contents: read** 权限；令牌只在后端使用，不发送给浏览器，也不要提交到 Git）。公开仓库则无需令牌。

## REA 逆向工具

[REA](https://github.com/morluto/rea)（npm 包 `rea-agents`，MIT 许可）是一套逆向分析的 MCP 服务端。它只读文件、不运行样本：静态读取 ELF / PE 的加固、结构与 note，导入 / 导出 / 字符串 / 符号，Go / Rust / .NET / IL2CPP 的构建元数据，内核模块与设备树；清点并取出固件容器里的文件；比对两份固件（配了引擎后还能比对两个二进制的函数）。接上反编译引擎后，可以查交叉引用、反编译指定函数。

- **已预置什么**：后端预置了名为 `REA` 的 stdio MCP 服务端（命令 `rea mcp`），仓库里带上 skill [`rea-reverse`](skills/rea-reverse/SKILL.md)（`mcps: REA`），默认对内置的 Worker / 渗透测试 / 平台操作（Auto）三个 Agent 可见。Agent 加载这个 skill 时才会连上 REA、解锁它的工具；用法与边界都写在 skill 里。
- **安装**：Docker 镜像已带 REA 6.9.0。其他部署方式需要满足 REA engines 的 Node.js（`^22.23.4 || ^24.22.1 || >=26.12.1`，例如 24.22 及以上的 24.x）和 procps 兼容的 `ps`，然后执行 `npm install -g rea-agents@6.9.0` 并重启 artex，`rea --version` 应输出 `6.9.0`。没装 `rea` 时预置的服务端保持停用，其余功能不受影响。
- **启用反编译引擎**：REA 默认只做不依赖引擎的静态检查。要用字符串 / 符号 / 交叉引用 / 反编译，需自行安装引擎并用环境变量指路——Ghidra `GHIDRA_INSTALL_DIR`（12.x，≥12.1 的解压目录）、IDA `REA_IDA_MCP_CONFIG`（上游 IDA MCP 注册 JSON 的绝对路径）、Kuna `REA_KUNA_COMMAND`（kuna 可执行文件绝对路径）、Hopper `HOPPER_LAUNCHER_PATH`；`REA_ANALYSIS_PROVIDER` 可指定默认引擎，不设则自动选择。这些变量要能被 artex 启动的 `rea mcp` 子进程读到：直接运行时导出再重启 artex；Docker 部署要在 `docker-compose.yml` 的 `artex.environment` 里加上（只写进 `.env` 不会传入容器），镜像里没有引擎，还得自己往镜像里加装；也可以在「系统 → MCP」里把它们写进 REA 服务器的 env。`rea doctor` 能看各引擎的就绪状态。
- **和任务详情「反编译」页签的关系**：那条路走的是 IDA（无头 `idat` + `INP.py`，见 [IDA 无头反编译](#ida-无头反编译)），把一个二进制的函数索引和 `.c` 整体导出到任务目录，适合通读；REA 不依赖 IDA，适合在会话里围绕某个函数追问。两者互不替代。
- **镜像里的限制**：REA 的 `inspect_firmware_regions` / `extract_firmware` 要求另装 Binwalk 3.1.x / Unblob 26.6.x 并用 `REA_BINWALK_COMMAND` / `REA_UNBLOB_COMMAND` 指定，镜像和默认安装都没有；解包请用 `firmware-extract` skill 里的 `binwalk` / `unsquashfs`。

## 固件厂商与版本

固件级的「厂商 / 版本」不挂在任务上，而是按**固件内容 sha256** 存一份权威值（落在 `task_scope` 中 `kind='firmware'` 的那一行）：同一个固件在所有任务里只有一份值，写入时按 sha 全量同步，不会出现“这行有值、那格空”的分叉。

- **两个填写入口**：新建任务抽屉里的「固件厂商 / 固件版本」（此刻还没上传固件、没有 sha，先暂存在任务上，上传后自动绑定）；任务详情「测试范围 · 固件」行的「修改」。
- **人填的可以覆盖**：改完该 sha256 的所有记录一起变，来源标记 `manual`。
- **Agent 只能补空**：已有值不会被覆盖（来源标记 `agent`），避免不同 worker 给同一固件写出多个版本。
- **厂商统一规范化**为首字母大写、其余小写（`TENDA` / `tenda` → `Tenda`）。
- **与组件版本区分**：组件自己的 `version / vendor` 是组件属性（`busybox 1.19.2`、`nginx 1.2.2`、厂商自研 httpd …），与固件版本是两套字段，表格里分别显示为「组件版本」和「固件版本」。

组件库表格：**任务 · 类型 · 组件名 · 组件版本 · 二进制 · 固件 · 固件版本 · 厂商 · 状态**。列宽可拖拽、超出列宽省略（悬停看全），支持按任务筛选，以及 DSL 查询（`component_name=lighttpd`、`status==pending`、`port>=8000`；组件类型用页面上的类型筛选，不写进 DSL）。

## IDA 无头反编译

可选能力，依赖本机的 **IDA 9.0+**（提供无头 `idat`）与仓库根目录的 `INP.py`。IDA 出于版权考虑请自行安装，只要保证 9.0 及以上；INP 插件来源于开源项目 [IDA-NO-MCP](https://github.com/P4nda0s/IDA-NO-MCP)，但本项目的 `INP.py` 有改动，**请使用仓库根目录的这一份**。

把 `INP.py` 放到 IDA 安装目录的 `plugins/` 下，然后在「系统配置 → 反编译」里填写 IDA 安装目录（或设置环境变量 `ARTEX_IDA_DIR`，也可以把 `idat` 加进 `PATH`）。

- **入口**：任务详情「反编译」页签（只列本任务组件）→ 勾选组件 → 建导出任务；侧边栏「反编译」整页可跨任务查看所有导出任务。
- **配置**：系统配置 → 反编译。IDA 安装目录（留空回退 `ARTEX_IDA_DIR`，再回退 PATH 里的 `idat`）、INP 插件路径（默认 `<ida>/plugins/INP.py`）、单任务超时（默认 1800s）、单次勾选组件上限（默认 8）、任务产物配额（默认 2048 MB）。
- **队列**：每个二进制一个 job，唯一键 `(task_id, binary_sha256)`；并发固定 1（IDA 许可限制）；失败 / 取消的 job 可重试；程序退出时会终止正在跑的 `idat` 进程组。
- **产物**：`data/tasks/<任务 id>/decompile/<sha 前 8 位>/`，内含 `index.json`（函数名 / 地址 / callers / callees）与每函数一个 `.c`。
- **浏览**：函数搜索、callers / callees 芯片、双击函数名跳转并可一键跳回；代码面板只按 `index.json` 取地址，不做路径拼接。

## 漏洞复测与复现录屏

**只有复测过的漏洞才会产出复现视频。**

复测不需要重新启动原扫描任务：在漏洞列表每行点「复测」，或在漏洞详情的「漏洞复测」区域点「发起复测」，填写可选的修复版本、测试条件或限制，系统会创建独立的复测 Agent 会话，启动后保留当前页面并显示「复测中」。任务详情的「复测」页签可以分页选择本任务的漏洞、查看历次结论和证据，并手动发起复测。列表的平铺、按任务分组和组件视图都有这个入口。

结论分为「仍可复现」「已修复」「无法确认」，每次的结论、证据和会话链接都保存在漏洞详情中。内置的「漏洞复测」Agent（`retester`）可以在 Agent 管理里配置提示词、LLM、运行预算和工具；默认使用它绑定的 LLM，未绑定则使用全局激活配置。复测会话成功完成且结论为「已修复」时，系统自动把漏洞处置状态改为「已修复」；执行中、失败、停止或其他结论保留原状态，原始证据和报告始终保留。同一漏洞正在复测时复用已有会话，停止、失败或服务重启后可以重新发起。

复测历史通过漏洞详情和会话查看，暂未纳入漏洞报告导出或任务归档包，也未自动关联流量包。演示模式只生成明确标注的模拟记录，不请求真实目标。

## 开发

### 本地运行与测试

```bash
./dev.sh    # 后端(:8787) + 流量代理(:8788) + 前端 next dev(默认 :3000) → http://localhost:3000
```

- 工具链：Go 1.26+（`go.mod` 声明 `go 1.26.10`）与 Node.js / npm。
- 系统依赖（Docker 之外要自己装）：录屏需要 `xvfb tmux xterm ffmpeg x11-utils`，固件解包需要 `binwalk squashfs-tools`——Debian / Ubuntu 下 `sudo apt-get install -y xvfb tmux xterm ffmpeg x11-utils binwalk squashfs-tools`；录 `chrome` 应用另需 `google-chrome`。
- REA（可选）：满足 `^22.23.4 || ^24.22.1 || >=26.12.1` 的 Node.js（例如 24.22 及以上的 24.x）与 procps，`npm install -g rea-agents@6.9.0`，见 [REA 逆向工具](#rea-逆向工具)。
- 后端：`go run ./cmd/artex`（不带 `-tags embedui` 则不内嵌前端）
- 前端：`cd web && npm run dev`（`/api` 反代到后端，带热更新）
- 测试：`go test ./...`（**务必指向独立测试库**：`ARTEX_PG_DSN=postgres://…/artex_test`，`db` / `server` 的用例会真写库）。`server` 的测试启动时会清掉环境里的模型凭据变量（`OPENAI_API_KEY` 等），不会调用真实模型；复测录屏的用例需要 `xvfb tmux xterm ffmpeg`，缺依赖时跳过。前端：`cd web && npm run test:i18n`。
- 反编译：先在「系统配置 → 反编译」填 IDA 目录并点「测试」，它会实际解析 `idat` 与 `INP.py`。
- 界面预览（无后端）：`cd web && NEXT_PUBLIC_MOCK=1 npm run dev`，整站使用内置的演示数据集。
- 图标与 logo：全部由 `python3 web/scripts/generate-brand-assets.py` 从矢量源生成，不依赖任何现成图片；改图形或配色后重跑即可。

### 更多文档

- [CHANGELOG.md](CHANGELOG.md) — 更新日志
- [docs/merge-notes.md](docs/merge-notes.md) — 两个上游各带来了什么、合并时的取舍
- [docs/漏洞流量证据.md](docs/漏洞流量证据.md) — 漏洞如何关联录制的流量作为证据
- [FINDING-EXPORT-设计.md](FINDING-EXPORT-设计.md) — 单条漏洞产物导出的设计
- [HTTP_USER_AGENT.md](HTTP_USER_AGENT.md) — 出站 HTTP 请求标识的排查范围

## 系统技术架构

Artex-IoVuln 是一套 **LLM 多 Agent 驱动的物联网漏洞挖掘系统**：Go 单体后端（内嵌 Next.js 前端）+ PostgreSQL，Agent 能力由 [`norma`](https://github.com/Autumn-27/norma) SDK 提供（`agentcore` / `tool` / `permission` / `harness` / `memory` / `transcript`）。核心是**双图架构**，以及围绕它的自主性机制：**worker 间过程级信息交换**、**planner 多轮共享 todolist 稳定攻击链路**，再加上一个**编排层**（planner 心跳、可热更新的 Worker 池、任务级 LLM 配置链等）。

### 总体分层

```mermaid
flowchart TB
  subgraph FE["前端 Next.js（go:embed 内嵌单二进制）"]
    UI["仪表盘 · 任务 · 计划任务 · 组件 · 覆盖图 · 流量 · 工作空间 · 系统配置"]
  end
  subgraph SRV["server（Go net/http）"]
    API["REST /api/*　JWT 鉴权 · 可选 Basic Auth · SSE　/mcp 服务端"]
    ENG["engine 调度循环　planner 心跳 · Worker 池（热更新）"]
    MGR["Manager　任务/引擎/store 生命周期"]
  end
  subgraph AG["agent（norma SDK）"]
    GO["goals　目标分解 + 提取操作约束"]
    PL["planner　规划者（唯一意图生成者）"]
    WK["worker　执行者 ×N"]
    MA["mainagent　人在环路"]
    RP["reporter / retester　报告与复测"]
  end
  subgraph DB["PostgreSQL"]
    AGRAPH["组件库　components / companies / task_scope"]
    EGRAPH["探索图　exploration_nodes / anchors / activity"]
  end
  subgraph SUB["支撑子系统"]
    PROXY["流量记录代理　MITM + CA 留痕"]
    GUARD["guard / intercept　工具审批门"]
    REC["PoC 复现录屏　Xvfb + tmux + ffmpeg"]
    DEC["反编译　idat 无头导出 + 函数索引"]
    EXT["MCP · skills · memory · report"]
    REA["REA　静态逆向（MCP）"]
  end

  UI -->|HTTP| API
  API --> MGR --> ENG
  ENG --> PL
  ENG --> WK
  API --> MA
  API --> GO
  API --> RP
  PL --> DB
  WK --> DB
  MA --> DB
  GO --> DB
  WK -->|"Bash / HTTP 全程留痕"| PROXY
  WK --> GUARD
  RP --> REC
  API --> DEC
  DEC --> DB
  WK -.-> EXT
  PL -.-> EXT
  MA -.-> EXT
  WK -.-> REA
```

| 层 | 职责 |
| --- | --- |
| **前端** | Next.js 静态导出，`go:embed` 内嵌进单二进制；可视化任务 / 计划任务 / 组件 / 探索链路 / 覆盖图，人在环路对话；任务、审批、设置等页面支持中英切换，组件库、复测、反编译等页面为中文 |
| **server** | `net/http` 路由 + JWT 鉴权 + SSE，可选的 HTTP Basic Auth 与 `/mcp` 服务端；`Manager` 托管任务、引擎、DB store 的生命周期 |
| **engine** | 每任务一个 `plannerLoop` + N 个 worker goroutine；意图领取、超时 / 暂停 / drain；planner 心跳、任务级 Worker 数热更新、无成果止损 |
| **agent** | goals / planner / worker / mainagent / reporter / retester，`ToolSet` 把双图暴露成 LLM 工具 |
| **db** | 双图的 Postgres 落地（pgx）；schema 随 `go:embed` 每次启动幂等建表 |
| **支撑** | 记录型 MITM 代理、审批门、PoC 复现录屏、MCP / 技能 / 记忆 / 报告、`idat` 无头反编译（job 队列 + `index.json` 索引）、REA 静态逆向（MCP） |

### 双图架构：探索图 + 组件库

系统把「**测什么**」和「**想到哪了**」拆成两份相互独立、又通过锚点相连的数据：

- **组件库（components）**：跨任务同一份的组件清单（同一固件里的同一组件只有一行）。一行 = 固件里的一个可指认组件（`type / component_name / version / vendor / binary_path / config_path / started_by / port / status`），按 `(firmware_sha256, type, component_name, version)` 去重；`status` 就是挖掘进度（`pending / running / completed / ignored`）。默认每个任务只看到自己和直接来源任务的组件，任务上打开「共享全局组件」后才看到全库。
- **探索图（Exploration Graph，每任务独立）**：一次任务的“思考与推进”过程。节点为 `goal（目标）/ intent（意图）/ fact（事实）/ finding（漏洞）/ hint（提示）`，靠 `spawns / derived_from / yields / proves` 等边连成**血缘链**，回答“哪个方向派生自哪些事实、产出了什么”。
- **固件元信息**：`task_scope` 里 `kind='firmware'` 的那一行不仅有文件名、`sha256` 和解包路径 `extract_path`，还存**固件级的 `vendor / version`**——按 sha 全局唯一，人工可覆盖、Agent 只补空（详见上文「固件厂商与版本」）。
- **两边靠锚点相连**：`exploration_anchors(node_id, component_id)` 把意图 / 事实 / 漏洞锚定到具体组件上——于是既能从“探索方向”看它打的是哪些组件，也能从“某个组件”反查它在本任务被哪些意图测过、得出过哪些事实。这也支撑了**组件测试覆盖度**与**组件覆盖图**（组件类型 → 组件两层 + 已测高亮）。

```mermaid
flowchart LR
  subgraph EG["探索图（每任务独立 · 推进链）"]
    direction TB
    G["goal 目标"]
    I1["intent 意图 A"]
    F1["fact 事实"]
    I2["intent 意图 B"]
    FD["finding 漏洞"]
    G -->|spawns| I1
    I1 -->|yields| F1
    F1 -->|derived_from| I2
    I2 -->|proves| FD
  end
  subgraph AG["组件库（全局同一份 · 真值库）"]
    direction TB
    C1["web　lighttpd 1.4.35 :80"]
    C2["mqtt　mosquitto :1883"]
    C3["ssh　dropbear :22"]
  end
  I1 -. anchor .-> C1
  F1 -. anchor .-> C2
  I2 -. anchor .-> C2
  FD -. anchor .-> C3
```

> 分工：**planner** 读探索图态势、判目标、只在有未覆盖的新方向时派**意图**进 frontier；**worker** 领**一条意图**、用真实工具执行、把新组件 / 事实 / 漏洞写回两图后即停。组件库是跨任务共用的真值，探索图是每任务的推进链。

### 引擎与意图生命周期（一次探索的闭环）

引擎是**事件驱动**的闭环：图一变就唤醒 planner（任务上还配了心跳间隔，长时间没有图变更时也会定时唤醒），planner 派意图，worker 领意图执行并写回，写回又触发下一轮——直到目标被证明（`prove_goal`）。

```mermaid
sequenceDiagram
  autonumber
  participant EV as 图变更 debounce
  participant P as planner
  participant FR as frontier 意图队列
  participant W as worker
  participant PX as 记录代理
  participant DB as 双图 + activity

  EV-->>P: 唤醒
  P->>DB: 读态势(graph_overview 预取 + coverage/scope)
  P->>FR: 派 0..N 个意图(带 component_ids)
  Note over P,FR: 大多数唤醒派 0 个——无新方向即结束
  W->>FR: claimNext 领一条意图
  W->>DB: 取意图 component_ids 的组件信息作为初始信息
  W->>PX: 真实工具执行(Kali / Bash / HTTP)
  PX-->>W: 响应(全程留痕 + CA 验证)
  W->>DB: 写回 fact / component / finding + 每步 activity
  DB-->>EV: 图变更
  EV-->>P: 再次唤醒(闭环)
```

### worker 间的过程级信息交换

一次深入的探索里，很多有价值的观察（某个报错、某段响应、某个隐藏参数）出现在一个 worker 的**执行过程**中，却未必被写成正式 fact。为避免重复劳动、让链路上的 worker 能站在彼此的肩膀上，worker 具备**跨 work 检索过程**的能力：

- `search_all_worker_traces(q)`：在**本任务其他 work 的执行过程**里按关键字检索（自动排除自己这条意图的步骤），命中项带 `intent_id`；
- `list_worker_traces` / `get_worker_trace(intent_id, step_ids=[…])`：先看有哪些 work 跑过，再取某个 work 具体几步的完整内容做细节交换。

这样即便探索图上还没有对应的 fact，后续 worker 也能复用他人过程中的观察——**信息在 worker 之间以“执行过程”为粒度流动**，而边界不变（每个 worker 仍只做自己领到的那条意图）。

```mermaid
flowchart LR
  WA["worker A（意图 #12）"] -->|"每步 activity"| ACT[("探索图 · activity 过程库")]
  WB["worker B（意图 #34）"] -->|"每步 activity"| ACT
  WC["worker C（意图 #56）"] ==>|"1) search_all_worker_traces(q)"| ACT
  ACT ==>|"2) 命中 A/B 的步骤（排除自己）"| WC
  WC ==>|"3) get_worker_trace(id, step_ids)"| ACT
  ACT ==>|"4) 返回完整过程内容"| WC
```

### planner 多轮共享 todolist → 稳定的攻击链路

真实攻击链往往是**有前后依赖的多步序列**（如：发现注入点 → 拿到凭据 → 横向 → 提权），一次性把这些并行派下去只会乱套。planner 因此持有一份**按任务保留、跨唤醒共享的规划待办（todolist）**：

- planner 是事件驱动的——图一变就被唤醒，但**每次唤醒是全新会话**；共享的 todolist 让它把一条串行利用链**记录一次**、然后在后续多轮里**按依赖逐步派意图**，而不是把整条链在一轮里全部前置展开；
- 每轮只对「前置步骤已完成、其依赖的 fact 已存在」的下一步派意图，并随进展更新清单（把已被 fact 满足的步骤标完成）。

```mermaid
flowchart TB
  subgraph TODO["共享 todolist（按任务保留 · 跨唤醒常驻）"]
    direction LR
    T1["1 注入点　[已完成]"]
    T2["2 取凭据　[进行中]"]
    T3["3 横向　[待前置]"]
    T4["4 提权　[待前置]"]
    T1 -.前置满足.-> T2 -.-> T3 -.-> T4
  end
  R1["第 1 轮唤醒　派意图①"] --> T1
  R2["第 2 轮（①产出 fact）　派意图②"] --> T2
  R3["第 3 轮（②产出 fact）　派意图③"] --> T3
```

于是攻击链在“事件驱动 + 无状态会话”的环境下依然**稳定推进、不重复、不错序**——这是 Artex-IoVuln 能自主走完多步利用链的关键。

### 编排层

这一层不改变双图和意图模型，负责让长时间运行的编排更稳、更可控：

- **planner 心跳**：每个任务有可配的心跳间隔（下限与默认都是 10 分钟），没有图变更时也会定时唤醒 planner，避免任务停在没有新事件的中间态。
- **Worker 池与热更新**：任务设了自己的 Worker 数（1–50）就按该数起 Worker 槽位，否则跟随全局的 Worker 池配置；运行中修改并发数或 Worker 池，空闲 Worker 立即切换或退出，正在执行的 Worker 做完当前意图再切换。
- **任务级 LLM 配置链**：每个任务一条有序的 LLM 配置，识别到供应商额度不足时自动切到下一条，全链耗尽会在任务详情提示；可在运行中调整顺序或手动切换。
- **意图级控制与重跑**：运行中的单条意图可暂停、恢复、取消，没跑成功的（blocked / exhausted / stopped）意图可单条或批量重跑；取消会在 Worker 停止写入后事务性清理该意图及其直接产出。
- **冷节点压缩**：探索图里较早的“冷”节点折叠成摘要（digest）放进态势总览，需要时再逐层展开，控制 planner 读图的开销。
- **操作约束**：goals 在拆目标前先从任务描述里抽出“可以做什么、不可以做什么”，用 `set_constraints` 登记，后续规划与执行都受它约束。
- **来源任务继承**：新建任务可关联来源任务，只读继承其事实、漏洞、已完成意图、组件范围与任务上下文；规划时同样能读到这些来源。
- **Reporter / Retester Agent**：Reporter 负责独立报告与同一漏洞的归并；Retester 负责手动漏洞复测并驱动 PoC 复现录屏。

## 项目由来

Artex-IoVuln 由 [RuoJi6/ARTEX](https://github.com/RuoJi6/ARTEX) v0.3.31（自主渗透测试主线）与 [buobo/ARTEX-IOT](https://github.com/buobo/ARTEX-IOT)（固件审计分支）合并而成：固件审计、组件模型和这条线的二开思路来自 ARTEX-IOT（作者的介绍：[ARTEX-IOT 二开介绍](http://blogbo.cn/index.php/2026/11/13/artex-iot二开介绍/)），编排与平台能力来自 RuoJi6/ARTEX。合并时**用组件模块全面取代了网络资产模块**，重心从公网资产测绘转到物联网设备的固件与组件；两边各带来了什么、还有哪些取舍，见[合并说明](docs/merge-notes.md)。

## 致谢与参考

本项目站在下列项目之上，一并致谢：

- [RuoJi6/ARTEX](https://github.com/RuoJi6/ARTEX)——自主渗透测试主线；本仓库并入其 v0.3.31 的编排与平台能力，审批详情的展示结构参考其 [AegisHook](https://github.com/RuoJi6/AegisHook)。RuoJi6/ARTEX 由 [ChainReactors](https://www.chainreactors.ai) 维护，其 README 另致谢米斯特安全团队、洺熙、wowo。
- [buobo/ARTEX-IOT](https://github.com/buobo/ARTEX-IOT)——固件审计分支；本仓库的组件模型与固件审计能力来自这里。
- [ARTEX-God](https://github.com/Xiao1an/ARTEX-God)——ARTEX-IOT 的上游。
- ARTEX 原作者 [Autumn-27](https://github.com/Autumn-27)——原仓库 `Autumn-27/ARTEX` 目前公开访问不到，Go module 路径 `github.com/Autumn-27/artex` 与提交历史仍沿用；Agent 能力由其 [`norma`](https://github.com/Autumn-27/norma) SDK 提供。
- [Cairn](https://github.com/oritera/Cairn)——探索图（事实 / 意图）架构的来源。
- [IDA-NO-MCP](https://github.com/P4nda0s/IDA-NO-MCP)——`INP.py` 的来源（本仓库的 `INP.py` 有改动）。
- [REA](https://github.com/morluto/rea)——逆向分析 MCP 服务端（npm 包 `rea-agents`，MIT 许可）。
- [Geist](https://github.com/vercel/geist-font)——界面与字标使用的字体（SIL Open Font License 1.1）。

## 许可与免责声明

### 开源协议

本项目采用 **GNU Affero General Public License v3.0（AGPL-3.0）** 授权，完整条款见仓库根目录的 [LICENSE](LICENSE) 文件。

这意味着任何人都可以自由使用、修改和分发本项目，但**衍生作品必须同样以 AGPL-3.0 开源**；特别地，**若你修改本项目并通过网络（如部署为在线服务）向用户提供，也必须向这些用户公开对应的完整源码**。

> ⚠️ **重要提示**：开源协议本身不限制软件的使用用途。以下的「使用限制」与「免责声明」是作者对使用者的额外约定与郑重声明，请务必遵守。

**Artex-IoVuln 仅供个人学习、代码研究与本地技术验证使用，不得用于对任何线上系统或网站发起实际测试。**

### 允许使用范围

- 仅可用于**阅读、学习与研究本项目源码**，以及在**本地隔离环境**中进行技术原理验证；
- 适用于个人学习、学术研究、代码审阅等非攻击性用途。

### 禁止事项

- **严禁使用本工具对任何网站、线上服务或联网系统发起扫描、探测、利用或攻击**（无论是否获得授权、是否为自有资产）；
- 严禁将本工具用于任何实际的渗透测试、攻防对抗或生产环境；
- 严禁将本工具用于非法入侵、数据窃取、勒索、拒绝服务或任何破坏性、犯罪性活动；
- 严禁利用本工具从事违反所在国家/地区法律法规的行为。

### 合规责任

使用者须自行遵守所在国家/地区关于网络安全、数据保护与计算机犯罪的全部法律法规（在中国大陆包括但不限于《网络安全法》《数据安全法》《个人信息保护法》及相关司法解释）。**因使用本工具产生的一切法律责任与后果，均由使用者自行承担。**

### 免责声明

本项目按“现状（AS IS）”提供，不附带任何明示或默示的担保。作者及贡献者不对使用本工具（无论使用方式是否得当）所导致的任何直接或间接损失、数据丢失、系统损坏或法律纠纷承担责任。**下载、安装或使用本项目，即表示你已阅读、理解并同意上述全部条款。**
