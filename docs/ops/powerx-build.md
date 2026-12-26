# 在 Mac 和 Linux 上使用 powerx-build

在 PowerX Core 的 Git 工作区里执行 `powerx-build test` 即可提交一次后端单元测试。Core 选择源码目录、测试命令和产物格式，XDocker 负责传输快照、排队、分配资源和回收任务目录。无需再运行第二条构建命令，也不要在外层套用另一个调度器。

| 命令 | 源码位置 | 每个发起任务的用户安装到 |
|---|---|---|
| `powerx-build` | Core 的 [scripts/powerx-build](../../scripts/powerx-build) | `~/.local/bin/powerx-build` |
| `xdocker-build` | XDocker 仓库的 `scripts/xdocker-build` | `~/.local/bin/xdocker-build` |

## 安装和核对

1. 在发起端准备 Git、Bash 和 XDocker 客户端 1.1.0 或更新版本。按 XDocker 的「构建管理 → 接入客户端」配置用户私有的 `~/.config/xdocker/build.json`。Mac 选择 SSH，直接在已登记的 Linux 构建节点上操作时可选择本机模式。两端指向同一节点和服务用户即可共享队列。不要将主机名、凭据或用户配置提交到 Core。
2. 在可信的 Core 仓库根目录执行以下命令。已有同名文件时先用 `cmp` 核对。若内容不同，先保存原件再安装。使用文件副本可以避免切换分支或移除工作树时改变已安装的命令。

```sh
"$HOME/.local/bin/xdocker-build" --version
mkdir -p "$HOME/.local/bin"
install -m 0755 scripts/powerx-build "$HOME/.local/bin/powerx-build"
export PATH="$HOME/.local/bin:$PATH"
command -v powerx-build
cmp scripts/powerx-build "$HOME/.local/bin/powerx-build"
powerx-build --version
powerx-build node list
powerx-build doctor
```

3. 确认默认节点、执行用户、剩余空间和调度状态。如果新终端找不到命令，将上面的 PATH 设置加入自己的 shell 启动文件。命令行、IDE 和开发助手都需要能访问同一用户的配置。更新工具时重新安装，回退时从上一份已核对的版本恢复并再次运行 `doctor`。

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

旧开发机上的 `powerx-home` 可以继续作为兼容链接。构建、测试和打包均可直接使用新命令。`powerx-build dev` 另需项目工作区提供 `scripts/dev/home.sh` 和已登记的开发实例，仅安装本工具不会提供实例切换能力。

## 验证命令行参数

以下回归测试在 XDocker 隔离目录内使用模拟客户端，检查任务分类、参数和退出状态。测试不会创建数据库、容器或额外的排队任务。

```sh
xdocker-build run --project PowerX --kind test --dir scripts --ref HEAD --list
xdocker-build run --project PowerX --kind test --dir scripts --ref HEAD -- python3 dev/test_powerx_build.py
```
