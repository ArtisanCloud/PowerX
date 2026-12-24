# 200 发布验收后的产物回收

适用于 200 原生 PowerX Core 和已安装插件的历史替换副本。发布机使用 Python 3.10+、zstd 和已核对主机密钥的 SSH 入口。服务器需要 Python 3.10+、GNU tar 和 zstd。200 不构建、不接收归档机的登录凭据、不常驻接收器。归档机应使用受保护的磁盘和 0700 的独立任务目录，插件副本可能带有私有配置。

## 接入发布与安装验收

在发布机的流程末尾，按 dev 验收、dev 收尾、prod 验收、prod 收尾串行执行。每个插件每次替换单独使用一份目录。通过已有的验收程序运行以下入口，命令参数用下方的环境变量表示。

```bash
umask 077
mkdir -m 700 "$TASK_DIR"
python3 -IB scripts/ops/powerx-release-retention/archive.py after-acceptance "$TASK_DIR" "$GROUP" -- "$ACCEPTANCE_PROGRAM"
```

- `GROUP` 仅允许 `core-dev`、`core-prod`、`plugin-dev`、`plugin-prod`。传入的验收程序应核实运行版本、业务入口和回滚依赖。插件还要核实实际安装、授权和业务可用性。程序非零退出或缺回执时，整个收尾失败。验收成功后释放 200 的发布锁，归档过程会分阶段重新获取同一把锁。
- 工具传入 `POWERX_ACCEPTANCE_GROUP` 和 `POWERX_ACCEPTANCE_OUTPUT`。验收程序在 200 的独立任务目录 `/var/backups/<任务>/<环境>/` 内以 root、0600 保存业务验收 JSON。顶层须有布尔值 `business_verified` 和 `rollback_verified`，二者均为真。另有字段 `retention`，其结构见下方。可另附脱敏的验收结果。
- 验收程序将同一份 `retention` 加上 `evidence`（该远端 JSON 的绝对路径）和 `evidence_sha256`（文件原始字节的 SHA-256），以组名为键写到 `POWERX_ACCEPTANCE_OUTPUT` 指定的本机 `accepted.json`，权限 0600。例如 `{"core-dev":{...}}`。此处的授权来自发布验收程序，不应根据健康端点自动伪造。两端内容必须一致。
- `retire` 是经过审批的精确旧版本名清单。应由发布历史扣除当前、上一可回滚、受保护及被引用版本后生成。空数组表示不回收。新增的目录不会自动落入已核准的清单。首次安装、无上一可用版本时跳过回收。

Core 的 `retention` 示例（仅用于说明格式）

```json
{
  "group":"core-dev", "accepted":true, "environment":"dev",
  "current":"dev-20261223-112530-0df7e3bd",
  "previous":"dev-20261221-115000-3bcef34e",
  "protected":["dev-20261216-121509-9ddbdd04"],
  "retire":["dev-20261212-122000-01234567"]
}
```

插件组沿用所依赖的 Core 版本对，另填 `plugin_id`、`installed`、`rollback_version`、`rollback_dir`。后两项标明保留的上一版和其 `replace-数字` 目录名。插件的 `retire` 和 `protected` 只填写本插件的 `replace-数字` 目录名。发现未完成的恢复记录、活跃引用、混入其他插件或回滚版不符时拒绝回收。

## 验证与失败恢复

1. 已有验收回执时，可以省略 `--` 及其后的命令。分步运行时将 `after-acceptance` 换为 `preview`，核对本机 `*.preview.json` 后运行 `apply`。服务器只处理列明的程序、前端构建产物或插件旧包，Core 的日志、数据库、配置、附件和备份独立保留。
2. 回收前核对当前服务、系统配置、进程、挂载、链接及文件清单。使用流式 tar 和 zstd 输出到盘外。逐项核对类型、元数据、链接和普通文件 SHA-256，写入归档摘要，重新锁定并复核源端。目录的逻辑大小可能因硬链接与实际释放量不同。以回执的可用字节变化及整盘复查为准。
3. 传输中断时保留 `.part`，核实后重试 `apply`。已有完整包和摘要但缺少回执时，先查实际源文件和隔离目录。仅在源文件完整、没有中断现场时运行 `resume`。若有 `.powerx-verified-release-archive-*`，按其 `moves.json` 核对路径和序号后先恢复缺失文件，禁止盲删或覆盖。远端响应丢失时按待核对处理。
4. 归档目录保存 `*.manifest.json`、`*.tar.zst`、`*.sha256` 与 `*.receipt.json`。恢复时先做摘要校验，在有足够空间的独立受限目录用 `zstd -dc --long=28` 和 GNU tar（保留数字属主、ACL、扩展属性）解包，逐文件比对源清单。按正常部署或安装流程恢复，禁止直接覆盖运行目录。归档本身不设定时删除。

工具只在发布机主动调用时执行。单独运行 200 的 systemd 切换脚本、在页面点击安装或只调用健康检查，都不会自行删除旧文件。
