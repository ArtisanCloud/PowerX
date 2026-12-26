# T006 · 多步 Skill 编排与恢复

2026-12-26，PowerX Core，W2 隔离验收。复用[三领域样本](preflight-acceptance.md)、[定义往返](skill-coverage-acceptance.md)和 [W1 统一入口](workflow-skill-acceptance.md)的结果。W2 使用合成库存、进程内工具替身和 SQLite 内存库。开发者显式提供步骤图。未使用真实插件、模型、浏览器或共享数据库。

## 如何描述一个多步查询

先查东、西两仓。如果东仓库存低于 10 件，就合计两仓库存。图中 `start` 同时指向 `east` 和 `west`，两者汇合到 `sum`，最后进入 `end`。

1. 沿用 W1 的节点字段，固定同一租户和智能体，每个 `skill.invoke` 单独指定已发布修订。每条边分别写在上游 `next_step_ids` 和下游 `depends_on`。从唯一 `input.capture` 开始，最多 64 个 Skill，最后汇入唯一 `workflow.end`。
2. 在每个 Skill 的 `config` 内声明 `skill_plan`。以下为汇总步骤的新增字段，省略 W1 的通用配置。两个读库存步骤也把工具的 `balance` 声明为 `available`。
3. 输入仅接受直接上游的字段引用。`unit` 和 `scope` 表示单位和统计范围，必须与工具描述及相应上游声明一致。首节点输入来自发起人的结构化数值，不能由工作进程重填。

```yaml
depends_on: [east, west]
next_step_ids: [end]
config:
  skill_plan:
    schema: powerx.workflow-skill-plan/v1
    timeout_ms: 3000
    when: {field: east, op: lt, value: "10"}
input_mapping:
  east: {from: "{{task.east.output.available}}", unit: piece, scope: stock}
  west: {from: "{{task.west.output.available}}", unit: piece, scope: stock}
output_mapping:
  balance: {as: available, unit: piece, scope: stock}
```

[步骤校验](../../backend/internal/service/workflow/skill_plan.go)把节点编译为已有的 `PlanTask`。每步最多映射 32 个输入和 32 个输出，超时范围为 1 至 300000 毫秒。可选条件只允许对一个已映射字段做十进制 `lt`、`eq` 或 `gt` 比较。条件不成立时跳过该节点，依赖该结果的 Skill 也跳过。结束节点按直接上游分别保留状态与结果。

[工作流运行器](../../backend/internal/service/workflow/skill_plan_runner.go)沿用现有队列。工具在事务外执行。完成时锁定实例，在同一事务中核对任务归属、写入结果、检查全部依赖并安排后续步骤。取消后丢弃迟到的结果并停止推进。超时通过 Go 上下文通知执行器，外部程序是否立即停止取决于它对取消信号的支持。

[参数解析](../../backend/internal/service/skills/workflow_skill_plan.go)按原发起人重新检查绑定、修订、依赖和回执读取权，核对工作流实例、步骤、跟踪号和执行回执。从归档的计算结果取值，交给现有 `ResultStore` 和 `ResolveParamRef`。每个节点仍只能调用一个 V5 工具。首版仅支持数值型纯计算合同，不支持隐式单位换算、任意表达式或写入节点。旧工作流无需新增字段。

## 验收依据

| 场景 | 核对内容 |
| --- | --- |
| [库存查询与并发汇合](../../backend/internal/service/skills/workflow_skill_plan_test.go) | 仓库编号 3、4 返回 7、9 件。汇总为 16 件，有两个独立上游证据引用。两个执行器同时进入读取后再一起放行，全图只有五条步骤记录，汇总只调用一次。东仓编号改为 6 时返回 13 件，跳过汇总 |
| 错误映射 | 拒绝依赖环、单向声明、间接引用、未知字段、多余审批字段、单位或范围不一致、未知操作符、超限时间和非 Skill 操作。配置与实际工具单位不一致时不调用该工具 |
| 结果与权限 | 修改展示值为 99 仍汇总为 16。调换两仓回执，或在汇总前撤销上游或汇总 Skill 绑定，均阻断汇总 |
| 超时与重试 | 模拟汇总等待至 300 毫秒超时，不生成结束节点。冒用身份、替换输入和重复重试均被拒绝。原发起人只重试汇总，读仓总次数仍为 2 |
| 运行控制 | 暂停时保留待执行步骤，恢复后汇总一次。排队中或执行中取消均不推进到结束节点。已取消实例不能恢复、重试或触发补偿 |
| [有副作用操作的独立恢复路径](../../backend/internal/service/agent_routing/execute_test.go) | 沿用业务路由的确认、审批和操作号。模拟提交后断线，撤权或实例更换时禁止核对。恢复后重建路由器并两次查询同一操作，只向替身查询一次回执，提交表只有一行。未向外部系统写入 |

