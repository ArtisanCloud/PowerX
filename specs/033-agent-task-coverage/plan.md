# 033 实施计划

**阶段**　P0 已完成[只读预检与样本回归](preflight-acceptance.md)。T004 已完成[定义往返隔离验收](skill-coverage-acceptance.md)。T005 已完成 [W1 双入口隔离验收](workflow-skill-acceptance.md)。T006 已完成 [W2 多步编排与恢复隔离验收](workflow-plan-acceptance.md)。P1 已完成 [T007 需求记录和跨轮修订隔离验收](requirement-intake-acceptance.md)和 [T008 需求与执行步骤隔离验收](requirement-binding-acceptance.md)。已完成 [T009 电商双 Skill 隔离对照](query-policy-acceptance.md)和 [T010 使用证据与 A1 隔离验收](requirement-verification-acceptance.md)。[T011 回复与恢复隔离验收](reply-recovery-acceptance.md)已通过。[T012 两类视图](coverage-view-acceptance.md)已在 Home 隔离验证。下一项为 T013 联合验收。以[规格](spec.md)定义行为，以[合同草案](contracts/requirement-coverage.md)讨论整体语义，以[任务清单](tasks.md)跟踪实现。

## 1. 可复用基础与差距

2026-12-25 源码核对基线为 Mac Core `024-ai-engineering-skills` 的 `2667416e` 工作区、Home Core `d708a1c5` 工作区和 Home Framework `00819724` 工作区，均有其他开发差异。所查 Home Core 源码的 024 任务记录到 T209，Mac 有 T210～T226 业务分发和电商接入记录。以下 Core 路径以 Mac 为准。仓库 HEAD、开发挂载和运行版本须分别核对。历史电商验收见 [024 记录](../024-ai-engineering-skills/ecommerce-spu-list-acceptance.md)。

| 核对点 | 已有基础 | 033 要补的部分 |
| --- | --- | --- |
| 插件定义 | Framework 的 `framework/backend/go/runtime/skills/manifest.go` 已有 Slot 标签、输入输出、动作、Prepare 和状态。Skeleton 的 `internal/skills/package_loader.go` 读取目录包 | 扩展参数来源、单位、消费者与条件。同步核对 SDK、Skeleton、模板、加载器和旧包行为 |
| Core 导入与修订 | [插件桥接](../../backend/internal/service/skills/plugin_bridge.go)和[清单归一化](../../backend/internal/service/skills/manifest_parser.go)传递特定字段。[定义服务](../../backend/internal/service/skills/definition_service.go)已有草稿、修订和发布 | 验证从包到同步、归一化、发布、回读的完整往返。发布摘要覆盖新增定义，避免字段静默丢失 |
| 执行与权限 | [依赖预检](../../backend/internal/service/skills/dependency_preflight.go)区分发布、绑定、执行。[V5 能力执行器](../../backend/internal/service/skills/executor_capability_v5.go)只接受固定单工具 | 单工具限制保留。组合采用受控节点图，每个节点固定依赖并分别核验用户、Agent、租户、对象及调用身份 |
| Workflow | [节点目录](../../backend/internal/service/workflow/node_catalog.go)已有 Skill、能力等节点。[Workflow 适配器](../../backend/internal/service/skills/workflow_skill.go)与 [Agent 装配](../../backend/internal/server/agent/bootstrap/init.go)共用[租户修订执行入口](../../backend/internal/service/skills/definition_invoke_service.go) | W1 已验证固定修订、重新授权、回执和专用路由阻断。W2 已验证同一智能体的数值映射、并发汇合、条件跳过、撤权、超时重试和取消。写操作由原业务路由核对回执 |
| 业务路由 | [候选选择](../../backend/internal/service/agent_routing/router.go)、[目标规划](../../backend/internal/service/agent_routing/planner.go)、[执行与对账](../../backend/internal/service/agent_routing/execute.go)已有多目标和条件依赖 | T007 在候选选择前保存消息位置与修订，复用计划 JSON 和[单字段追问](../../backend/internal/service/agent_routing/clarification.go)。T008 已在 Core 路由接入需求与节点的校验。T009 对两项电商查询使用声明和旧判断双重检查，沿用单一执行路径。T011 在记录执行结果前按原操作号核对写入和外发回执，历史回读只还原当时的回复 |
| 业务专属逻辑 | [商品范围判断](../../backend/internal/service/agent_routing/product_list.go)、[固定绑定校验](../../backend/internal/service/skills/routed_tool.go)和[回复](../../backend/internal/server/agent/runtime/business_reply.go)含 SPU 具体逻辑 | 逐步将排序、筛选、参数适用性迁入经审核的插件声明和只读校验。保留固定实现、包版本、对象与回执检查，验证等价后再切换 |
| 规则与结果 | [计算策略](../../backend/pkg/corex/agent/evidence/policy.go)已有公式与缺失操作数。[V5 报告](../../backend/pkg/corex/agent/evidence/report_v5.go)有计算依据、冲突及缺口。[路由状态](../../backend/internal/service/agent_routing/state.go)有按目标的回执与公开投影 | 按原始需求逐项关联两类证据。分别验证已使用、未使用、无法核验。保持原报告语义，不能从业务回复文本反推执行 |
| 领域对象 | [资源类型](../../backend/internal/service/metadata/resource_type_service.go)和[引用服务](../../backend/internal/service/metadata/reference_service.go)已有治理机制 | 复用 029 的类型及引用。由对象所属插件提供有权限约束的字段、关系、版本与对象校验，不在 Core 复制行业业务表 |

