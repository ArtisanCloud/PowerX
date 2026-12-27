# 024 · 业务任务分发合同 v1

**2026-12-18 · v1 合同与 Core 隔离运行时。** 本文约束 Core、Framework 和插件间的语义。字段与类型由下表的 JSON Schema 约束。架构与场景见[主设计](../../../docs/plan/ai_engineering/agent/agent_business_task_routing.md)。[Core 校验包](../../../backend/pkg/corex/agent/routing/)提供解析、发布预检和单目标决定核对。单独校验不产生授权、绑定、审批或业务调用。[Core 注册与执行](../../../backend/internal/service/agent_routing/)使用同版合同。[Framework 021](../business-routing-acceptance.md#framework-021) 已对齐三份 Schema、受信任的同步端口、进程 STS 会话与动作样例。v1 未开放插件自助发布或外部按钮传输。

| 边界 | 输入 / 输出 | 权威方 |
| --- | --- | --- |
| 注册 | [业务路由包](business-routing.v1.schema.json)，YAML 解析为 JSON 后校验 | 插件提供定义，Core 发布 |
| 业务判断 | 路由包 `$defs/resolver_result` | 只读 Capability 返回受限选项 |
| 策略 | [RoutingPolicy](routing-policy.v1.schema.json) | 插件声明最低要求，Core 合并 |
| 规划 | [RoutingDecision](routing-decision.v1.schema.json)，每个子目标一份 | 仅 Core 可生成可供规划使用的决定 |
| 会话展示 | [BusinessReply](business-reply.v1.schema.json)，可选的[业务回复说明](#business-reply) | 由 Core 从已核验的业务目标生成，只读输出 |

使用 JSON Schema Draft 2020-12，开启 UUID 格式断言。各 `$id` 是离线标识，校验器必须按 `$id` 预装同版文件。禁止联网取引用、加载 YAML 自定义标签或接受重复键。`v1` 表示合同主版本，`revision` 表示定义修订号。未声明字段、未知版本和错误类型均拒绝。禁止把缺失的确认、审批字段解释为 `false`。

<a id="example"></a>

## 1. 可对照的完整示例

以下逻辑 ID 仅用于隔离样例。打样进度用静态目标，打样变更申请用只读判断能力识别是否需要转审核。

```yaml
api_version: powerx.routing/v1
namespace: com.example.craft
revision: 7
categories:
  - id: com.example.craft.sample_review
    extends: collaboration_request
    name: 打样变更申请
routes:
  - id: com.example.craft.progress
    category: fact_query
    description: 查询当前客户的打样进度
    actions: [com.example.craft.progress.open]
    examples: [我的样品做到哪一步了]
    target: {type: skill, id: com.example.craft.sample-query}
    policy: {effect: read, risk: low, confirmation: false, approval: false}
  - id: com.example.craft.change
    category: com.example.craft.sample_review
    description: 根据打样状态准备变更申请
    examples: [帮我提交打样变更申请]
    resolver:
      capability_id: com.example.craft.change.resolve
      choices:
        standard: {type: skill, id: com.example.craft.change-request}
        review: {type: workflow, id: com.example.craft.review-request}
    policy: {effect: write, risk: medium, confirmation: true, approval: false}
```

假定 `review` 目标的能力合同要求高风险人工审批，Core 收到可信证据后产生如下决定。这里的 `approval: true` 表示需要审批，不能充当批准凭证。

```json
{
  "contract_version": 1,
  "outcome": "selected",
  "reason_code": "production_started",
  "route_id": "com.example.craft.change",
  "revision": 7,
  "category": "com.example.craft.sample_review",
  "target": {"type": "workflow", "id": "com.example.craft.review-request"},
  "policy": {"effect": "write", "risk": "high", "confirmation": true, "approval": true},
  "resolver_result": {
    "choice": "review",
    "reason_code": "production_started",
    "evidence_ref": "234acf3b-ea31-4cb3-a3ef-100000000001"
  }
}
```

以下是独立的非执行决定。不得附带目标、策略或 Resolver 输出。

```json
{"contract_version":1,"outcome":"clarify","reason_code":"routing.ambiguous"}
```

## 2. 发布约束

1. 包的 `namespace` 由注册方证明归属。插件的分类、路由和动作 ID 必须以完整 `namespace.` 为前缀。平台根分类由受控目录维护。重复 ID、未知父级、循环继承、未授权的跨来源引用、同一有效范围的重复动作一律拒绝。
2. `actions` 标识确定性入口，`examples` 标识自然语言候选。仅有动作的定义不参与文本召回。至少提供一种入口。精确动作不命中返回 `blocked`。客户端仅可提交已注册动作和已声明的业务参数，主体、租户、权限及目标从可信上下文和已发布快照解析。
3. `target` 和 `resolver` 恰选一个。`target.id` 是注册表逻辑键，发布时解析为有权使用的具体资源和版本。实例、业务对象和回执跨域引用使用 UUID。禁止裸地址、脚本、透传请求头和自定义 HTTP 调用模板。`response` 使用平台回复策略，`knowledge` 使用受控检索，其他类型映射到已有执行方式。缺少映射时拒绝发布。
4. `resolver.capability_id` 必须解析到授权的只读能力。`choices` 的每个目标均要预检。判断能力不可递归触发分发。每个子目标在一次计划修订内至多调用一次，受整轮预算、能力超时和返回体上限约束。
5. Core 按环境、租户、来源、归属与命名空间保存不可变修订。同版本同内容重复同步返回原结果。同版本不同内容拒绝覆盖。摘要使用经严格解析、字段顺序规范化的 JSON，保留数组顺序。依赖校验、绑定和生效指针切换必须一致。停用或撤权立即对后续执行生效。

## 3. 决策和授权

- 先校验会话和作用域，再筛选可见候选。`selected` 要与当前子目标的可信快照逐项相符。静态路由不得含 `resolver_result`。动态路由必须带该结果，`choice` 必须存在于已发布选项中，`target` 必须等于被选项。Core 核验证据归属、有效期、对象版本和调用关联。仅有 UUID 或模型输出不能证明判断有效。
- `policy.effect` 依次为无业务动作、读取、变更、对外副作用。v1 按 `none < read < write < external` 取保守上界。外发并写入的目标仍需同时满足两个动作的约束。只读分类禁止变更或外发，不能通过提高风险等级改变分类边界。
- `risk` 按 `low < medium < high < critical` 取上界。每项确认及审批要求做逻辑或。平台、租户、父类、路由、Agent、真实能力、业务对象的限制都要满足。拒绝优先。风险未知、元数据缺失或冲突无法安全合并时阻断。权限检查和风险审核相互独立。
- 决策仅供 Planner 选取目标。每次实际调用前重新校验授权、业务条件和独立的可信确认/审批记录。Worker、恢复、委派、重试使用同一规则。调用结果不确定则隔离对账，禁止自动补发写请求。
- `clarify` 表示有歧义或缺输入，`blocked` 表示策略拒绝或依赖故障，`no_match` 仅用于无候选的自然语言。三者均不产生业务执行权。具体缺参字段归属 SkillState；对外只公开脱敏的原因和允许用户采取的操作。

## 4. 宿主和传输边界

### 4.1 版本与兼容矩阵

| 边界 | 本版约定 | 兼容与拒绝行为 |
| --- | --- | --- |
| 定义文件 → Core | `api_version: powerx.routing/v1`，独立的正整数 `revision`。注册传输使用 UTF-8 JSON，YAML 只作定义文件输入 | 只接受单文档、字符串键及 JSON 兼容的标量。拒绝别名、锚点、合并键、自定义标签、重复键和尾随内容 |
| Resolver → Core | 引用路由包 v1 的 `$defs/resolver_result`，独立 JSON 返回体最多 8 KiB。判断能力版本单独固定 | 不从结果接收目标、身份、地址、审批或策略。超时或无可信回执时不得生成可用证据 |
| Core → Planner | `contract_version: 1`，内联 v1 策略。每个子目标一个决定，目标版本由可信快照持有 | 只接受与快照相符的 `selected`。其他结果仅用于澄清、拒绝或未匹配，禁止生成执行节点 |
| [插件 Session HTTP v1](../../007-integration-gateway-and-mcp/contracts/agent-session.http-openapi.yaml) | 创建使用 `agent_uuid`，追加使用 `role`、`content`，调用使用 `message_uuid`。沿用 `Idempotency-Key` | 旧 DTO 拒绝额外字段，禁止通过 `meta`、`action` 或伪造决定指定目标。按钮示例仅交给受信任的内部消费者。对外传输须另行版本化 |
| [Agent HTTP](http-openapi.yaml)、[Agent gRPC v1](../../../backend/api/grpc/contracts/powerx/agent/v1/agent_api.proto)、[Stream v1](../../../backend/api/grpc/contracts/powerx/agent/v1/stream.proto)、[Skills v1](../../../backend/api/grpc/contracts/powerx/skills/v1/skills.proto) | 传输字段、方法和枚举保持现状。控制面 intent 继续确定性处理 | 通用 `meta`、`context`、`flow_id` 和请求头均无业务路由授权语义。新传输须同版更新 OpenAPI、Proto、DTO、客户端及迁移说明 |
| [Session SSE](../../../backend/internal/transport/http/openapi/agent_session/handler.go) 和 [Web 事件](../../../web-admin/app/types/message.ts) | 沿用现有事件及 `Last-Event-ID`。本版没有新增路由事件 | 重连只回读同一调用。031 在现有 `reason_code` 中记录 `routing.goal.*` 或 `routing.reply.*`。同步节点与历史共用带版本的脱敏投影。游标过期读取快照，禁止重放执行 |

未绑定路由的旧 Agent 沿用既有链路。启用后，合同主版本不支持、依赖缺失、停用或撤权均阻断，禁止回退旧链路。严格合同不能依靠未知字段实现扩展。增加新分类和已支持类型的目标可以使用新修订，改变传输结构或执行语义需要协商新合同版本。校验器用 `routing.unsupported_version` 标记不支持的版本，旧 Session HTTP 仍按现有协议返回参数错误。

### 4.2 授权矩阵

| 操作 | 授权来源 | 必须拒绝或复核的情况 |
| --- | --- | --- |
| 管理 Agent、调整绑定、审批 | `admin_user`、用户 JWT、当前租户 RBAC，审批人独立于申请人 | 插件服务身份代替管理员、客户确认代替管理员批准 |
| 插件同步 Skill / 托管 Agent | [现有注册授权](../../../backend/internal/transport/http/admin/authz/plugin_registry.go)按实际方法、路径和租户分别检查 `_scope.plugin.skill_registry.sync`、`_scope.plugin.agent_registry.sync` | 同步权限不包含路由发布权或执行权。v1 尚无路由发布 API，新增注册操作需单独声明 |
| 插件会话、消息和调用 | [STS 服务主体](../../../backend/config/platform_capabilities/agent.yaml)限定租户、插件和 service actor。管理会话和取消调用要求 `com.corex.agent.session.manage`，发起调用另要求 `com.corex.agent.invoke` | 仅有同步 API Key、跨租户、跨插件、伪造主体或撤权 |
| 分类、动作、静态目标和每个 Resolver 分支 | 已验证的发布身份、完整命名空间、可见父类、唯一动作及有权使用的类型、逻辑键和版本 | 未授权跨来源依赖、缺少版本、任一未选中分支失效、只读分类引用写入或外发 |
| Resolver 与实际业务目标 | 判断能力须单独获准、只读且不可递归。业务权限取租户、Agent、具体依赖、调用主体和对象权限交集 | 同插件不得推导授权。判断证据绑定租户、调用、能力版本、对象及有效期。决定不能充当执行凭证 |
| 同步、Worker、委派、恢复及重试 | 执行前以最新权限和对象状态复核。分别验证需要的确认和审批 | 失效或拒绝时零次写入。结果未知先查原回执，不能自动重发。没有独立用户凭证的服务主体不能代替用户进行确认或提出审批申请 |

新增 Framework 委托 Host 能力时，在同一正式平台注册合同中分别声明管理面 `admin_user` + 用户 JWT + RBAC 和服务面 `service_actor` + 固定类型 `core_internal`、`core://` 目标、`INVOKE`。本地 Host 若支持 `PX_GATEWAY_API_KEY`，须显式声明 `api_key`，校验已发布能力、租户注册、实时最小授权和 IAM 显式标记。插件自有服务授权依照[插件 API Key 合同](../../../docs/contracts/plugin-api-key-permissions.md)核对真实发布者。不得把管理接口权限当作通用服务调用权。

## 5. 验收向量

| 对示例的改动或执行条件 | 校验层 | 预期 |
| --- | --- | --- |
| 原始包、上面的选中和澄清结果 | Schema | 分别通过，仍需发布和运行校验 |
| 删除 `approval`、把 `false` 改成字符串、同时声明两种目标、加入 `url` | Schema | 分别拒绝 |
| 修改 `outcome` 为 `blocked` 但保留目标，或将证据引用改为数字 | Schema | 分别拒绝 |
| 子类继承自身、动作重复、插件冒用命名空间、同修订异内容 | 注册 | 拒绝，旧版本仍可查询 |
| 选择 `review` 却返回 `standard` 对应目标、证据跨租户、Resolver 超时 | 决策 | 阻断，零次写入 |
| 客户确认但管理员未批准、排队后撤权、对象状态变更 | 执行 | 不产生副作用，记录原因 |
| 插件仅在当前租户停用、停用再启用、同版本更换安装 | 执行 | 旧任务返回 `routing.revoked`，不消费审批或调用新进程 |
| 已写入但未收到结果、事件重连 | 恢复 | 查询原回执，不重复创建 |

兼容基线、交付顺序及隔离验收见 [Phase 26](../tasks.md#business-routing)。离线校验不写库。启用运行时前须完成[路由模型和审批表](../data-model.md#routing-execution)迁移、托管 Agent 授权差异审查与兼容性验证。

## 6. 离线校验顺序

1. 使用 `DecodePackageYAML` 或 `DecodePackageJSON` 读取原件。三个 Schema 按绝对 `$id` 预装，禁止文件和网络回退。传输中的修订号按正十进制 int64 处理。摘要按 Go `encoding/json` 对对象键排序后紧凑编码并计算 SHA-256，数组顺序保持不变。不得先将整数转换为浮点数。
2. 由可信注册方按环境、租户、来源和归属构造 `Catalog`，传给 `Package.Preflight`。目录仅含当前获准的父类、目标和判断能力，还需提供同一有效范围的动作占用和当前来源的历史修订摘要。目录缺项不推断许可。预检不写注册表，失败不返回部分快照。持久化与并发激活见 [Registry](../../../backend/internal/service/agent_routing/registry.go)。
3. 用 `DecodePolicy` 和 `DecodeResolverResult` 读取独立的策略和判断结果。由 Core 提供 `Goal` 及可信回执，使用 `Snapshot.CheckDecision` 校验原始决定。单独使用 `DecodeDecision` 只能验证结构。不得从插件或模型提供的 JSON 构造可信目录、额外策略、目标版本或证据。判断权限与结果证据须另行核实。
4. [校验包单测](../../../backend/pkg/corex/agent/routing/contract_test.go)覆盖离线引用和输入约束，[发布预检](../../../backend/pkg/corex/agent/routing/preflight_test.go)和[决定测试](../../../backend/pkg/corex/agent/routing/decision_test.go)使用显式测试目录。[仓库级合同测试](../../../backend/tests/contract/routing/business_routing_test.go)逐字节核对内嵌 Schema，并读取本页的三个示例。现有[审批](../../../backend/internal/server/agent/runtime/business_routing_contract_test.go)、[回执恢复](../../../backend/internal/service/agent_run/execution_receipt_test.go)和 [STS 会话](../../../backend/internal/transport/http/openapi/agent_session/host_contract_test.go)用隔离数据验证各自的边界。

## 7. Core 内部运行约定

- 插件来源使用租户成功安装记录的 UUID，安装修订与版本须匹配当前启用插件。每次执行和未决回执对账都复核来源、目标、判断器的全部选项、检查及证据能力的启用状态。凭据行更新或重新启用后，旧任务不能借用新身份。管理员更换插件来源前须先停用原绑定，再显式提交同一命名空间的新安装及当前绑定代次。租户限制继续生效。详见[绑定交接](../../../docs/guides/develop/agent-business-routing.md#routing-rebind)。
- 受信任按钮仅传 `action` 和 `inputs`，最多 16 KiB，动作必须精确匹配。内部持久化受理记录 v2 保存该输入并核对幂等重放。旧 v1 记录仍按原方式解析。插件 Session HTTP v1 不接收这些字段。
- 自然语言只向模型提供授权后的候选、描述、示例和字段。模型返回 `goals`，每项含 `routes`、`inputs`，可带从零开始、只引用前项的 `depends_on`。`when` 只能是针对一个前项布尔回执的 `if_true` 或 `if_false`。歧义选项放在同一项。模型不得指定实际执行目标。
- Core 默认每轮最多 8 个目标、3 次判断。每次判断及其证据回读共用 3 秒上限。v1 判断和所有选项共用一个参数合同及对象范围。无对象时 UUID 和版本均为空。有对象时，检查器必须核对归属、版本和额外策略。具体能力的角色、输入、受限输出及传输说明见[宿主接入步骤](../../../docs/guides/develop/agent-business-routing.md#core-routing)。
- 031 通过 Redis Stream 游标阻塞读取已有事件。旧版进程内执行器使用完成和取消通知，有共享 Event Fabric 时按环境、租户、会话及调用编号订阅 Redis 发布订阅通道。无 Redis 的单进程服务仅在进程内通知。通知只触发回读，权限和状态以数据库为准。等待期间允许复核授权、响应请求取消及处理原截止时间，不定时查询任务状态。
- 运行时区分调度步骤完成和业务完成。只有绑定原操作、租户和对象的有效回执及登记结果码可以支撑成功答复。`unknown` 和 `executing` 只能查询原回执。`routing.goal.*` 描述各目标结果，`routing.reply.*` 描述整轮结果，不能据 031 的 `completed` 单独判断业务成功。

<a id="business-reply"></a>

## 8. 业务回复及恢复

[回复规划器](../../../backend/internal/server/agent/runtime/business_reply.go)在业务执行后按目标顺序生成中文正文、原有 V4 报告和 [`powerx.business-reply/v1`](business-reply.v1.schema.json)。模型和插件不能提交这份说明。插件只能经原有适配器返回已登记的公开值和可核验回执。

| 可证明的情况 | 结论及下一步 |
| --- | --- |
| 目标已完成，回执有效 | `result` 展示受控公开值。只有显式登记了 `empty_result` 的成功只读回执才能生成 `empty` 并提示调整条件。依赖它的后续任务跳过，含 `if_false` 分支 |
| 没有可用路由或未匹配 | `unavailable` 说明本次未执行，可先查看对应的业务页面。`unsupported` 提示换个说法或智能体。二者都没有查出数量，也不能据此推断权限 |
| 无法核实对象 | `noVisibleRecord` 统一请用户核对条件，保护记录是否存在以及归属 |
| 缺少参数或意图有歧义 | `needs_input` 说明需要补充或澄清的内容。确认和审批仍需可信入口 |
| 规则冲突或必要数据缺失 | `dataConflict`、`missingData` 分别提示确认规则和补齐记录，下一步均为 `review`。只说明受影响分支，不披露隐藏对象 |
| 只读调用失败 | `readUnverified` 提示稍后再查，下一步为 `review`，汇总为 `unknown`。商品列表仍使用 `productListUnverified`。缺少回执不能断言结果为空 |
| 重复、正在执行或回执存疑 | 保留原操作，提示等待或核对记录。禁止根据普通聊天回复重试写入 |
| 部分完成 | `partial` 按原顺序列出每项已核验结果和仍待处理的步骤，不丢弃其他目标 |
| 运行故障或证据校验不通过 | 保留失败状态和诊断。禁止伪造业务结果、授权原因或安全重试建议 |

### 输出和兼容性

- `schema`、`outcome`、`source_digest` 和 `items` 必填。每项包含顺序编号 `goal`、结果类别 `kind` 和建议 `next`。仅经核验的 `productList` 另含下文限定的 `products`。严格校验取值配对和顺序，最多 32 项。建议只用于展示。建议不携带可执行动作、自由文本、输入、原始错误、对象标识或凭据。
- T012 增加可选的 `coverage`，按有效需求顺序包含 1～64 项。每项只含类别 `role`、匹配阶段 `stage`、实际使用及满足情况 `result`、是否来自前文 `earlier` 和是否可选 `optional`。采用封闭枚举，禁止加入客户原文、引用、对象或追踪字段。需求数与目标数分别计算。没有受信任的绑定记录时省略此字段。
- 展示分类按原顺序计入首个目标的证据摘要。旧消息没有该字段时不改变旧摘要。历史回读核对摘要，管理端只展示校验通过的分类。先更新能够识别新字段的消费者，旧版严格解码器无法读取带新字段的消息，回退需保留兼容读路径。详见 [033 展示与权限验收](../../033-agent-task-coverage/coverage-view-acceptance.md)。
- 校验来源摘要与 V4 的 `source_digest` 一致。已核验目标的计数为 1，其他为 0。这些计数只供校验，不能当作记录数。后台执行先验证原产物，再根据目标重建并校验回复。归档回读和事件重放不会再次选路和调用插件。执行节点恢复时，已提交的写入或外发只按原操作号核对回执。详见 [033 回复与恢复](../../033-agent-task-coverage/reply-recovery-acceptance.md)。
- 管理端 SSE 的 `final.data.business_reply` 与助手消息 `meta.business_reply` 对应。原有 `content`、`response_envelope`、运行追踪及业务成功标志继续可用。插件会话沿用原有输出与访问控制。未新增 HTTP、Proto、权限、表或列。
- 旧消费者可忽略附加说明。新消费者只对缺少该字段的旧消息按受限规则解释已有证据。无法确认的旧记录保留原报告或中性描述。新字段无效时不可套用旧猜测规则。无需回填历史、重发请求或重装插件。

### 在下一轮补充一个字段

[只读补参](../../../backend/internal/service/agent_routing/clarification.go)仅用于单目标、静态、无需确认或审批的只读路由。Core 在原私有计划内保存可选的路由引用。只读取同一租户、环境、会话、主体、智能体最近的上一份计划，校验原计划、任务摘要和期限，再核对当前版本、启用状态、字段与授权。仅接收一个格式正确的值。SPU 可直接补含数字的编码，或用 `-`、`_` 分隔的大写字母编码，例如 `PX-BAG-NAVY`。单个纯字母词须显式写为 `spu_code=ABC`。只有上一轮等待补码时才拆出字段值，仍按原始大小写和完整编码核验。命中后创建新查询，重新进行对象检查，绝不继承原授权或原回执。

旧计划缺少引用、跨会话、过期、有歧义或出现新意图时不能接续旧操作。按原有流程处理新请求，受保护检查失败则阻断。详见[插件接入规则](../../../docs/guides/develop/agent-business-routing.md#business-replies)和[页面验收](../../../docs/guides/features/024-ai-engineering-skills/usecase-business-replies.md)。

<a id="spu-list"></a>
### 0.4.16 商品范围与回复

- `powerx-ecommerce` 沿用原 UUID。单件与列表分别同步 0.4.16 的 Skill、三个固定操作与程序摘要。新单件读取工具绑定 1.0.1，保留旧绑定历史。列表读取绑定 1.0.0。按当前修订合并路由，保留其它条目。校验冲突时不替换旧路由。
- Core 用当前个人、成员、租户、智能体、环境、安装修订和程序摘要查找唯一有效审批。列表的双方显式集合求交后排序去重，上限 64 个 SPU UUID，超限拒绝。单方全量时取另一方集合。只有双方都明确获准全量才使用租户目录。空集合与缺失审批含义不同。范围、修订和请求体纳入短期委托，不能由模型、插件或聊天参数指定。
- `kind=productList` 必须有 `next=none` 和 `products`。后者只有 `total`、`count_only`、`items`。前者为授权范围内非负安全整数。只问总数或确实为零时明细必须是 `[]`。其余情况按更新时间降序输出 1 到 10 条，不能超过总数。每条仅含 `spu_code`、`name`、`status` 和 UTC 的 `updated_at`。状态限定为 `draft`、`reviewing` 和 `published`。前端把字段按纯文本展示，禁止交给 Markdown 解释。其它结果类别不得附带商品投影。
- 列表件数或排序不合规分别返回 `productListLimit` 和 `productListUnsupported`。未取得有效范围或结果无法核验时，分别说明 `productListUnavailable`、`productListUnverified`，不得报零。历史、实时和复制使用同一核验结果。原 V4 证据计数仍表示目标数。参考[商品列表验收指南](../../../docs/guides/features/024-ai-engineering-skills/usecase-ecommerce-product-list.md)。

<a id="spu-defaults"></a>
## 电商只读查询的安装预设

PowerXECommerce 0.4.16 的两个 Skill 共用一份经管理员批准的范围。使用 [Core 预设解析器](../../../backend/internal/service/agent_routing/spustatus/preset.go) 和[启用服务](../../../backend/internal/server/agent/bootstrap/spu_defaults.go)。仅在两项技能和合并路由已完成准入的安装中使用。[用户及管理员操作](../../../docs/guides/features/024-ai-engineering-skills/usecase-ecommerce-product-list.md#73-管理员首次启用商品查询)。

维护者在首次启用前设置 `POWERX_SPU_STATUS_GRANTS_FILE`。使用绝对路径、私有目录和普通文件，仅属主可读，推荐 `0400`。原子替换。示例为合成值，实际身份和商品只保留在受限配置中。

```json
{
  "schema": "powerx.ecommerce.spu-defaults/v1",
  "bindings": [{
    "env": "dev",
    "tenant_uuid": "00000000-0000-4000-8000-000000000101",
    "user_uuid": "00000000-0000-4000-8000-000000000102",
    "member_uuid": "00000000-0000-4000-8000-000000000103",
    "agent_uuid": "00000000-0000-4000-8000-000000000104",
    "installation_uuid": "00000000-0000-4000-8000-000000000105",
    "installed_revision": "example-revision",
    "implementation_sha256": "sha256:5970aab28de6510f2a46490c0fdd529b7ee2540494e72e88382375852c2b6c39",
    "scope_uuid": "00000000-0000-4000-8000-000000000106",
    "scope_revision": 1,
    "user_spu_uuids": ["00000000-0000-4000-8000-000000000107"],
    "agent_products": [{
      "spu_uuid": "00000000-0000-4000-8000-000000000107",
      "spu_code": "PX-DEMO-001"
    }]
  }]
}
```

- 每个环境、租户、智能体和成员只允许一条记录。使用同一安装和程序摘要。双方各自明确列出最多 64 件商品，按 UUID 求交。允许显式空集，缺失、空值、重复标识、未知字段和全量标志均拒绝。更改范围时递增正整数版本。状态查询还要核对编码与商品 UUID，列表核对返回编码。
- 仅已登录且仍有效的 Root 可执行首次启用。普通成员需要原有的电商商品查看权，当前支持成员直接绑定的租户级无条件角色。系统 Root 也要有真实账号和系统角色的电商读取授权。预设不授予后台商品管理权限。成员和智能体仍要分别具备两组 `prepare`、`inspect`、`read`。不修改原角色、其他成员和 API Key。
- 预设跟随安装，撤销时立即移除对应范围。更换安装、修订、程序或身份后，旧配置不能用于新查询。每次委托仍最多 10 秒，发送、恢复和回读都会重新检查。普通聊天、进程启动和插件同步均不能写入授权。此前的限时合同保留原过期时间，不自动转成日常设置。
- 启用操作与 IAM 使用相同的写入事务和授权源锁（`READ COMMITTED`）。读取现有成员和能力授权时锁定对应记录。缺少记录时只允许插入，若另一次管理操作已写入撤销记录，整个启用事务回退。专用角色、角色绑定、智能体状态与路由检查共同成功后才提交。
- 升级先核对新安装和授权，在管理员批准后重新配置。停用、手动撤权、删除角色或解绑成员后，自动配置不得重新授予。再次启用时发现冲突，事务回退并保留先前状态。
