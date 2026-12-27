# 从 Mac 连接 PowerX Core

在这个目录打开 Codex。运行 `./remote.sh status` 可查看 Home 的 `develop`、实际提交和工作树清单。用 `./remote.sh shell` 在 Home 主仓打开终端，退出后回到 Mac。操作前请阅读 [会话约定](AGENTS.md)。

| 目的 | 在 Mac 运行 |
|---|---|
| 查看主仓改动 | `./remote.sh cmd git status --short --branch` |
| 核对已有任务树 | `./remote.sh --tree 任务名 status` |
| 在任务树中操作 | `./remote.sh --tree 任务名 shell` |
| 预览任务的测试范围 | `./remote.sh --tree 任务名 build --list test` |
| 只读核对开发实例 | `powerx-home dev status` |

将“任务名”换成已登记的任务目录名。每次调用默认指向 Home 主仓，任务选择仅对本次命令有效。Mac 的 `powerx-build` 和兼容名 `powerx-home` 均经 SSH 使用 Home 的源码和工具，也支持在命令前加 `--tree 任务名`。无需在 Mac 拉取或同步源码。

`cmd` 直接传递程序和参数。需要远端管道或变量时使用 `./remote.sh cmd bash -c 'pwd && git branch --show-current'`。SSH 连接失败请检查 Home 连接及主机密钥。保留现有运行目录和依赖链接。