## 2. 落地顺序与交付边界

| 阶段 | 核心交付 | 通过后才可进入下一步的依据 |
| --- | --- | --- |
| P0 统一定义 | 固定需求来源与引用语义、定义往返、只读预检、Workflow 调用修复和显式多步计划 | 三领域样本可表示，未匹配项保留，W1 两入口的版本、授权和实际回执一致 |
| P1 覆盖与核验 | 规划前检查、依赖阻断、执行后核验、自然回复、恢复及脱敏分析 | E1/E2、S1/S2、A1、W1 正反例通过。拒绝用假排名、未批准通知或无证据的算法声明代替结果 |
| P2 受控配置 | 扩展草稿、规则、方案、比较、计量、回退 | A2 和 G1 的方案部分通过。无模型路径实测，跨项目隔离和版本漂移有证据 |
| P3 Skill 复用 | 脱敏草稿、验证样本、企业库及独立分发评审 | G1 的模板部分通过。目标租户独立检查依赖与授权，分发另行验收 |

**第一个可交付增量**　用当前电商查询和合成需求，给「最近更新十件」与「近 30 天销量前十」生成两份只读覆盖判断。前者在具备授权和明确依赖时可进入原计划，后者保留所有限制并阻断错误的排名。此步只做判断，不能发起商品查询、自动授权或新增销售接口。随后把同一判断机制用于 SCRM 和 Airside 合同样本，避免 Core 按业务文本继续增加分支。

## 3. 工程与接口安排

- 在现有 `corex.agent` 域内关联业务任务、需求修订、计划和核验结果。纯校验逻辑独立于模型、HTTP 和数据库。由 `agent_routing`、`skills`、`workflow`、`agent/runtime` 各自调用。Runtime 只接受可信引用和经预检的映射。
- 复用 031 运行快照、受控事件及归档，声明活动期与终态的读取权限、保留期和缺失行为。首个只读增量采用进程内合同和合成样本，不要求新增表或公开服务。长期方案与草稿若需持久化，先明确对象归属、数据模型、迁移和回退方案。
- 需要外部读写时同步设计 REST 与 gRPC。REST 设计存放在本规格的 `contracts/http-openapi.yaml`，gRPC 权威源在 `backend/api/grpc/contracts/powerx/agent/`，生成物在 `backend/api/grpc/gen/go/`。这些是后续交付路径。对应 DTO、Service、HTTP/gRPC Handler、鉴权、依赖注入和合同测试按[工程约定](../../.specify/memory/constitution.md)实施。现有插件 Session 不接收任意动作或任意执行地址。
- 管理端沿用现有会话、历史和追踪入口。默认呈现结果、实际范围、阻碍及一个下一步，详情按需查看。配置、评审和运行分区，切换保留草稿与上下文。复用 SSE/WS，断线后按游标恢复。桌面和窄屏检查首次进入、历史、异常和恢复。
- 对新消费者先做协议兼容测试，再更新 Framework SDK 与模板，最后逐插件声明并验收。Core 负责本规格和治理实现。Framework、ECommerce、SCRM、Airside 的变更由各项目独立评审和交付。测试样本通过不能代替真实插件接入。

## 4. 风险与回退

- **旧版加载器丢失约束**　新语义要求显式版本协商，无法满足时拒绝新定义生效。保留旧发布及审计依据，旧证据不补造。
- **错误放宽执行范围**　先只读比较新旧判定，发现新路径扩大授权、缺少固定绑定或遗漏用户条件时阻断。保留旧版安全检查，等价验证通过再按类型迁移。
- **调用中途变更**　停用、撤权、规则变更和审批过期均在实际调用前复核。已发生但回执不明的写入先对账。恢复旧定义不能撤销已经发生的外发。
- **新版本异常**　停止新定义受理，恢复上一个仍满足当前权限与版本约束的修订。旧定义不能满足当前要求时明确阻断。历史按原版本回读，未完成运行按原操作身份处理。
- **发布判断**　分别记录样本、隔离回归、真实入口、模型计量、插件版本、未验收项及回退结果。按 [Home 更新约定](../../docs/ops/home-development-and-release.md)执行后续开发与验收。本次文档不触发构建、迁移、发布或业务操作。
