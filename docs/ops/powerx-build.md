# PowerX Core 开发工作站与构建

本团队目前在 Home Ubuntu 处理 Core 源码、Git、测试、构建和打包。该站主仓 `/data/workspace/X/PowerX/Core/PowerX` 检出 `develop`，功能开发使用已获准的 `/data/worktrees/PowerX/<任务>`。先核对实际分支和未提交改动。检查失败时停止，不在 Mac 恢复本地开发。

## 选择工作站

`powerx-build` 1.1.0 的开发切换支持显式指定节点。以下命令用于核对示例节点，换成已经登记且获准使用的名称。请先核对所用版本，旧版继续沿用原入口。

```sh
powerx-build --version
powerx-build node list
powerx-build --target office doctor
powerx-build --target office --list test
powerx-build dev --target office status --json
```

- Linux 读取 XDocker 的 `~/.config/xdocker/build.json`。省略目标时使用 `default`。开发切换要求目标为唯一匹配实际主机全名的 `local: true` 节点。根据 `checkout` 定位 XDocker 部署与资源工具，根据 `~/.config/xdocker/build-node.json` 的 `runtime` 展开 `{uid}` 定位构建根。两个配置文件归当前用户所有，权限 600 或 400，构建根权限 700。开发切换不接受 `XDOCKER_BUILD_CONFIG` 覆盖。
- Mac 的 [SSH 入口配置](../../scripts/dev/mac-entry/README.md) 仅定位 SSH、主仓和工作树。第一条有效记录为默认节点。调用构建或开发切换时，入口将选中的节点名一并传给远端，避免 Linux 默认节点不同。普通测试和构建仍由 XDocker 调度。连接、登记或回执不符时停止，不改投其他节点。
- 目标名不参与拼接 Core 项目标识、实例名和运行根。新站点沿用 `powerx/default` 布局。原有 `powerx-home` 登记原样保留。核对 [切换与回退保护](powerx-home-switch.md)，不得按目标名复制容器、数据库或挂载。
- 插件由 Framework 解析 `px-plugin dev runtime --target <目标> status` 和 `deploy/<目标>.yaml`。省略插件目标选 `default`，旧命令 `px-plugin home` 对应显式目标 `home`。先用 `px-plugin version` 和 `px-plugin dev runtime --help` 确认支持。Core 不代读插件工作站配置，也不替 Publisher 选择构建目录。

## 在 Mac 打开会话

在 [Mac 会话入口](../../scripts/dev/mac-entry/README.md) 运行以下命令。每次独立调用默认选主仓。把 `任务名` 替换为已登记的目录名，任务选择只对本次调用有效。

```sh
./remote.sh status
./remote.sh cmd git log -1 --oneline
./remote.sh --tree 任务名 status
./remote.sh --tree 任务名 shell
```

也可直接运行 `powerx-build --tree 任务名 --list test`。Mac 的 `powerx-build` 和 `powerx-home` 都运行同一个 SSH 入口。它先核对 Home 主机、仓库和工作树，再在该目录调用 Home 的构建工具。`cmd` 只传程序和参数。需要管道、重定向或远端变量时，使用 `cmd bash -c '…'` 或 `cmd bash -se` 配合标准输入。

## 安装与回退

升级时选择没有待恢复事务的窗口，将 Mac 入口、Linux 构建工具、所选工作树脚本和已登记实例的切换器作为一组核对。切换器与工作树摘要不一致时连只读查询也会被拒绝，保留原入口并按原安装流程成套更新或恢复，不跳过校验。安装前核实目标和文件摘要，保存已有文件及链接。以下安装示例仅用于空目标。更新时先核对差异，保留上版以便恢复。不要把私有 SSH 配置或构建凭据提交到仓库。

**Linux 工作站**　准备 Git、Bash 和 XDocker 客户端 1.1.0 或更新版本。按 XDocker 的「构建管理 → 接入客户端」在目标工作站配置 `~/.config/xdocker/build.json`，核对本机节点、用户、空间及调度状态。在已核准的 Core 主仓执行以下命令。

```sh
"$HOME/.local/bin/xdocker-build" --version
install -m 0755 scripts/powerx-build "$HOME/.local/bin/powerx-build"
ln -s powerx-build "$HOME/.local/bin/powerx-home"
export PATH="$HOME/.local/bin:$PATH"
cmp scripts/powerx-build "$HOME/.local/bin/powerx-build"
powerx-build --version
powerx-build node list
powerx-build doctor
```