## 复验

从 Mac 的 Core 根目录发起，在 Home Ubuntu 工作站运行。

```sh
powerx-home test -- -count=1 -run '^(TestT006.*|TestConditionsConfirmationUnknownAndReplay)$' ./internal/service/skills ./internal/service/agent_routing
```

## 工作区与验收记录

在 Mac 分支 `024-ai-engineering-skills` 的基线 `ecb395186b04f4529464dbe59dd172ddd8ce3183` 上编辑，使用 `powerx-home test` 将后端快照送至 `home-pc-ubuntu`。最终快照 SHA-256 为 `b130bd8cdca7c77e0245a4db4d7fa5e06f6191dca11b61b0ff1ab5584153addc`，包含其他开发差异，仅作隔离验证。

| XDocker 任务号 | 工具目录 | 结果 |
| --- | --- | --- |
| `ee1e643e08a94a0286659c9731f03f30` | `job.s3r1thjj` | W1 和业务路由定向回归通过 |
| `69b7bcb3f2dd413c8a2031566dc643f5` | `job.uae5xv8y` | 双仓合计与条件跳过通过 |
| `7640a77d021840598dadaef940a931a7` | `job.ebyrfzu0` | 并发、回执来源、撤权、超时、取消与写操作恢复通过 |
| `d3042515896a428eb9cd8cc9cc7a2066` | `job.za38v3bw` | 加入暂停恢复后的扩展回归通过。8 个包执行定向用例，HTTP 管理端 Workflow 包仅编译 |

最后一轮覆盖 shared、Workflow、Core 启动、Agent 启动、Skills、Agent、业务路由和 SPU 适配器。包含 W1、W2、V5 及 024 的商品状态、列表、委托、撤权和回执重放。SQLite 使用单连接，两个工具调用并发，数据库事务串行。尚未实测 PostgreSQL 多连接行锁竞争、跨进程崩溃恢复和真实插件对超时的响应。

2026-12-26 12:29（上海时间）核对，以上任务控制组均已退出，`/data/runtime/home-build-1000/` 下对应四处目录均已回收。未见相关测试进程、监听、容器挂载或临时卷。未新增服务、容器或数据库实例，未发布或切换 Home。

## Home 源码目录核对

2026-12-26 12:25（上海时间）只读检查。Git 公共目录为 `/data/workspace/X/PowerX/Core/PowerX/.git`。下表相对本地上游引用计算，未刷新远端。暂存、未暂存和未跟踪按文件计数。

| 应在位置和分支 | 实际位置和分支 | HEAD | 上游及领先 / 落后 | 暂存 / 未暂存 / 未跟踪 |
| --- | --- | --- | --- | --- |
| `/data/workspace/X/PowerX/Core/PowerX` · develop | 同路径 · 024-ai-engineering-skills | `d708a1c55079404f351d7b28dd7912476dae8fc3` | origin/024-ai-engineering-skills · 3 / 0 | 0 / 23 / 11 |
| `/data/worktrees/PowerX/024-ai-engineering-skills` · 024-ai-engineering-skills | `/data/worktrees/PowerX/develop` · develop | `8df61ec4a8240f843a39d9213a07da5e97ed6262` | origin/develop · 2 / 33 | 0 / 0 / 0 |

主仓和任务树分支位置互换。主仓有被忽略的依赖、缓存和 Finder 文件，CRM 开发后端只读挂载主仓 `backend/api/grpc/contracts`，另有文档开发服务路径引用。两树未发现 Git 锁。脚本和回退依赖需在整理前重新核对。此次未使用两树作为构建输入，未移动、切换或清理。

另行获得整理授权后，先保全两边独有提交、主仓改动和相关忽略文件，记录服务原挂载与版本，再将主仓恢复到 develop、功能分支归位到独立任务树。验收需复核提交、文件差异、契约挂载和服务可用性。失败按原登记路径、提交、工作区差异和挂载恢复。
