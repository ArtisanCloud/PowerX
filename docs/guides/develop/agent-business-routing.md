# 插件业务分发接入指南

在 Home 核对电商接入时，请先按[商品状态查询操作指南](../features/024-ai-engineering-skills/usecase-ecommerce-product-status.md#check-now)查看实际菜单和可用智能体。电商开发与 Core 接入人员请按[电商开发交接单](ecommerce-spu-status-handoff.md)核对五份样例与分工。下文的打样插件与电商插件使用不同的测试数据。

## 1. 功能背景与目标

本指南用「查询打样进度」演示如何让业务按钮和自然语言选中同一查询，并用真实查询结果核对答复。**Core 已实现受信任的内部注册和执行入口。当前可在 Home 隔离验证，尚无插件路由上传接口，现有插件会话接口不接受动作输入。**

电商首个 Skill 有单独的 [Root 预检和首次登记步骤](ecommerce-spu-status-core.md)。管理员只能核对已安装的固定版本与提交审核摘要。该入口不接收自定义路由或业务请求。

<a id="business-replies"></a>

### 如何报告空结果和无法核验的记录

1. 继续复用领域智能体。新增查询时单独登记 Skill、只读能力和路由，逐项授权。插件提供业务事实和允许公开的枚举，Core 确定用户可见的结论、追问和下一步。
2. 仅当目标是只读查询、已完成授权检查、查询成功且确实没有匹配记录时，可使用保留值 `empty_result`。在能力的 `policy.routing.public_values` 中显式登记该值与公开标签，保留原有映射。由原适配器返回匹配本次操作、租户、对象和有效回执引用的 `value`。接口若有自己的严格值域，还须先同步适配器及合同。只改提示词或在返回文本中写“无数据”均无效。
3. 未找到、不可见和无法唯一确认需要合并保护的单品，继续走对象核验拒绝。查询未执行、超时、无授权、版本失效及回执缺失都不能填 `empty_result`。不要用空结果驱动后续写入。不要把内部错误文本、跳转链接、执行指令或授权字段传给会话。
4. 以隔离租户验证三个分支。已核验的空查询应为 `completed / routing.empty_result`，受保护对象应为 `blocked / routing.object_denied`，回执不可信应为 `unknown / routing.reconciliation_required`。分别检查历史、重放和实际业务读取次数。参见[回复合同](../../../specs/024-ai-engineering-skills/contracts/business-routing-contract.md#business-reply)和[浏览器流程](../features/024-ai-engineering-skills/usecase-business-replies.md)。

## 2. 角色与适用范围

按[插件领域智能体规范](agent-skill-tool-boundaries.md#domain-agent)，同一环境和租户中的一个业务插件默认维护一个通用托管 Agent。新增任务优先在原 UUID 下[扩展 Skill 列表](plugin_agent_skill_bridge.md#domain-binding)，按需增加路由和逐项授权。只有受众、会话、权限、审批或数据确需隔离时才增加独立智能体。

插件开发者提供查询 Skill 和只读 Handler，Framework 维护者对齐同步及会话客户端，Core 负责授权、规划和追踪。QA 仅使用隔离租户、测试对象和无真实副作用的服务。下文是一条接入链的分段核对。

## 3. 整体架构与模块关系

Framework 021 的 Go SDK 与 Core 024 已按下图完成隔离联测。受信任的宿主审核声明并注册，插件后端独立发起会话。样品表和插件安装记录均为进程内测试数据。[T219](../../../specs/024-ai-engineering-skills/business-routing-acceptance.md#routing-live) 另用两款专用原生插件核验实际安装、停用、升级、回滚和卸载。

```mermaid
flowchart LR
  A[插件后端] -->|提交声明供审核| B[Framework 预检]
  B -->|宿主核准范围和摘要| C[Core 内部注册]
  A -->|已认证的会话请求| D[Core Session]
  C --> E[Runtime 读取有效定义]
  D --> E
  H[可信动作消费者] -->|结构化按钮动作| E
  E -->|目标已授权| F[插件业务 Handler]
  F -->|真实回执| E
  E -->|可见结果| A
```

## 4. 核心流程

```mermaid
flowchart TD
  A[准备插件查询定义] --> B[同步 Skill 和插件托管 Agent]
  B --> C{同一插件能创建 Session 吗}
  C -->|不能| D[核对归属、状态和 STS 授权]
  D --> B
  C -->|可以| E[基线通过]
  E --> F[离线预检路由包和依赖]
  F -->|失败| G[保留原绑定并修正定义]
  G --> F
  F -->|通过| H[Core 隔离注册并对照两个入口的查询回执]
```

## 5. 跨角色协作流程

```mermaid
flowchart LR
  subgraph Plugin[业务插件]
    A[声明动作和 Skill]
    B[按客户归属查询]
  end
  subgraph Framework[Framework 021]
    C[解析定义与同步]
    D[保存 UUID 和版本]
  end
  subgraph Core[PowerX 024]
    E[核对受管 Agent 并注册路由]
    F[解析业务目标并复核权限]
    G[验证回执并记录 Trace]
  end
  A --> C --> E
  E -->|返回同步结果| D
  D -->|会话请求| F
  F -->|已授权查询| B
  B -->|返回业务证据| G
  G -->|返回可见结果| D
```

## 6. 前置条件与依赖

- 插件已在测试租户启用，已发布查询能力、有可运行的 Skill 和已授权的测试客户。用另一个无访问权的客户验证拒绝路径。
- Skill 和受管 Agent 同步分别核对 `_scope.plugin.skill_registry.sync` 和 `_scope.plugin.agent_registry.sync`。两项权限均不允许发布路由。路由发布由受信任的 Core 管理上下文执行，管理界面使用用户 JWT 与 RBAC。
- 正式插件 Session 使用该插件的有效 STS 服务身份。会话管理、取消调用需要 `com.corex.agent.session.manage`。发起调用同时需要该权限和 `com.corex.agent.invoke`。不要将 Gateway API Key 或人工会话当作插件 Session。
- 路由 v1 暂无已交付的开关或同步端点。准备定义时以[合同中的完整示例](../../../specs/024-ai-engineering-skills/contracts/business-routing-contract.md#example)为准。

## 7. 操作步骤

### 7.1 核对现有注册和页面

以下示例使用开发环境 `dev`，创建时的 `env` 与后续请求的查询参数需保持一致。

| 动作与入口 | 预期 | 失败处理 |
| --- | --- | --- |
| 插件后端按 [Bridge 指南](plugin_agent_skill_bridge.md) 发布能力并通过 `POST /api/v1/admin/skills/plugin-registry/{skillId}/sync` 同步 Skill | 路径 ID 与正文 `skill_id` 一致，记录返回的 `powerx_skill_id`，再检查本租户的已发布定义与可运行修订 | 查同步权限及正文的 `capability`、`executor.type`、`executor.capability`、`executor.prepare_capability` 和 `executor.action_map` |
| 经授权代理调用 `POST /api/v1/admin/agents`，带 `key`、`name`、`env`、`ownerPluginId`、`managedByPlugin: true`、`skillIds`，先使用 `status: draft` | 同步前核准权限变化，草稿也可能写入授权。记录返回的 Agent UUID 和同步状态 | 出错先查是否已创建部分记录，已有 UUID 走 `PATCH /api/v1/admin/agents/{uuid}?env=dev` 更新 |
| 管理员在 `/settings/ai/agents` 核对归属和绑定，检查 `GET /api/v1/admin/agents/{uuid}/grants?env=dev`，确认权限后调用 `POST /api/v1/admin/agents/{uuid}/enable?env=dev` | 回读状态为 `active`，所属插件与会话主体一致 | 发现额外能力立即停止启用，核对同插件授权路径 |
| 需要人工对照时，在上述管理页点击「新建智能体」，按[单 Agent 验收指南](../features/024-ai-engineering-skills/guide.md#page-test)创建独立测试记录 | 能在 `/agent/sessions` 选中该记录 | 查环境和租户。人工记录不能替代下步的插件托管 Agent |

### 7.2 核对插件会话

在已授权的隔离联调环境中由后端使用 `CORE_BASE`（不含 `/api/v1`）、短期 `PLUGIN_STS` 和已同步的 `AGENT_UUID`。以下命令会创建测试会话，不触发模型推理。不要开启 shell 调试输出或记录令牌。

```sh
curl --fail-with-body --silent --show-error \
  -H "Authorization: Bearer $PLUGIN_STS" \
  -H 'Content-Type: application/json' \
  --data "{\"agent_uuid\":\"$AGENT_UUID\"}" \
  "$CORE_BASE/api/v1/tenant/agent/sessions"
```

成功返回 HTTP 201，数据片段如下，UUID 仅作示意。

```json
{"data":{"session_uuid":"74a0294c-b5cd-47ca-bb17-b56870b667aa","agent_uuid":"234acf3b-ea31-4cb3-a3ef-100000000001"}}
```

按[Session OpenAPI](../../../specs/007-integration-gateway-and-mcp/contracts/agent-session.http-openapi.yaml)追加用户消息，使用返回的 `message_uuid` 发起 Invocation。分别绑定幂等键。事件断开只续订已有 Invocation。授权失败先核对环境、主体、归属和启用状态，不能把租户或插件身份塞进请求头。

### 7.3 隔离基线

在 PowerX 工作区使用既有 Home 隔离测试入口。以下命令仅用于已可用且获准的开发环境，启动既有 Go 测试，不启动或切换共享实例。

```sh
powerx-home test -count=1 -v -run 'TestInvocationIdempotencyDisconnectAndCancel|TestApprovalGateRequiresTrustedEvidenceForApprovedCapability' ./internal/service/agent_session ./internal/server/agent/runtime
```

日志应同时出现两个具名用例的 `PASS`。若无匹配或失败，核对快照和包路径。这两个用例只证明已有行为。正式联调再按 `trace_id` 对照执行回执及 `/agent/traces` 中有权限查看的记录。

按 [024 离线校验步骤](../../../specs/024-ai-engineering-skills/quickstart.md#routing-offline)核对路由包、示例决定和拒绝用例。[Core 校验包](../../../backend/pkg/corex/agent/routing/)要求由宿主提供明确授权的依赖目录，单独预检不会创建绑定或授予调用权。

<a id="core-routing"></a>

### 7.4 在 Core 中验证注册、判断与执行

1. 在 Mac 的 Core 仓库执行下列 Home 隔离测试。用例自行准备临时数据，并在进程退出时释放，无需先完成 7.1 和 7.2。

```sh
powerx-home test -count=1 -race -v -run '^(TestBusinessRoutingPublishedCapabilityRead|TestResolverRevalidatesAfterSelection|TestConditionsConfirmationUnknownAndReplay|TestBusinessRuntimeSyncAndWorkerDenials)$' ./internal/server/agent/bootstrap ./internal/service/agent_routing ./internal/server/agent/runtime
```

2. 核对四个具名用例都通过。[打样查询](../../../backend/internal/server/agent/bootstrap/routing_host_test.go)使用同一租户、Agent 和样品。按钮和自然语言各查询一次，都返回「样品就绪」。改变物理端点或撤权后，查询计数保持 2。若选择被阻断，先核对来源、在用版本、发布记录、租户登记、Agent 精确权限和对象归属。
3. 对照 `CapabilityRecord.Policy.business_routing`。以下是测试中的只读目标配置片段。无参数目标也要显式提供空对象 `fields`。`annotations.risk_level` 必须已知，实际风险取各层上界。发布记录还需声明同一个权限码、可供 Agent 使用，并具备唯一、固定的 `core_internal`、`core://`、`INVOKE`、`service_actor`、`tenant` 绑定。当前宿主只适配有正式映射的 Capability，不支持直接透传 HTTP 或以其它执行器代替。

```json
{
  "version": 1,
  "role": "target",
  "permission_code": "com.example.craft.sample:read",
  "minimum": {"effect": "read", "risk": "low", "approval": false, "confirmation": false},
  "fields": {"sample": {"type": "uuid", "required": true}},
  "public_values": {"ready": "样品就绪", "pending": "制作中"}
}
```

4. 使用 `agent.GetAgentManager().BusinessRouting()` 返回的路由器，在 Core 内通过 `router.Registry().Publish(ctx, scope, source, expected, document)` 注册。当前内部注册入口要求管理员具有 root 权限及该 Agent 的访问权，运行上下文提供租户与环境。插件来源使用真实安装 UUID 和完整插件命名空间，版本须与启用实例相符。首次使用 `expected = 0`，后续变更使用返回的 `Generation`。`document` 是 v1 路由包 JSON，与上面的能力配置分开。修订冲突请回读当前绑定并核对来源，不要盲目覆盖。

   **同一插件扩展多条路由**　每个来源命名空间指向一个生效修订。使用同一个 Agent、来源和安装标识，把需要保留的旧路由及新路由一起放进 `routes`，使用更高修订号和已回读的 `Generation` 发布。只提交新增项会让原路由在新请求中消失。逐项检查动作 ID、目标及所有辅助能力的独立授权。某目标不可用时，依赖它的路由不能进入候选，仍有权限的独立路由应继续可用。

5. 按钮适配器在受理前调用 `runtime.ContextWithBusinessAction`，仅传 `action` 和 `inputs`。自然语言从当前可见候选中选择。两种入口经同一套目标、确认和审批校验。样本固定模型输出，真实模型效果需另行评估。声明 `role=resolver` 时必须绑定只读 `evidence_capability_id`，每个选项的输入字段和对象要求须与判断能力一致。需要对象校验时提供 `inspect_capability_id`，写入与外发还必须提供 `receipt_capability_id`。三个辅助能力须各自获准并固定为 `inspect`、`evidence`、`receipt` 对应的只读角色。
6. 核对 `routing.goal.*` 和 `routing.reply.*`。只有具备可信业务回执的目标才计作完成。待确认时由原用户针对确切任务和版本操作，待审批时由独立审批人决定。`routing.user_required` 表示当前只有服务凭据。`unknown` 时使用 `Router.Reconcile` 按原编号核对，禁止再次发送写入请求。详见[复验步骤](../../../specs/024-ai-engineering-skills/quickstart.md#routing-runtime)。

<a id="framework-routing"></a>

### 7.5 复验 Framework 021 打样样例

Framework 代码在 Home 的 PowerXPlugin 仓库，分支 `025-framework-business-regression`。从 `docs/guides/features/021-powerx-agent-skill-bridge/guide.md` 进入。`tests/acceptance/agent-routing/README.md` 记录固定提交、复验命令和八组回执。Core 侧可直接按[跨仓复验步骤](../../../specs/024-ai-engineering-skills/business-routing-acceptance.md#framework-021)执行。

1. 在 `framework/backend/go/runtime/agent/routing/examples/craft/` 查看 `routing.yaml`。以宿主授权目录调用 `craft.Load`，核对动作与目标。样例直接查询 `com.example.craft.sample.read`，完整合同还包含 Skill 和只读判断分支。
2. 宿主按启动模式用 `agent.WithRouting` 注入受信任的注册适配器。`craft.Sync` 先检查范围、修订和摘要，至多按预期代次发布一次，再回读绑定及租户覆盖。响应丢失时只核对现状。插件服务身份不能执行管理发布。
3. 在服务端用 `NewRuntimeSessions` 接入进程 STS，将会话实现传给 `agent.WithSessions`。`craft.Ask` 复用同一轮次的幂等键。`craft.Await` 处理原会话事件和 031 事件，以原调用回读终态及结构化回复。按钮经 `craft.Action` 交给可信消费者。现有 Session v1 不接收按钮动作。
4. local 和 delegated 分别验证启动适配器。跨仓用例将两种实现都接到经过鉴权的进程内 Core，核对同插件与供应商的回执。Skeleton 页面代理未在本轮接入持久化事件。

<a id="routing-rebind"></a>

### 7.6 升级或回滚插件后恢复路由

1. 先核对当前租户的启用实例、成功安装 UUID、`installed_revision`、包摘要、发布者、Agent 的显式授权和租户限制。保留可验证的旧包。按插件管理流程处理活跃租户后才能替换安装。
2. 只更换目标插件时，来源不变。为新依赖发布更高的路由修订。只停用再启用原安装时，新请求可使用原绑定。已排队的任务仍被拒绝。结果未知的操作先核对原回执，切勿改用新身份重发。
3. 来源插件产生新安装 UUID 时，受信任的 Core 管理员先调用 `registry.Disable(ctx, scope, previous, generation)`，然后用返回的代次调用 `registry.RebindPluginInstallation(ctx, scope, previous, next, disabled.Generation, document)`。旧来源必须完全匹配，两个来源须为同一插件的不同安装。此操作重新检查依赖和授权，保留租户覆盖。失败时原绑定保持停用，先检查原因并回读代次。插件 STS 无权交接绑定。
4. 恢复旧制品时同样核对实际安装 UUID。新安装须走交接流程。回读授权、绑定和覆盖，分别以新文本和受信任动作查询测试对象，核对操作号、回执、Trace 与业务计数。流程及证据见 [T219](../../../specs/024-ai-engineering-skills/business-routing-acceptance.md#routing-live)。

## 8. 预期结果与验收标准

将 [T218 的隔离结果](../../../specs/024-ai-engineering-skills/business-routing-acceptance.md#framework-021)作为对照。在获准的真实插件环境中，按 [T219 验收记录](../../../specs/024-ai-engineering-skills/business-routing-acceptance.md#routing-live)核对下列条件。

- 「我的样品做到哪一步了」与绑定动作选择同一查询目标。两个入口均核对真实对象归属，结果与插件回执相符。
- 租户 B 的客户或同插件未获查询权的 Agent 都不能读取租户 A 的样品。候选列表、Trace 和错误消息也不暴露其详情。
- 故意发布一个同时包含 `target` 和 `resolver` 的定义，预期拒绝且旧修订仍可用。撤权后恢复旧任务，预期阻断。

<a id="domain-checks"></a>

**通用智能体验证**　2026-12-19 在 Home 以 Core 测试提交 `124f6eb6` 运行 18 个定向用例。使用内存 SQLite 和测试替身，当时尚未接入真实电商。2026-12-20 使用电商处理代码的记录见[隔离联调](../../../specs/024-ai-engineering-skills/ecommerce-spu-status-acceptance.md)。复查新增用例可在 Mac 的 Core 仓库用已登记的 Home 入口执行以下命令。

```sh
powerx-home test --ref 124f6eb6fcb1b8ae3d3e9c96265cd960a01ff9af -- -race -vet=all -v -run '^TestPluginAgent(MultipleSkillsAndIndependentGrants|SkillDependencyLimits|MultipleRoutesFilterUnavailableTarget)$' ./internal/service/agent ./internal/service/agent_routing
```

- [绑定与授权](../../../backend/internal/service/agent/plugin_registry_grants_test.go)覆盖同一插件托管 Agent 增加两项不同 Skill、去重、同步失败回滚、撤下一项、手工禁用优先和未授权的写能力。分别可用的两个主工具放进同一 `capability` 修订会被拒绝，服务身份也不能代替用户态工具授权。
- [业务路由](../../../backend/internal/service/agent_routing/router_test.go)覆盖同一 Agent 和同一来源的两个路由。一个目标不可用后，相关动作被阻断，独立查询仍通过。两组测试分开验证，真实插件接通后仍需在相同的测试租户及智能体 UUID 下完成第 8 节。

## 9. 代码实现映射

以下路径相对 `backend/internal/`，列出接入点及需核对的实现。

| 检查项 | 代码路径 |
| --- | --- |
| 注册、归属和绑定 | `transport/http/admin/agent/agent_handler.go`、`transport/http/admin/skills/routes.go` |
| 权限范围 | `service/agent/agent_service.go`、`service/agent_authz/service.go` |
| 插件会话 | `transport/http/openapi/agent_session/handler.go`、`service/agent_session/service.go` |
| 规划和审批 | `server/agent/runtime/invoke_plan_builder.go`、`server/agent/runtime/approval.go` |
| 路由注册、依赖和授权复核 | `service/agent_routing/registry.go`、`server/agent/bootstrap/routing_directory.go` |
| 宿主调用和证据 | `server/agent/bootstrap/routing_host.go`、`service/capability_registry/routing_invocation.go` |
| Worker 与业务回执 | `server/agent/runtime/manager_task_invoker.go`、`service/agent_routing/execute.go` |
| 回复与事件 | `server/agent/runtime/business_reply.go`、`server/agent/runtime/business_routing.go`、`service/agent_run/wait_events.go` |

## 10. 常见问题与排障

创建成功却无法执行时，先核对 `ownerPluginId` 和 `active`。通用 `agents/instantiate` 创建路径未按插件托管路径填入所有权。只绑定查询 Skill 仍出现写能力时，核对 `ReplacePluginRegistryGrantsFromSkills` 和 `baselineGrantAllowed`，暂停该 Agent 的业务写入验收。

## 11. 回滚与风险控制

注册失败保留上一绑定。受信任的 Core 管理调用方可用 `Registry.Disable` 停用来源，或用 `Registry.Activate` 和当前代次显式切回可用旧修订。停用后再启用不会恢复旧任务的执行权。保留原始记录和 Trace，单独处理已发生的业务操作。未知副作用先核对业务回执，禁止重复提交。严禁将本指南中的路由样例直接作为现有会话请求。

## 12. 变更记录

2026-12-19 · Core Agent · 明确同一插件的多 Skill 和多路由扩展步骤，以及目标独立授权要求。

2026-12-18 · Core Agent · 补充 T219 的插件启用身份、安装交接、租户授权及旧任务处理。

2026-12-18 · Core 与 Framework Agent · 记录 T218 双模式、跨插件和持久化恢复联测。明确注册身份和会话权限。

2026-12-18 · Core Agent · v1 隔离实现。补充精确授权、固定能力绑定、执行与回执对账，明确 Framework 和真实插件的验收边界。

2026-12-17 · Core Agent 设计与插件接入团队 · v1 提案。新增注册基线、Framework 021 交接和隔离验收说明。
