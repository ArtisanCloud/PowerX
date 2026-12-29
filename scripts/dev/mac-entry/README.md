# 从 Mac 连接 PowerX Core

在这个目录打开 Codex。先阅读[会话约定](AGENTS.md)。Mac 只保留 SSH 入口，源码和构建都在获准的 Linux 工作站。

## 私有连接清单

新版入口从 `~/.config/powerx/remotes` 读取路由。首次安装前按现场登记准备该文件。文件须归自己所有，权限 600 或 400，不允许软链接。不要提交到仓库。每行五列，空白分隔，字段不能包含空格。第一条有效记录是默认节点，支持空行和整行注释。节点名唯一，须和该站 XDocker 节点名一致。SSH 别名可独立更换，例如使用同一主机的 VPN 别名。事先核对 SSH 用户和主机密钥。

```text
# 节点名 SSH别名 Linux完整主机名 Core主仓绝对路径 PowerX工作树父目录
home home-pc-ubuntu home-pc-ubuntu /data/workspace/X/PowerX/Core/PowerX /data/worktrees/PowerX
# office desk-ssh desk-02 /srv/src/PowerX /srv/worktrees/PowerX
```

以上为现场记录和示例。仅配置已有授权和登记的目标。清单不保存凭据、调度脚本、构建目录或实例配置。不存在、权限不符、目标重名或远端身份不匹配时均停止，禁止回退到 Mac 或其他主机。

## 使用

```sh
./remote.sh status
./remote.sh --target home status
./remote.sh --target home --tree 任务名 status
./remote.sh --target home --tree 任务名 shell
./remote.sh --target home --tree 任务名 build --list test
./remote.sh --target home cmd git status --short --branch
powerx-build dev --target home status --json
```

换成实际登记的节点和任务名，每次调用都显式选择同一目标和工作树。省略任务树会使用主仓。`powerx-build` 和兼容名 `powerx-home` 共用入口，普通构建可用 `powerx-build --target home --list test`。`cmd` 仅原样传递程序和参数，需要管道时用 `cmd bash -c 'pwd && git branch --show-current'`。SSH 失败时先核对授权、主机密钥和路径，保留现有运行目录和链接。
