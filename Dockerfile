# syntax=docker/dockerfile:1
#
# 运行镜像（不在镜像里编译）：只装常用工具，放入**预编译好的 Linux 单二进制**。
# 二进制由 CI 的 binaries job 交叉编译（纯 Go、无 QEMU），按目标架构放在
# 构建上下文的 dist/<TARGETARCH>/artex。这样多架构构建时 arm64 只需模拟 apt 层，
# 不再模拟 Next/Go 编译，速度快得多。
#
# 本地手动构建镜像时，先自行准备二进制：
#   cd web && npm ci && npm run build:static && cd ..
#   mkdir -p server/webui && rm -rf server/webui/dist && cp -r web/out server/webui/dist
#   CGO_ENABLED=0 GOARCH=amd64 go build -tags embedui -o dist/amd64/artex ./cmd/artex
#   docker build -t artex-iovuln:latest .
# arm64 机器把上面两处 amd64 换成 arm64；完整步骤见 README「Docker 部署」。
FROM python:3.12-slim-bookworm
ARG TARGETARCH
# 常用工具：ripgrep / curl / vim，加一批 recon 常备件（按需增删）。
# Node 从 NodeSource 装 24.x：录屏与 REA 都跑在这个 Node 上，REA（rea-agents）
# 的 engines 要求 ^22.23.4 || ^24.22.1 || >=26.12.1。engines 不满足时 npm 只告警不失败，
# 所以装完显式校验：低于 24.22 直接让构建失败。
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates ripgrep curl wget vim git jq unzip \
      tzdata \
      dnsutils iputils-ping netcat-openbsd inetutils-telnet whois nmap \
    && curl -fsSL https://deb.nodesource.com/setup_24.x | bash - \
    && apt-get install -y --no-install-recommends nodejs \
    && rm -rf /var/lib/apt/lists/* \
    && node -e 'const [major, minor] = process.versions.node.split(".").map(Number); if (major < 24 || (major === 24 && minor < 22)) { console.error("需要 Node >= 24.22（rea-agents 的 engines），当前 " + process.versions.node); process.exit(1); }'
# 录屏（PoC 复现录屏）依赖：录制器会拉起 Xvfb / tmux / xterm / ffmpeg / xwininfo / xdpyinfo
# （x11-utils 提供后两个）。录屏 app 为 chrome 时还需要 google-chrome，镜像刻意不装。
# 固件解包与二进制检视：binwalk / unsquashfs（squashfs-tools）是 firmware-extract skill 的解包工具；
# binutils / file 提供 readelf / strings / objdump / file，解包后看组件二进制要用（基础镜像里没有）。
# procps：REA 在 Linux 上做进程归属检查，需要 procps 兼容的 ps。
RUN apt-get update && apt-get install -y --no-install-recommends \
      xvfb tmux xterm ffmpeg x11-utils \
      binwalk squashfs-tools \
      binutils file \
      procps \
    && rm -rf /var/lib/apt/lists/*
# 预装 Playwright MCP 与 CLI（全局），运行时不再 npx 联网下载。
# @playwright/mcp：browser MCP 直接 `npx @playwright/mcp`（已全局装好，无需 -y/@latest）。
# @playwright/cli：提供 playwright-cli，装完顺带 --help 验证可执行。
# 再装 playwright（提供浏览器管理），装完用 --with-deps 预置 chromium 及其系统依赖，
# 这样容器内 MCP/CLI 首次启动即可用，不再联网下载浏览器。
RUN npm install -g @playwright/mcp@latest @playwright/cli@latest playwright@latest \
    && playwright-cli --help \
    && playwright install --with-deps chromium \
    && rm -rf /var/lib/apt/lists/*
# REA（npm 包 rea-agents，版本固定）：二进制 / 固件容器的静态逆向分析。应用预置了名为 REA
# 的 MCP 服务端，以 `rea mcp` 启动它；用法见 skills/rea-reverse。反编译引擎（Ghidra / IDA /
# Kuna / Hopper）不随镜像分发，需要时自行安装并用环境变量指路（见 README「REA 逆向工具」）。
RUN npm install -g rea-agents@6.9.0 \
    && rea --version
WORKDIR /app
ENV TZ=Asia/Shanghai
# 预编译好的对应架构二进制（dist/amd64/artex 或 dist/arm64/artex）
COPY dist/${TARGETARCH}/artex /app/artex
# 守护启动脚本：进程退出后按退出码决定是否重新拉起，页面一键更新靠它完成换装。
# 它同时负责把 SIGTERM 转发给 artex —— docker stop 只把信号发给 PID 1，
# 不转发的话 artex 收不到、做不了优雅关闭，10 秒后被 SIGKILL 硬杀。
COPY start.sh /app/start.sh
RUN chmod +x /app/artex /app/start.sh
COPY skills/ /app/skills/
# data/（SQLite + jwt.key）持久化点
VOLUME ["/app/data"]
EXPOSE 8787 8788
ENTRYPOINT ["/app/start.sh"]
CMD ["-addr", ":8787", "-proxy", ":8788"]
