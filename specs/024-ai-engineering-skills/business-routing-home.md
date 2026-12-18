# 业务分发在 Home 共享开发库的迁移记录

2026-12-18 在 `home-pc-ubuntu` 的 `powerx-home` 实例上完成 T210～T219 所需的数据库增量。已有 PostgreSQL 16.16 的 `public` 结构已补齐。应用仍运行 `image-c748e80ae3f8`，业务路由尚未启用。[隔离验收](business-routing-acceptance.md)与本次共享库变更分开记录。

## 结构与数据

| 对象 | 提交前 | 独立连接回读 |
| --- | --- | --- |
| `agent_routing_revisions`、`agent_routing_bindings`、`agent_routing_overrides` | 缺失 | 已建，均为空 |
| `agent_routing_plans`、`agent_routing_tasks`、`agent_routing_operations`、`agent_routing_events` | 缺失 | 已建，均为空 |
| 七表约束 | 缺失 | 共 96 列、7 个所属序列、28 个有效索引，含 7 个主键、7 个业务唯一索引和历史索引 |
| `agent_capability_approvals` | 20 列、11 个索引、0 行 | 23 列、13 个索引、0 行，原有定义保留 |
| `agent_routing_policies`、授权、插件、升级履历 | 已存在 | 原策略表不在变更范围，所查清单一致 |

`task_digest` 为非空 `varchar(64)`，默认空字符串。`expires_at`、`consumed_at` 为可空 `timestamptz`，各有一个普通索引。旧审批不会获得新任务的有效期。共享库没有既有审批行，保留旧值的场景由 [SQLite 测试](../../backend/cmd/database/agent_routing_scope_test.go)覆盖。全程未向共享库插入测试行。

## 执行与恢复

1. 对照登记的进程、只读挂载、运行版本、实际数据库地址和目标表，核验升级已成功且没有待恢复步骤。保存审批表、所属序列及迁移前元数据。在原 PostgreSQL 的事务内恢复备份并核对，回滚后确认临时 schema 已消失。
2. 从 [限定迁移入口](../../backend/cmd/database/agent_routing_scope.go)申请项目迁移锁，核对实际库名、schema 与含软删除行的审批总数。既有审批表使用 `NOWAIT` 排他锁。先在一个事务内执行两遍增量、校验结构并回滚，耗时 178 毫秒。独立连接再次核对原结构和清单。
3. 2026-12-18 15:38 北京时间，以同一工具重新核验恢复点后正式提交，耗时 154 毫秒。用独立只读连接复核列、默认值、主键、唯一键顺序、索引有效性、所有者、序列和行数。再次回读结果一致，未遗留迁移会话或锁。
4. 未运行全量升级、seed 或授权同步，未伪造已安装版本的升级记录。遇到异常先保留现有应用和新增结构。需要恢复数据时按受限归档中的 `ROLLBACK.md` 重新核查新写入和依赖，取得相应授权后处理。禁止用旧备份直接覆盖当前库。

**归档**　`/data/backups/migrations/PowerX/20261218-071805-agent-routing/`，目录 0700，文件 0600。对 `SHA256SUMS` 中 21 个文件的复核通过。

| 文件 | SHA-256 |
| --- | --- |
| `approvals.dump` | `59ef825ac73e1275cbd8f216790df0482738612ece23d2a16e7429c1b258f046` |
| `acceptance.json` | `855842d8dae0fec38759cd89a054ddf4dde1c412dbac708cb11c52311bfa7faf` |
| `SHA256SUMS` | `5e9147757acf25341b6ea9f6f6a72e9a066264e500d208194a6905c13850878f` |

## 来源和范围

- 分支 `024-ai-engineering-skills`，迁移提交 `2501fd248cbc18c3aba7e7d3493e98ce18481ae9`。Home 使用固定提交，后端快照 SHA-256 为 `e05fbc939b2b0a08e12c0914b92e572f2a7009f450381e5d99253d735ab9c0a9`。保留工作区里其他任务的模型和清单改动，未将其打入工具。Home 既有源码缺少 `docs/ops/home-development-and-release.md`，执行时参照 Mac 项目的同名文档及两端的 `docs/ops/powerx-home.md`。
- `powerx-home test` 的 10 个定向用例通过，无跳过。Go 1.26.7、Linux amd64 构建的 `database` 工具 SHA-256 为 `d39fd330f675b3039ff05c708e456e86d11d185d0c99861133b91305dc257172`。5 组错误参数均在读取配置前被拒绝。`gofmt`、`go vet` 和 `upgrade_registry.py --check` 通过。固定提交仅更新了 Core、Agent 两个载荷摘要，Knowledge 和 Catalog 未变。
- XDocker 调度号及各构建目录记录在 `acceptance.json`。提交任务 `43aa5b10e5e14509becd476cefe31fe7`。5 个构建与测试目录、导出工具和 2 个执行临时目录已清理。未创建测试数据库或新监听端口。预检命令 `powerx-home dev status` 自动启动过一个断网、只读的后端版本检查容器，已自动移除。后续检查复用登记的现有容器。共享缓存和原有服务保留。

## 运行核对和下一步

Mac 与 Home 经 VPN 直连 [标准入口](https://powerx.home.test)，证书验证通过。产品信息、安装状态、前端指纹和登录页均为 HTTP 200。沿用终端默认代理时 TLS 连接失败，未修改代理配置。前后端指纹与迁移前一致，PostgreSQL、前后端和三款托管插件的进程均未重启，插件 API 与管理端检查通过。未切换应用、制作正式包或更新 200。

- 现有 5 个活跃 Agent 都不由插件托管，12 条有效 Skill 绑定，0 条活跃 Agent 能力授权记录。没有需要运行 [PluginGrantPreview](../../docs/guides/develop/agent_permission_governance.md) 的托管对象。1,266 条已发布能力中没有 `policy.business_routing` 声明。
- AI Craft 0.1.82 和电商 0.4.14 有相符的成功安装及修订。`com.artisan.cloud.base` 0.1.8 未找到同租户的匹配成功安装记录，不能代填安装身份或将其作为已验证来源。
- **下一步先核对运行版热修复来源**。运行版源标识为 `c748e80ae3f822ef61456b86b903bf56174f17ab`，本次检查的 Mac 和 Home Git 仓库均未解析到该对象。没有登记的上一开发版本。核对候选提交保留旧版功能、排除无关改动，并验证现版可回退后，才能安排组件切换。选择具备真实安装证据、明确声明及授权的只读目标，按[接入指南](../../docs/guides/develop/agent-business-routing.md)核对租户、发布者和路由修订，验收文本与动作入口及回执重放。
