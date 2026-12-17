# PowerX 运行日志与调用审计

## 选择普通日志出口

在实例的 `etc/config.yaml` 中修改已有的 `log` 段，随下一次启动生效。以下示例适用于 systemd 托管的 Linux 后端。

```yaml
log:
  level: info
  drivers: [journald]
  invocation_audit: tiered
```

`drivers` 的第一项是监控中心默认查询源。显式列表优先于 `console`、`file.enable`、`loki.enable` 以及对应的旧环境开关。未配置列表时保留原有日志出口。空数组、重复驱动、未知驱动和同时选择 stdout 与 journald 会在启动时被拒绝。

| 配置值 | 日志位置 | 查询和容量管理 |
| --- | --- | --- |
| `file` | `log.file.info_file_path` 和 `error_file_path` | 使用现有文件轮转、压缩与存储治理规则 |
| `stdout` | 进程标准输出 | 容器或宿主机负责保留，监控 API 沿用 `stdio`，只读最近的内存缓冲 |
| `journald` | systemd 接收进程标准输出 | journald 管理磁盘配额，PowerX 只查询当前系统服务和运行用户的标准输出记录 |
| `loki` | Loki HTTP 服务 | 监控中心查询 Loki，保留期由 Loki 管理 |
| `otlp` | OTLP/HTTP JSON 采集端 | 监控中心展示进程最近 512 KiB 输出，完整历史在采集端的存储后端查询 |

切换到 journald 时，先检查服务单元的 `StandardOutput=journal`、`/usr/bin/journalctl` 和服务用户读取相应日志的权限。PowerX 通过 `/proc/self/cgroup` 确认系统服务名，查询还要求平台 Root 会话及现有监控读取权限。每次查询先取给定时间范围内最新 2000 条，最多读取 4 MiB，再过滤和分页。查询超时为 3 秒，每进程最多同时发起 2 次。没有匹配记录时还需检查读取权限。单元名无法确认时不会扩大到整机查询。

```sh
systemctl show powerx-backend -p StandardOutput -p StandardError -p User
journalctl -u powerx-backend --since "10 min ago" --no-pager
journalctl -u powerx-dev-backend --since "10 min ago" --no-pager
journalctl --disk-usage
```

journal 的容量控制可能影响共用该 journal 的其他系统服务。PowerX 不会自动修改宿主机配额。保留原有日志文件的清理策略，避免旧文件长期占盘。

## 组合输出示例

```yaml
log:
  level: info
  drivers: [journald, loki, otlp]
  loki:
    endpoint: http://127.0.0.1:3100
    labels:
      env: prod
      service: powerx-backend
  otlp:
    endpoint: http://127.0.0.1:4318
    service_name: powerx-backend
```

按需选择出口，避免与节点采集器重复发送。Loki 兼容旧的 `url` 字段，优先使用 `endpoint`。OTLP 自动补全 `/v1/logs`，日志正文是单行 JSON 字符串。远程出口使用各自的内存队列，队列满或发送失败可能丢失普通日志。监控配置响应的 `otlp_delivery` 提供发送、丢弃和失败计数。OTLP 部分拒收计整批失败，不重复发送已接收的消息。需要鉴权的外部后端可通过本地采集器转发，勿将密钥写进 URL。

## 调用审计分级

共享能力网关默认使用 `log.invocation_audit: tiered`。旧配置升级也会启用此策略。需要逐条查询历史的实例应在升级前设置 `full`。普通日志驱动不会改变独立的 `audit.file`、`audit.persist_to_db`、插件自有日志或业务事件的持久化配置。

- 仅识别 Core 内部成功的权限基线读取、请求身份解析、WebSocket 身份复核。权限基线中某项权限为否属于查询结果，调用被拒绝、结果含错误或未知项仍按原策略保留。
- 照常发布一次调用结果通知。只有发布端明确返回无订阅者及有效事件编号时，才同时省去调用跟踪和通知两张表的写入。投递失败、已有订阅、回执不明确、凭据交换、降级、幂等请求及未识别的调用继续走原持久化流程。
- 仅内存统计的身份和基线读取保留最近 2048 条状态摘要，查询期限最多 5 分钟，只在原实例内有效。进程重启清空。摘要不存请求、响应、凭证或权限明细。已有空队列读取优化继续保留。
- 在「监控中心 → Logs / Trace → 日志查询」展开「本进程调用统计」。手动刷新配置后对比调用、失败及仅内存统计的增量。切换查询源只影响查看，不修改后端配置。

## 验收与回退

先在 dev 比较相同时间段内 `process_invocations` 和两张表的插入增量。成功且无订阅的受支持读取应只增加进程计数。核对拒绝、失败和有订阅的调用仍能查询数据库记录。切换日志出口时以同一个 Trace ID 比对监控中心和目标后端。确认生产账号具备对应权限后再推广。

回退时移除 `drivers`，恢复原有日志开关，设置 `invocation_audit: full` 后重启。内存统计期间省去的明细不会补写。历史记录保留期、数据库缩容计划及目标容量均独立管理，本次变更不删除历史记录。

### 无订阅者的历史调用记录

数据库保留策略启用后，自动扫描、预览和确认清理使用同一套判断。只有以下两类 Core 内部成功读取可以将关联的 `unrouted` 通知与审计一起按成功期限清理。

- `taskqueue.v2` 的 `dequeue` 返回空数组，或审计脱敏摘要明确记录内容长度为零。
- `read_member_baselines` 权限基线只读查询返回同租户的完整计数摘要，错误数和未知数均为零。

两条记录都必须超过配置的成功期限。通知须有唯一的同租户审计引用、匹配的调用和成功主题、一次发布尝试、合法的事件回执及相同的发布时间和终态时间。无订阅者不代表业务送达。没有单独的全库回填任务，存量记录随现有扫描游标复查。

真实消息、写操作、失败、降级、重试、证据不完整或多重引用不享受这个例外。其他 `unrouted` 仍按异常期限判断。修改保留规则不会改写通知状态，也不会修改物理缩容的目标或时间表。
