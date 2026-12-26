# T005 · Workflow 和 Agent 执行同一个只读 Skill

**范围**　2026-12-26，Core 工作区的 [W1](quickstart.md) 隔离验收。Agent 侧从已选定 Skill 的租户修订执行入口开始，Workflow 侧实际创建、发布、启动并执行三个节点。库存接口和程序版本证明使用进程内替身。没有运行对话规划器、模型、真实库存插件、浏览器或线上数据库。

## 复现和修复

[旧路径对照](../../backend/internal/app/shared/workflow_skill_test.go)在 SQLite 写入已发布 Registry 记录。修复前，旧 Workflow 构造器能读取记录，调用返回 `skill.definition_contract_upgrade_required`。旧入口没有执行器。保留这一拒绝行为作为回归对照。

[启动装配](../../backend/internal/server/agent/bootstrap/init.go)把 Agent、子智能体交接使用的 `DefinitionInvokeService` 实例交给 [Core](../../backend/internal/bootstrap/app.go)，再经 [依赖注入](../../backend/internal/app/shared/deps.go)传入 [Workflow](../../backend/internal/service/skills/workflow_skill.go)。执行时按租户读取当前已发布修订并核对固定 UUID。没有执行器、修订不符或依赖检查失败时停止，不回退到旧登记表。

## 如何配置节点

1. 在目标租户发布 Skill，把它绑定给启用中的智能体。成员需获得该智能体的访问权，能力调用还要满足用户与智能体各自的权限要求。
2. 为 `skill.invoke` 配置 `skill_id`、`agent_uuid`、`skill_version`、`entrypoint`、`input_path`、`output_path`。`skill_version` 填当前已发布的租户修订 UUID。旧字段 `version` 也只接受该 UUID，两者同传须一致。插件版本号或 `latest` 无效。
3. 内置模板可暂缺智能体和修订。按租户补齐后发布新工作流版本。旧实例缺原始身份时需重新发起。切勿从运行参数或节点输出推断身份。
4. 从已认证成员发起工作流。实例保存租户、发起用户、成员、环境、跟踪号和通过校验的结构化输入。再次执行时从数据库重查有效用户、成员、智能体、访问权、绑定和依赖。后台执行不继承工作进程的 Root、令牌或历史授权。HTTP 和 WebSocket 的运行上下文隐藏内部字段。

## 隔离验收

[库存用例](../../backend/internal/service/skills/workflow_skill_test.go)使用真实 Core 目录、权限、发布服务、工作流仓储、运行器、V5 执行和证据存储。SQLite 夹具仅在本测试库适配 PostgreSQL 时间与 JSON 默认值。

| 操作 | 实际检查 |
| --- | --- |
| 同一成员对仓库 3 读取库存 | Agent 修订入口和 `input.capture → skill.invoke → workflow.end` 各执行一次。两次都得到 7，两次独立预检，两个独立运行号和执行回执。回读核对租户、用户、智能体、修订、工具、输入摘要 |
| 修改版本或授权后再试 | 拒绝错误修订、失效成员、撤销智能体访问、停用绑定及撤销能力。撤销能力后两个入口都拒绝，旧回执对外返回 `evidence.snapshot_unavailable`，恢复权限后原回执可读 |
| 输入和输出类型 | 把仓库改为 4 或字符串 `"3"`，调用前拒绝。单独模拟库存返回数字 7 而合同要求十进制字符串，拒绝结果。该反例额外调用一次替身 |
| 专用路由 | 用电商 0.4.16 的商品状态与商品列表合同模拟已发布修订，手填路由 ID 仍被通用节点拒绝。另跑已有 SPU 正向和撤权测试 |
| [身份和图校验](../../backend/internal/service/workflow/workflow_skill_scope_test.go) | 缺少身份、冒用发起人、跨租户、服务主体、目标冲突、未绑定模板启动、缺执行器与依赖环均阻断。节点数据不能替换初始可信输入 |

工具为 `com.example.inventory.turnover@2.1.0`，请求 `{"warehouse":3}` 的 SHA-256 为 `9e58d57a187e986f33ab48a7a308b02a103e410b8d9ea46368e5b107880638cb`。回执 UUID 每次随机生成，只在内存库比较和回读。

## 复验与任务记录

在 Mac 的 Core 根目录发起，测试由 Home Ubuntu 工作站排队执行。复验关键场景可运行以下命令。

```sh
powerx-home test -- -count=1 -v -run '^Test(W1|SPU|BusinessRouting|LoadWorkflowPacks|SeedWorkflowPacks)' ./internal/app/shared ./internal/service/workflow ./internal/service/skills ./internal/server/agent/bootstrap
```

分支 `024-ai-engineering-skills`，工作区基线 `ecb395186b04f4529464dbe59dd172ddd8ce3183`。最终后端快照 SHA-256 为 `8b6ac8adfef369ff3acc54a1a18017f579a917661b7bd5af2200a58f223783fd`。快照包含其他开发差异，仅用于隔离验证。

| XDocker 任务号 | 结果 |
| --- | --- |
| `09e8f36179c1454282912b205e58333f` | 先用原装配复现旧调用拒绝。快照 SHA-256 为 `c12ff10e7c37f12838f96529d5be03f54dd15716cef45528f6824a3639bca52a` |
| `7a61f88f2c964a29bf3b3e839d2250d6` | 第一批装配编译与原有定向测试通过 |
| `14493af7bfa542da8a670f25f64f22c7` | 撤权后的回读断言误用内部错误码。改为检查对外不可用，另验恢复权限后可读 |
| `7ea073a0c0b54b659d261788c9992b3d` | W1 通过，4 个内置模板用例失败。将未绑定模板的加载校验和租户执行校验分开 |
| `8a32a0724e8143c1872addb580fcbd04` | 最终扩展回归通过。Workflow、Skills 和 Agent 引导包选取离线用例，另跑 Agent 调用、Core 引导和 shared 定向用例。HTTP 管理端 Workflow 包无测试文件，仅编译。未执行 Live 或 Ollama 实测 |

上述任务控制组均已退出，成功现场由工具移除。两处失败现场按 XDocker 规则至少保留 24 小时，分别为 `/data/runtime/home-build-1000/job.x_wroloe` 和 `/data/runtime/home-build-1000/job.lvq1c0iz`，属主 `michael`，各约 39 MiB。已核对归属、实际路径、打开文件、锁、服务引用、容器挂载和监听端口，未见本任务占用，临时和输出子目录为空。由 PowerX T005 维护者于 2026-12-27 12:00（上海时间）后按任务号在「目录体检」复查，到期且无占用时回收。未创建独立服务、数据库实例、容器或发布包，未切换 Home。

后续 [T006 验收记录](workflow-plan-acceptance.md)覆盖多步依赖、分支、受限映射、类型和单位、超时取消及副作用恢复。
