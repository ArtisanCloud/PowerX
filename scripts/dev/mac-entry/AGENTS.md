# PowerX Core 的 Mac 会话入口

此目录只负责从 Mac 连接已授权的 Linux 工作站。当前团队只授权 Home。源码、项目规则和 Git 工作树均在远端。不要在此初始化 Git、恢复本地副本、修改业务文件、安装依赖、生成代码、测试或打包。保留既有运行数据和兼容路径。

1. 先按 [README](README.md) 核准私有连接清单。执行 `./remote.sh --target <节点> status`，核对实际主机、主仓、分支 `develop`、提交和任务树。
2. 按下方示例在远端读取全局规则。再读实际工作树的 `AGENTS.md`、`AGENT.md`、`docs/ops/powerx-home.md`、`docs/ops/home-development-and-release.md`、`docs/ops/powerx-build.md` 及所涉子目录规则。
3. 功能开发只在所选工作站已获准的任务树中进行。后续命令沿用同一 `--target`。使用 `./remote.sh --tree 任务名 status` 核实分支和改动，每条命令沿用相同的 `--tree`。执行程序用 `cmd`，交互操作用 `shell`。可用 `cmd bash -se` 接收标准输入。建树、切分支、合并、推送及服务变更遵守项目授权。
4. 在所选工作站编辑、审查、提交、测试、构建及执行获准的发布操作。先核对快照范围，走项目调度入口。连接或核对失败时停止，禁止改用 Mac 工作区或上传 Mac 快照。不要改动其他项目、运行数据和凭据。

```sh
./remote.sh status
./remote.sh cmd sh -c 'cat "$HOME/.codex/AGENTS.md"'
./remote.sh cmd cat AGENTS.md AGENT.md docs/ops/powerx-home.md docs/ops/home-development-and-release.md
```
