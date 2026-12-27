# Core 在 Home 上的更新与回退

适用于已登记的 `home-pc-ubuntu` 开发实例和 [PowerX 管理端](https://powerx.home.test/users/login)。在 Home 的 Core 工作树根目录使用已安装的 `powerx-build` 和 `xdocker-build`。Mac 通过 [会话入口](powerx-build.md) 运行 `./remote.sh shell` 进入主仓，或用 `./remote.sh --tree 任务名 shell` 选择任务树。旧命令 `powerx-home` 可以作为 `powerx-build` 的兼容链接。无需另建工作树或重复排队。

## 查询版本

```sh
powerx-build doctor
powerx-build dev status
powerx-build dev status --json
```

`status` 只检查登记、只读挂载、文件清单、运行版本、登录页和托管插件。它不会启动容器、执行候选后端程序、切换版本或修复现场。当前版本通过健康和业务读检查。上一版只做静态校验，不代表已实际回退。JSON 中每个组件的 `current` 和 `previous` 分别给出版本目录名、构建指纹、清单 SHA-256 及可查到的来源。

| 字段 | 用途 |
|---|---|
| `job_id`、`tool_id` | 在 XDocker 任务队列查执行记录，并核对当次构建目录 |
| `resource_id` | 构建工具输出的制品编号。旧记录可缺省，登记时仍须核对唯一的任务、工具、目录和上传摘要 |
| `revision`、`branch` | Git 基线和分支。`working@` 表示开发快照，不能作为正式包依据 |
| `upload_sha256`、`source_sha256` | XDocker 传输的快照和 Core 实际构建输入。历史筛选构建可能不同，显示 `legacy-distinct-input`。没有旧回执时显示 `legacy-no-receipt` |
| `digest`、`receipt_sha256` | 版本目录内 `SHA256SUMS` 和 `.xdocker-receipt.json` 各自的摘要 |
| `state_sha256` | 整份已确认版本记录的摘要。排队期间有其他更新时，本次切换停止 |

## 只更新获准组件

确认启动不会迁移、删除数据或改变授权。预览清单，核对全部输入，包括当前分支尚未提交的文件。若混有无关改动，先缩小交付范围。以下两组按实际需要选一组执行。

```sh
powerx-build --list dev-build
powerx-build dev update backend
```

```sh
powerx-build --list dev-web-build
powerx-build dev update web-admin
```

后端会连带重启它托管的插件。管理端只重启自身。工具核对构建任务、组件、工作区、源摘要、文件集合和指纹。新构建的传输摘要和构建输入必须一致。后端检查 ELF 架构和内嵌发行标识，管理端用已有容器检查 Node 入口语法。切换后从真实业务接口核对版本。业务功能仍需从实际域名另行验收。相同输入和源码基线不会替换当前版和上一版。

## 失败与回退

- 仅在数据仍兼容时执行 `powerx-build dev rollback backend` 或 `powerx-build dev rollback web-admin`。切换成功后当前版和上一版互换。
- 未能恢复时保留 `/data/runtime/powerx-home/pending.json`，先查 `journalctl --user -u powerx-dev-switch -u powerx-dev-recover.service`。恢复器按 `versions.json` 的最后一次持久提交决定目标，已健康的正确版本不会再次重启。不要手工修改链接或删除事务文件。
- 切换记录保存在 Home 的 `/data/backups/migrations/PowerX/<日期时间>-dev-<执行编号>/switch.json`。同一记录包含目标组件、原版、候选、执行结果和回收结论。构建阶段失败可按 XDocker 任务号查日志。
- 新版工具只回收自己确认过来源、未使用且无保护的过期开发制品。旧版本来源未登记、进程或挂载仍在使用、无法确认引用时保留。需额外保护的版本可在运行根的 `protected.json` 按组件列出目录名，例如 `{"backend":["dev-b25de7367c83-621c6b2f"]}`。解除保护不会触发历史清扫。对 `review-unconsumed-artifact` 核实回执、路径、占用和归属，再单独处理。
- 变更切换工具前，确认无进行中的切换、无待恢复事务，取得同一把 `.switch.lock` 排他锁。在独立受限的迁移归档目录备份旧工具。仅原子替换运行根下的 `home_dev.py`，保持属主和 0600 权限。运行根与仓库工具的 SHA-256 必须一致。工具回退也需配套恢复对应启动脚本，先处理未结束的事务。

## 更新单个组件后恢复演练前的两个版本

普通回退只交换当前版与上一版。若演练结束要还原最初的两个版本，开始前须确认恢复范围、版本兼容性和原制品的保留方式。

1. 用 `powerx-build dev status --json` 记录完整的 `state_sha256`、目标组件当前版和上一版。确认两个版本都可用。若它们可能被自动回收，先在运行根的 `protected.json` 中保护它们，保留已有保护项。核对剩余空间能同时容纳原版、上一版、两份验收制品和新建制品的构建峰值。
2. 后端更新和恢复都会重启托管插件。先核实授权、插件登记、活动任务及启动副作用。若涉及数据迁移、清理或存储格式变化，停下并按数据变更流程处理。恢复命令只恢复程序版本，无法撤销数据变动。
3. 按上面的单组件更新流程逐次执行。每次通过 `journalctl --user -u powerx-dev-switch` 找到对应的 `committed backend` 或 `committed web-admin` 记录。在 Home 核对 `switch.json` 的任务号、原版本和候选版本，按发生顺序保存归档目录名。跳过结果为 `unchanged` 的构建。
4. 恢复时将演练前的摘要和每次成功更新的目录名作为独立参数传入。以下示例分别用于后端一次更新、管理端三次更新，只执行本次演练对应的命令。

   ```sh
   powerx-build dev restore backend "$baseline" "$first"
   ```

   ```sh
   powerx-build dev restore web-admin "$baseline" "$first" "$second" "$third"
   ```

5. 工具在切换锁内从当前状态倒查同一组件的更新，核对原始整份状态的摘要和两个原制品。顺序断开、其他组件版本变化、原制品丢失或校验失败时停止。成功后按常规引用和保护检查回收本次被替换的验收制品。中断恢复沿用同一套事务记录。
6. 用 `powerx-build dev status --json` 确认恢复后的 `state_sha256` 与演练前完全相同，复查实际域名、登录页、前端资源及其他服务的进程。后端每次重启后还须逐个复核托管插件的版本、API、管理端和授权。核对恢复记录的 `cleanup` 和适用时的 `cleanup_previous`，记录仍被引用的制品，仅撤销本次添加的保护。归档没有保存整份制品，不能用它找回已删除的版本。

## 同步 XDocker 制品登记

接入按组件进行。由 XDocker 节点维护者核对已部署的 `/data/workspace/X/XDocker/scripts/xdocker-resource` 支持按版本查询与同归档补录，使用 `--observe core` 将 `PowerX/dev/<组件>` 绑定到 `/data/runtime/powerx-home/dev/<组件>/releases`。凭据位于 Home 执行用户的 `~/.config/xdocker/artifact-PowerX-dev-<组件>.json`，目录权限 0700，文件权限 0600。只向 CLI 传递路径，禁止将文件内容放入仓库、构建或验收记录。

未接入的组件沿用原有切换流程。首次接入、修改 `protected.json` 或处理登记失败后，在与 Home 工具摘要一致的仓库里执行对应命令。

```sh
powerx-build dev sync backend
powerx-build dev sync web-admin
```

1. 更新、回退、恢复和中断恢复完成后，Core 释放切换锁，再由 XDocker 的 `sync` 在共享锁下核实当前、上一和受保护版本。旧镜像等缺少回执的版本按名称保留。Core 按版本回查有来源证明的制品，核对资源编号、原始调度任务、工具号、目录和上传 SHA-256。工作站字段 `revision` 对应 `upload_sha256`。
2. 接入后，原有回收流程会先只读核对登记。匹配不唯一或凭据异常时保留目录。只有 `switch.json` 的 `cleanup` 或 `cleanup_previous` 明确记录 `removed` 且目录已消失、已解除引用，才确认回收。已经移交的版本使用 `removed`。未进入两个版本槽且已回收的更新候选，限 `unchanged` 或 `restored` 且候选与回收目标完全一致，按原任务核对后用同一归档提交 `core-reconcile`。缺失目录本身不能证明回收成功。
3. 登记失败时命令会报错。先查 `powerx-build dev status --json` 和原 `switch.json` 确定服务结果。组件的 `artifact_pending` 表示待复核数量。运行根 `artifact-<组件>/` 保存待处理记录，迁移归档同目录的 `artifact.json` 记录请求、确认和错误。单独同步会生成独立归档。接入后凭据失效仍会保留记录。不要删除记录或反复更新服务。
4. 按需核对权限、锁、回执和实际占用，解决问题后只重试 `dev sync`。未知结果沿用原请求号和内容。代次冲突会重读实际状态，再用新请求号重试一次。同步不构建、不重启、不删除制品，也不扫描历史归档补录。确认引用和资源号正确、待处理记录已消除后，再由项目负责人复核保留的制品。具体保留原因以原切换记录为准。

## 在 Home 验证工具

```sh
xdocker-build run --project PowerX --kind test --dir scripts/dev --list
xdocker-build run --project PowerX --kind test --dir scripts/dev -- bash --noprofile --norc -euc 'bash -n home.sh; python3 -B -m unittest -v test_home_dev'
```

测试使用独立任务目录和模拟的 Docker、SSH、systemd 及 XDocker 制品接口。不会调用实际更新、回退或建库命令。
