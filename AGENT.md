# PowerX 项目代理入口

开始任务前必须阅读并执行 [AGENTS.md](AGENTS.md) 的全部项目规则。此文件供使用单数文件名的工具读取，规则统一维护在 `AGENTS.md`。

Core 只在获准的工作站操作源码和 Git，当前团队使用 Home。先读[工作站选择与核对](docs/ops/powerx-build.md)。Mac 通过 [SSH 会话入口](scripts/dev/mac-entry/README.md) 连接，先执行 `./remote.sh status` 核对目标。

跨项目联调先看[轻量开发与发布约定](docs/ops/powerx-home.md)，同步步骤见[文档和模板校验](docs/ops/powerx-home-sync.md)。

涉及 Home、插件联调、验收或发布时，必须按 [开发与发布规范](docs/ops/home-development-and-release.md) 先确认目标实例和允许的操作。日常开发禁止自动升级共享底座、重建镜像、全量备份实例或更新 200。缺少安全的开发入口时保留旧服务并报告缺口。
