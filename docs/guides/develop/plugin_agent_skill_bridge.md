# PowerXPlugin Agent / Skill Bridge 开发指南

本文是插件侧注册 Agent、Skill，并接入 PowerX Agent Runtime 的开发总入口。

开发前必须遵守 [Agent、Skill、工具与 Runtime 分层开发规范](./agent-skill-tool-boundaries.md)：业务规则归属 Skill/领域工具，工具经正式能力治理接入；缺少工具时显式阻断，不为某个客户 Agent 或 Skill 修改 Core 业务分支。受控脚本执行、工具依赖预检和计算证据链的目标要求与当前实现状态以该规范为准。

如果你要实现类似 `template` 对象的 Agent 操作能力，例如“创建模板”“查询模板”“删除模板并二次确认”，优先阅读本文，再按链接进入底座规范或插件 SDK 细节。

## 1. 定位

PowerXPlugin Agent / Skill Bridge 用来把插件领域能力接入 PowerX 统一 Agent Runtime。

标准链路：

```text
PowerXPlugin 声明 Agent / Skill / Capability
        ↓
插件 Backend Proxy 同步到底座
        ↓
PowerX 生成治理态 Agent / Skill / Binding
        ↓
PowerX Agent Runtime 识别用户意图
        ↓
Skill action 映射到 capability_id
        ↓
PowerX Capability Invocation
        ↓
插件 Capability Handler 执行业务
```

不要把插件自有 Chat、插件业务 API、PowerX Agent Runtime 做成三套并行系统。会话、权限、租户上下文、Trace、缺参状态和最终回复由 PowerX 统一治理；插件只声明能力并实现业务 handler。

## 2. 权威文档

底座契约：

- [PowerX Skills 管理与治理 Spec](../../../specs/024-ai-engineering-skills/spec.md)
- [Agent Skill Bridge 机制设计](../../plan/ai_engineering/agent/agent_skill_bridge.md)
- [Skill 标准定义](../../plan/ai_engineering/skills/skill_standard_definition.md)
- [插件第三方集成](../../plan/ai_engineering/skills/plugin_third_party_integration.md)
- [Agent Run State Protocol](../../plan/ai_engineering/agent/agent_run_state_protocol.md)

能力调用：

- [Open Capability 开发指南](./open_capability/readme.md)
- [Plugin Auth Token Model](../auth/plugin_auth_token_model.md)
- [Metadata Governance 开发指南](./metadata_governance.md)

插件 SDK：

- [PowerX Plugin SDK Guide](../../standards/powerx/backend/integration/07_plugin_sdk/PowerX_Plugin_SDK_Guide.md)
- [Capability Contract Spec](../../standards/powerx/backend/integration/02_capability/Capability_Contract_Spec.md)

本文只做落地路径聚合。若本文和上述 spec 冲突，以 spec 和 contract 为准。

## 3. 插件侧必须声明什么

可扩展业务路由属于可选增量。现行 Agent 和 Skill 同步仍按本节执行。路由包、Resolver 和策略的目标合同与交接步骤见[插件业务分发接入指南](agent-business-routing.md)。

### 3.1 Agent Registry

插件可以维护开发态 Agent 记录，但运行态权威在 PowerX Core。

插件同步 Agent 到 PowerX 后，必须保存：

- `powerx_agent_uuid`
- 同步状态
- 同步错误
- 关联的插件 Agent ID
- 绑定的 Skill ID 列表

插件前端不得直接调用 PowerX Admin API。调用链必须是：

```text
PowerXPlugin Web -> Plugin Backend Proxy -> PowerX Admin/Agent API
```

<a id="domain-binding"></a>

### 3.1.1 在同一托管 Agent 下扩展业务