**Mac**　先按入口说明建立私有 `~/.config/powerx/remotes`，逐个核准 SSH 指向、主机密钥和用户。把同一核准提交的 [入口目录](../../scripts/dev/mac-entry/) 中的 `AGENTS.md`、`AGENT.md`、`README.md` 和可执行的 `remote.sh` 安装到原会话目录。已有源码时先完整保全并验证已迁往 Home，排除服务和脚本依赖，禁止直接覆盖。在 Mac 入口目录执行以下命令。

```sh
./remote.sh status
mkdir -p "$HOME/.local/bin"
install -m 0755 remote.sh "$HOME/.local/bin/powerx-build"
ln -s powerx-build "$HOME/.local/bin/powerx-home"
export PATH="$HOME/.local/bin:$PATH"
powerx-build doctor
powerx-home dev status
```

回退时恢复同一版的入口文件、工具和链接，复核 `status`、`doctor` 和实际分支。回退客户端不改变 Home 源码或运行版本。使用旧版前须确认它仍只使用 Home 源码。

以下命令在 **Home 已选定的工作树** 内运行。Core 选择源码范围、命令和产物格式。XDocker 负责快照、排队、资源分配和回收。不要再套用第二层调度。

## 提交一次测试

先预览文件清单，再决定是否提交。下例固定当前提交，不包含工作区修改。

```sh
rev=$(git rev-parse HEAD)
powerx-build test --ref "$rev" --list
powerx-build test --ref "$rev"
powerx-build jobs --limit 5
```

在 XDocker「开发工作站 → 资源调度 → 任务队列」按回执中的任务号核对结果。默认项目为 `PowerX`，来源为 `powerx-build`。`--source` 可区分调用工具。`--wait` 指定最多排队多少秒，默认 1800 秒，节点策略可以缩短等待时间。超时返回 124，节点拒绝返回 125。保留错误并检查节点策略，不在发起端重跑。

## 常用任务

| 命令 | 用途 |
|---|---|
| `powerx-build test` | 默认运行 `./internal/infra/storage_budget`。可在 `--` 后传 Go 测试参数。全树测试等重型任务按构建调度 |
| `powerx-build web-test` | 安装管理端依赖并运行指定或默认的 Vitest 用例 |
| `powerx-build pg-test` | 会创建临时 PostgreSQL 容器，必须先获单独授权 |
| `powerx-build build HEAD`、`powerx-build web-build HEAD` | 分别试编译后端和管理端，不切换服务 |
| `powerx-build package COMMIT RELEASE_ID`、`powerx-build web-package COMMIT RELEASE_ID` | 使用核准的完整提交号和版本号分别打包并导出校验值。发布需单独操作 |
| `powerx-build dev-build`、`powerx-build dev-web-build` | 从工作区生成开发实例使用的产物，采用八位目录标识 |

`powerx-build run --task build --ref HEAD` 等同于 `powerx-build build HEAD`。省略提交号时，快照可能包含未提交的修改和未跟踪的源码，提交前用 `--list` 检查。调用 `powerx-build` 无需项目另写 `.xdocker/build.yaml`。

构建节点需要 Linux、XDocker 工作站控制组和对应任务的工具链。系统分区可用空间低于 15 GiB 或构建分区低于 30 GiB 时停止。后端沿用 Core 专用 Go 缓存和文件锁。任务开始和退出时若取得独占锁且该缓存超过 12 GiB，启动脚本会清理该缓存。

`powerx-home` 是 `powerx-build` 的兼容链接。构建、测试和打包均可直接使用新命令。`powerx-build dev` 另需项目工作区提供 `scripts/dev/home.sh` 和已登记的开发实例，仅安装本工具不会提供实例切换能力。

## 验证命令行参数

以下回归测试在 XDocker 隔离目录内使用模拟客户端，检查任务分类、参数和退出状态。测试不会创建数据库、容器或额外的排队任务。

```sh
xdocker-build run --project PowerX --kind test --dir scripts --ref HEAD --list
xdocker-build run --project PowerX --kind test --dir scripts --ref HEAD -- bash --noprofile --norc -ec 'cd dev && python3 -B -m unittest test_mac_entry test_powerx_build test_home_dev.LauncherTest'
```