遵循[插件领域智能体规范](agent-skill-tool-boundaries.md#domain-agent)。不要按接口数量创建智能体。一个托管 Agent 可以绑定多个 Skill，同一插件的一个路由包可以包含多条路由。绑定 Skill、发布路由和核对能力授权需要分别完成。

1. 以下接口用开发环境 `env=dev` 举例。创建时在请求体指定环境，查询、更新和启用时均在 URL 指定同一个环境。按已保存的 `powerx_agent_uuid` 回读智能体，核对 `ownerPluginId`、`managedByPlugin` 和 Key。首次接入没有 UUID 时先按 Key 查重。不存在才创建草稿，归属有冲突时停止。保留其他有隔离用途的 Agent。
2. 新增功能时，先发布所需能力、Skill 及其可运行的租户修订。核对现有绑定和预期授权变化，再由获准的插件后端使用 `PATCH /api/v1/admin/agents/{uuid}?env=dev`。**请求中的 `skillIds` 表示完整的目标列表**。只传新增项会停用未列出的旧项，空数组会清空绑定，保持原列表时省略此字段及元数据里的同名字段。插件同步会重新计算精确授权，不能把草稿当作无副作用的预览。
3. 使用业务分发时，由获准的 Core 注册方提交同一来源的完整新版路由包。保留仍需使用的路由及动作 ID，增加修订号，并核对当前代次。绑定 Skill 不会自动发布路由。详见[业务分发指南](agent-business-routing.md#core-routing)。
4. 回读智能体 UUID、启用的 Skill、路由修订、访问范围和逐项授权。用原功能和新功能各查一次，再用无权身份验证拒绝。绑定失败后应检查原 Skill 与授权是否保留。智能体其他属性更新、Skill 同步和路由发布不共用一个事务。

例如 `PowerXECommerce` 将来在商品查询之外增加库存查询时，以下请求体展示列表更新方式。第二个 Skill ID 仅作演示，当前接入请使用[首期草稿](examples/ecommerce-spu-status/agent-draft.example.json)。

```json
{
  "skillIds": [
    "com.powerx.plugins.ecommerce.spu-status-query",
    "com.powerx.plugins.ecommerce.inventory-query"
  ]
}
```

### 3.2 Skill Manifest

Skill 是 Agent Runtime 识别和执行插件能力的语义包。

Skill 至少需要声明：

- `skill_id`
- 显示名称和描述 i18n
- 支持的 action
- action 入参 schema
- 缺参字段
- slot mapping
- executor
- `prepare_capability`
- `action_capabilities`

`prepare_capability` 用于判断是否已收齐参数、是否需要确认、是否可以执行真实业务 capability。

`action_capabilities` 用于把 action 映射成最终业务 capability。

**声明、执行和授权的边界**

| 位置 | 当前支持范围 |
| --- | --- |
| 插件 Skill 清单 | `executor.prepare_capability` 准备参数，`executor.action_map` 允许多个动作各自指向一个目标。同步成功只说明注册记录已接收 |
| 租户中已发布的 Skill 修订 | [依赖预检](../../../backend/internal/service/skills/dependency_preflight.go)与 [V5 执行器](../../../backend/internal/service/skills/executor_capability_v5.go)对 `executor.type=capability` 要求一个固定工具，与 `executor.capability_id` 对应。当前[原生插件工具](../../../backend/internal/service/skills/plugin_tool_runtime.go)仅接入受支持的 `http / admin_user` 合同 |
| 业务路由 | 主目标可指定独立的对象检查、证据或回执读取能力。每项都要有有效授权及固定绑定。`core_internal / service_actor` 通道与上述用户态工具分别校验，不能拿一种身份替代另一种 |
| 智能体授权 | [精确授权](../../../backend/internal/service/agent_authz/plugin_grants.go)按生效修订的固定依赖计算。清单中的动作映射或路由里的辅助能力不会因此全部获权。缺少可运行修订或授权时阻断并记录缺项 |

### 3.3 Capability Catalog

插件每个可调用能力都必须进入 capability catalog。

每条 capability 必须包含：

- `capability_id`
- `permission_code`
- `agent_usable`
- `risk_level`
- `module`
- `display_name_i18n`
- `description_i18n`
- REST binding 或其他协议 binding
- `default_role_grants`，如果普通成员也要使用

缺少 `permission_code` 的 capability 不允许作为 Agent 可授权能力。

## 4. PowerX Core 负责什么

PowerX Core 负责：

- 治理态 Agent / Skill / Binding
- Skill 发布和可见性
- Agent 能力授权
- 用户权限与 Agent 权限交集计算
- Capability Registry
- Capability Invocation
- 多轮 pending state
- 二次确认状态
- Agent Run State
- Trace / Audit / Metrics

插件不得要求 Core 为某个业务对象硬编码字段。例如 `template_uuid`、`template_ref`、删除确认文案、详情链接都应该来自 Skill manifest、prepare result 或 capability result，而不是 Core 写死。

## 5. Metadata Governance Client

插件如果需要读取底座统一字典、分类、标签或替换标签绑定，必须接入 Metadata Governance 合同。

delegated 模式：

- 通过 `/api/v1/tenant/invocations` 调用底座 capability。
- 读取资源类型：`com.corex.metadata.resource_type.read`
- 读取字典项：`com.corex.metadata.dictionary.read`
- 读取分类节点：`com.corex.metadata.taxonomy.read`
- 读取标签：`com.corex.metadata.tag.read`
- 替换标签绑定：`com.corex.metadata.tag.manage`
- payload 使用 `{ method, endpoint, query, body }` 的 REST selector 结构。

local 模式：

- 只能使用底座 canonical seed 同源文件。
- seed 缺失、schema 错误或没有 canonical definitions 时，初始化必须失败。
- 不允许插件维护另一套私有默认字典、分类或标签作为 fallback。

详细规则见 [Metadata Governance 开发指南](./metadata_governance.md)。

## 6. Template 对象示例

以 `powerxplugin.template.basic.local` 为例，典型 action：

- `create`
- `list`
- `get`
- `update`
- `delete`

建议 capability 拆分：

- `com.powerx.plugins.base.local.template.prepare`
- `com.powerx.plugins.base.local.template.create`
- `com.powerx.plugins.base.local.template.list`
- `com.powerx.plugins.base.local.template.get`
- `com.powerx.plugins.base.local.template.update`
- `com.powerx.plugins.base.local.template.delete`

### 6.1 删除流程

用户输入：

```text
请删除掉测试模板2
```

Agent Runtime 命中 Skill：

```json
{
  "action": "delete",
  "template_ref": "测试模板2"
}
```

插件 `prepare_capability` 负责解析 `template_ref`：

- 如果没有找到模板，返回明确错误。
- 如果找到多个同名模板，返回候选列表和详情链接，让用户选择。
- 如果只找到一个模板，返回二次确认消息，并写入 `state_patch`。

推荐 `state_patch`：

```json
{
  "action": "delete",
  "template_uuid": "018f6d8a-9c32-7a61-bf10-5c0b6f61a101",
  "template_ref": "测试模板2",
  "template_name": "测试模板2"
}
```

用户回复：

```text
确认
```

PowerX Core 会读取 pending state，并在缺少 `confirmation` 或 `confirmed` 时补齐：

```json
{
  "confirmation": "确认",
  "confirmed": true
}
```

然后再次调用 `prepare_capability`。插件确认 `confirmed=true` 后返回真实执行请求：

```json
{
  "ready_to_execute": true,
  "capability_request": {
    "capability_id": "com.powerx.plugins.base.local.template.delete",
    "payload": {
      "action": "delete",
      "template_uuid": "018f6d8a-9c32-7a61-bf10-5c0b6f61a101"
    }
  }
}
```

### 6.2 重名处理

如果 `template_ref` 命中多个对象，不要要求用户手动猜内部 ID。

推荐返回：

- 模板名称
- 状态
- 更新时间
- 详情链接
- 短 ID 或业务编号作为二级信息

用户选择后，再进入二次确认。

### 5.3 详情链接

插件返回给用户的详情链接应是业务页面 URL，例如：

```text
/templates/crud?template_uuid=018f6d8a-9c32-7a61-bf10-5c0b6f61a101
```

Core 只负责透传和展示，不解析插件私有业务对象。

## 6. 初始化和同步顺序

本地开发推荐顺序：

1. 启动 PowerX Core。
2. 启动插件后端。
3. 插件注册 debug-host。
4. 插件同步 capability catalog。
5. 插件同步 Skill Registry。
6. 插件同步 Agent Registry。
7. 在 PowerX Web Admin 检查 Agent、Skill、Capability 和权限。
8. 在插件调试页创建 PowerX Agent Session 并测试。

Core 重启后，当前 `.local` 插件的 `/_p/{plugin_id}/api` 代理注册会丢失，因为 debug-host 挂载是进程内状态。继续调试前必须让插件重新注册 debug-host，通常就是重启插件。

验证命令：

```bash
curl -sS http://127.0.0.1:8077/__debug/plugins \
  | jq '.apis["com.powerx.plugins.base.local"]'
```

返回不为 `null` 后，插件能力代理才可用。

## 7. 调用模式

### delegated 模式

插件通过 PowerX Gateway 调用底座能力。

优先使用：

```text
POST /api/v1/tenant/invocations
```

payload 使用规范 REST 调用结构：

```json
{
  "capability_id": "com.corex.example.manage",
  "preferred_protocol": "rest",
  "payload": {
    "method": "GET",
    "endpoint": "/api/v1/admin/example",
    "query": {},
    "body": {}
  }
}
```

插件不应该自己拼 STS direct 后台路径绕过 capability registry。

### local 模式

local 模式只用于插件独立开发。

要求：

- seed 必须和底座 canonical seed 同源。
- 缺少 seed 或 capability descriptor 必须启动或初始化失败。
- 不允许用空列表、默认假数据或隐式 fallback 掩盖配置错误。

## 8. 权限模型

对计划启用业务路由的插件，应分开核验注册权限、会话执行身份、目标能力和业务对象归属。先用同一 Agent 的多项 Skill 验证逐项授权。有隔离场景时再核对同插件不同 Agent 的权限互不继承。当前实现差距见[风险与审核](../../plan/ai_engineering/agent/agent_business_task_routing.md#9-权限与审核)。

最终执行权限是交集：

```text
用户 IAM 权限 ∩ Agent capability grants ∩ Capability registry 可授权范围
```

插件必须确保：

- capability 有 `permission_code`
- 使用范围按实际角色和对象核准，避免把业务权限默认给所有普通成员
- 同插件能力也需要与当前 Agent、发布者、能力 UUID、逻辑 ID 和权限码匹配的授权。手工禁用优先，详见[授权治理](agent_permission_governance.md#plugin-skill-grants)
- 其他插件能力由管理员在 PowerX 中选择授权

如果报错：

```text
agent.capability_denied: reason=user_permission_missing
```

优先检查用户角色是否拥有 capability 的 `permission_code`。

如果报错：

```text
capability not granted for tenant
```

优先检查 capability 是否已 seed/sync 到租户能力目录，并且 API key 或租户授权是否覆盖该 capability。

## 9. 常见错误

### plugin api upstream unavailable

原因：

- Core 重启后 `.local` debug-host 没有重新注册。

处理：

- 重启插件或重新调用 debug-host 注册。
- 用 `__debug/plugins` 确认 `apis[plugin_id]` 存在。

### prepare capability missing

原因：

- Skill manifest 没有声明 `executor.prepare_capability`。
- Capability catalog 没有同步对应 capability。

处理：

- 补齐 Skill manifest。
- 补齐 capability descriptor。
- 重新同步 capability catalog 和 Skill Registry。

### missing grantable capability permission codes

原因：

- capability 缺少 `permission_code`。
- permission_code 格式不符合 `module.resource:action`。

处理：

- 在 capability descriptor 中补齐 `security.permission_code`。
- 重新同步 capability catalog。

### repeated confirmation

原因：

- pending state 没有恢复。
- `state_patch` 缺少业务对象标识。
- 用户确认没有转成 `confirmed=true`。

处理：

- 检查 `agent_session_skill_states` 是否存在 `awaiting_params` 状态。
- 检查 `state_patch` 是否包含 action 和业务对象引用。
- 检查 Core 是否已包含 `awaiting_params` pending 读取修复。

### 用户被要求输入内部 ID

原因：

- 插件没有把自然语言引用解析成候选对象。
- 重名场景没有返回候选列表。

处理：

- 插件 `prepare_capability` 必须先按名称、别名或业务字段查询对象。
- 重名时返回候选和详情链接。
- 单一命中时只做二次确认，不要求用户输入内部 ID。

## 10. 最小验收清单

插件侧：

- Agent Registry 能同步到底座并回写 `powerx_agent_uuid`。增加或移除 Skill 后，原智能体 UUID 不变。
- Skill Registry 能同步到底座并进入 Agent 绑定。
- Capability Catalog 能同步到底座。
- 每个 Agent action 都能映射到 prepare 或 action capability。
- 删除类高风险 action 有二次确认。

PowerX 侧：

- Agent 管理页能看到插件来源 Agent。
- Agent 权限配置页能看到插件能力。
- 用户和 Agent 权限交集计算正确。
- Agent Run State 显示缺参、待确认、执行中、完成、失败。
- Trace 能定位 planner、prepare、capability invocation。

联调：

- 用测试夹具验证两项 Skill 可共用同一 Agent。撤下其中一项后，另一项仍可用，未授权的操作无法执行。
- 仅对具备 CRUD 能力的模板示例验证 `create/list/get/update/delete`。只读插件只验证已声明的读操作和越权拒绝。
- 有删除能力时，重名删除返回候选，单一命中删除只确认一次。
- Core 重启后插件重新注册 debug-host 后可恢复调用。
