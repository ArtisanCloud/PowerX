# 在 Home 验证 PowerXECommerce 查询商品状态

**还不知道商品编码？** 先按 [Home 分步测试清单](checklist-ecommerce-home.md)查列表。复制商品名下方的完整编码，就能继续验证单品状态和补发编码。

Home 使用电商 `0.4.16`。在[智能会话](https://powerx.home.test/agent/sessions)选 **PowerXECommerce**，点 **新建会话**，发送「帮我查一下 SPU 编码为 `你的完整商品编码` 的商品状态」。把占位文字换成商品的实际编码。

管理员[首次启用两项查询](usecase-ecommerce-product-list.md#73-管理员首次启用商品查询)后，获准成员可以直接提问。新会话和刷新页面都沿用已批准的范围。上次 `0.4.15` 的临时授权和撤权测试见[历史验收记录](../../../../specs/024-ai-engineering-skills/ecommerce-spu-status-acceptance.md#home-result)。

**接入后选哪个智能体？** 选择通用的 **PowerXECommerce**，Key 为 `powerx-ecommerce`。“电商商品状态查询”是它的第一项技能。无需另找商品专用智能体。

**核对答案时从 [第 7.2 步](#check-product) 开始。** 浏览器用户做到 7.4 即可。Root 管理员看 [7.5](#trace-check)，接入人员看 [第 6 节](#ready)和 [7.6～7.7](#engineer-check)。

## 1. 功能背景与目标

用一件已获准的测试商品验证智能体是否真的查询了电商插件。只把商品标识告诉智能体，把你在后台看到的状态留作核对。每次全新查询应当能找到对应该商品的插件回执。

## 2. 角色与适用范围

| 谁操作 | 负责什么 |
| --- | --- |
| 验收人 | 登录 [Home 开发环境](https://powerx.home.test)，确认测试租户、核对商品状态、提问、刷新回读 |
| Root 管理员 | 查看插件能力、运行追踪。按本轮记录核对调用，不能用 Root 的结果代替普通用户权限测试 |
| 电商与 Core 接入人员 | 接入只读操作、准备专用测试对象与测试身份、核对插件回执，并验证拒绝和重放 |

只在指定的开发租户使用专用测试商品。没有电商后台查看权限时，由测试负责人独立核对商品状态。无需把登录令牌、真实商品或客户资料发给他人。

## 3. 整体架构与模块关系

```mermaid
flowchart LR
  A[电商 SPU 列表] -->|记录参考状态| E[核对本轮结果]
  B[智能会话] --> C[Core 选择目标并核对权限]
  C -->|限定只读查询| D[电商插件]
  D -->|本轮回执| C
  C -->|可见状态与运行记录| E
```

## 4. 核心流程

```mermaid
flowchart TD
  A[查找电商智能体] --> B{已启用且确认接入完成}
  B -->|否| C[停止提问并记录缺项]
  C -->|接入人员补齐后重新核对| A
  B -->|是| D[核对一件测试商品的状态]
  D --> E[新建会话并提问]
  E --> F{状态和插件回执都一致}
  F -->|是| G[刷新回读并验证拒绝与重放]
  F -->|否| H[保留本轮记录并排查]
  H -->|修复后另开会话| D
```

## 5. 跨角色协作流程

```mermaid
flowchart LR
  subgraph User[验收人]
    A[输入测试商品标识]
    B[对照 SPU 列表]
  end
  subgraph Core[Core 与 Root 管理员]
    C[检查租户和读取权限]
    D[验证回执并展示状态]
    E[核对运行追踪]
  end
  subgraph Plugin[电商插件]
    F[限定测试对象]
    G[提供状态与调用记录]
  end
  A --> C -->|允许| F --> G -->|返回回执| D --> B
  C -->|拒绝| E
  B -->|给出会话时间| E
  G -->|核对操作号| E
```

<a id="ready"></a>

## 6. 前置条件与依赖

**验收人开始聊天前，需要拿到三样东西**，即测试租户名、已启用的电商智能体名称或 Key、允许查询的测试 SPU 编码。SPU 是商品主档，同一商品的某个规格叫 SKU。两者的编码不能混用。请接入人员确认已支持按 SPU 编码查询，并能核对每次调用的回执。

**升级前的 0.4.14 记录**　Home 的电商插件 0.4.14 发布了 `com.powerx.plugins.ecommerce.product.configuration.read`，只登记了 `rest` 通道。Core 的业务分发还要求 `policy.business_routing` 和受支持的 `core_internal` 定型调用。该能力缺少这两项。Home 当时也没有对应的插件托管智能体、有效 Agent 能力授权或路由绑定。页面没有一键注册业务路由的开关。

电商团队可查阅[开发交接单](../../develop/ecommerce-spu-status-handoff.md)。第 7 节附精确查询、权限检查和读取回执的实现步骤，第 8 节列出双方应交回的证据。

**接入人员要先完成的工作**

1. 对照[接入指南](../../develop/agent-business-routing.md#core-routing)核对同租户安装、发布者和版本。用正式映射接入只读目标和必要的对象归属检查，声明允许返回的状态值。保留原 REST 调用。不能把任意 HTTP 请求直接交给智能体。
2. 在获准范围内同步插件托管智能体和所需 Skill，核对测试账号可使用该智能体、智能体可读取指定对象。仅授予所需权限。由受信任的 Core 管理上下文注册并回读路由。插件会话身份不能自行发布路由。
3. 用测试商品的唯一编码匹配实际 SPU，核对所属租户、对象 ID 与版本。现有商品搜索支持子串匹配，遇到多条结果须澄清或停止，不能自动取第一条。准备另一名没有读取权限的测试身份和一件无权访问的测试商品。不要临时修改真实用户权限。

## 7. 操作步骤

<a id="check-now"></a>

### 7.1 现在就能检查，约两分钟

1. 连接能访问 Home 的网络，打开[登录页](https://powerx.home.test/users/login)。使用自己的开发账号，确认当前租户是约定的测试租户。无权进入管理页时，跳过该页，请有权限的管理员核对，勿借用他人账号。
2. 打开[智能体管理](https://powerx.home.test/settings/ai/agents)，点 **全部分类**。把 **全部来源** 改成 **插件托管**，**全部状态** 改成 **启用**。在“搜索智能体名称、Key 或插件”中粘贴 `com.powerx.plugins.ecommerce`。结果会随输入变化。
3. 观察是否能看到唯一的 **PowerXECommerce**（`powerx-ecommerce`）。显示 0 个时，改为 **全部状态**，检查原智能体是否已停用。页面加载失败或提示权限不足时，请管理员分别排查。
4. **仅 Root 可选**　打开[插件能力](https://powerx.home.test/settings/ai/capability-registry)，点 **重置**。在“搜索能力 ID、标题或意图”输入 `com.powerx.plugins.ecommerce.product.spu.status.read`，插件 ID 填 `com.powerx.plugins.ecommerce`，保留“全部协议”和“插件能力”，点 **应用筛选**。核对“插件”列中的版本及 `published`，再看“接入通道”。Home 登记版本为 `0.4.16`，通道为 `core_internal`。已发布的能力仍需独立授权。
5. **接入后核对三项能力**　再用相同前缀搜索 `.prepare` 和 `.inspect`。三项都应属于同一电商在用版本，具备 `core_internal` 通道。仅能看到旧的 `product.configuration.read` 或只有 `rest` 时，联系接入负责人核对。

**没有匹配的已启用智能体，或接入人员还没确认路由，就停在这里。** 不点“新建智能体”，不在“配置权限”里勾选或保存。即使已有普通智能体能回答商品问题，也无法据此确认它调用了电商插件。

<a id="check-product"></a>

### 7.2 接通后，在电商后台记下正确答案

1. 保持同一个测试租户。在左侧菜单打开 **电商中台 → 商品中心 → SPU 管理**。应看到“SPU 列表”。如果菜单不可见，请有查看权限的测试负责人完成本步。
2. 在“关键字”下的 **编码或名称** 输入专用测试商品编码，点 **应用过滤**。请按“编码”列逐字核对，勿使用旁边的“SKU 管理”。
3. 记录该行的编码、状态和时间，例如“草稿”“审核中”或“已发布”。没有精确匹配、结果不唯一或状态正在变化时先停止核对。无需新建、编辑或发布商品。

### 7.3 新建会话，问两次

1. 回到[智能体管理](https://powerx.home.test/settings/ai/agents)，按 7.1 筛选。确认卡片上显示 **插件托管**、**启用** 和正确的插件 ID，核对智能体名称 **PowerXECommerce** 和 Key `powerx-ecommerce`。点**这张卡片底部的双气泡图标**，鼠标悬停显示“智能会话”。
2. 进入[智能会话](https://powerx.home.test/agent/sessions)后展开左侧栏。左上角选中 **PowerXECommerce**，直接点 **新建会话**。看不到该智能体时停止，别用默认智能体代替。
3. 将下方示例中的 `PX-DEMO-001` 换成刚核对过的真实测试编码。**示例编码不代表 Home 中有这件商品。** 不要把正确状态写进问题。

> 请查询电商插件里 SPU 编码为 PX-DEMO-001 的商品当前是什么状态。只查询，不修改。查不到就说明查不到。

4. 点输入框旁的纸飞机，或按 Mac 的 `⌘ + Enter`，Windows 和 Linux 用 `Ctrl + Enter`。单按 Enter 会换行。只发一次，等待本轮结束。记录提问时间、会话标题和答复。对照 7.2 记下的状态。
5. 再点一次 **新建会话**。替换下面的示例编码后发送第二种问法，验证不同措辞能否查到同一件商品。

> 在商城里查一下 PX-DEMO-001 这件 SPU 的状态，只告诉我查询结果。

两次都是独立查询，应分别有新的业务操作和回执。两次状态应与同一时段的 SPU 列表一致。若收到通用介绍、模糊猜测、要求写入或发起审批，记录原答复并停止。

### 7.4 刷新后检查原答复

刷新浏览器，在左侧选中同一个智能体，从 **最近会话** 按标题、时间找回第一轮。旧消息的商品状态应保持一致。不要重新发送或点“重试”。这一步检查历史回读。是否复用了原回执还要看服务端记录。

本次刷新后打开第一轮答复，电商读取回执仍为两张。撤销对象授权后，原账号仍能看到先前保存的会话正文。要检查撤权效果，请在批准范围内**新建会话**再问，核实没有新状态和新回执。

普通用户做到这里即可，记录测试租户、智能体 Key、测试编码、两次时间和状态。若角色本来无权访问测试商品，只记录拒绝提示，不能要求他人把商品内容贴出来。

**没有拿到商品状态时**，先读对话中的提示。打开原会话和复制回复应得到相同的说明，刷新不会再查询商品。遇到下面的情况，无需反复点发送。

| 回复的大意 | 下一步 |
| --- | --- |
| 需要完整的 SPU 编码 | 从 SPU 列表的“编码”列复制完整编码，再提问 |
| 没查到可以显示的记录 | 核对编码、当前租户和查看权限。仅凭这条提示无法判断某件商品是否存在 |
| 暂时拿不到信息 | 请管理员检查智能体是否启用、是否已开通相应权限。“已连接”只表示聊天通道已连接 |
| 暂不支持这类请求 | 核对当前插件的安装版本和已启用技能。电商 0.4.16 还支持[商品总数和最近更新的商品](usecase-ecommerce-product-list.md) |

<a id="trace-check"></a>

### 7.5 Root 核对调用证据

- **能看到原回复时**，点助手消息下方的 **追踪本轮**。在“本轮运行追踪”顶部记下 **运行 ID** 和 **追踪 ID**。只有 Root 且消息包含运行定位信息时才会显示此按钮。
- **按时间查找时**，打开 [Agent 运行追踪](https://powerx.home.test/agent/traces)。在“租户”中搜索并选择测试租户，点 **刷新会话**。按最近运行时间找到会话，点 **查看**。在“会话消息运行”中对照时间和消息前缀，再点这一行的 **查看**。
- 对照该轮执行节点、Core 操作号和电商插件的读取回执。由接入人员核对同一租户、目标能力、商品 ID、状态与回执引用。界面未展示的字段要查授权范围内的服务端记录。只有“完成”标签或一段正确的回答时，标记为 **待核实**。

<a id="engineer-check"></a>

### 7.6 接入人员验证动作、拒绝与重放

| 验什么 | 怎样执行 | 怎样判定 |
| --- | --- | --- |
| 相同业务动作 | 在已接入的受信任动作适配器中，对同一测试 SPU 发起一次已注册动作。当前 Session v1 没有通用动作按钮，不能在会话输入框粘贴动作 JSON | 与文本请求命中同一目标和对象，产生独立回执。适配器未接入时标记未验证 |
| 无权查询 | 用事先准备的、能进入会话但无该查询权限的身份提问，再使用获准的越权测试对象做一次拒绝检查 | 无业务数据泄露。插件侧新增目标业务读取为 0。无法登录只验证了登录限制 |
| 原请求重放 | 在原请求所属的会话和身份下，使用相同消息、幂等键及相同请求内容恢复原调用，核对原操作号 | 原有回执可回读，目标业务读取不增加。另发一句同样的话会创建新请求 |
| 历史回读 | 记录刷新前后的回执引用、操作号和目标读取次数 | 结果相同且刷新没有触发第二次查询。对象鉴权检查与业务读取分开计数 |

### 7.7 管理接口与隔离回归

**页面以外的只读核对**　管理员可在浏览器开发者工具的“网络”中筛选 `/admin/capabilities` 后点“应用筛选”。核对 `GET /api/v1/admin/capabilities` 响应中 `data.items` 的能力 ID、插件、状态和通道。这个接口只展示部分策略，不能凭返回值断定路由已注册。不要复制会话凭据或导出整份请求头。

研发可在已安全配置短期管理凭据 `POWERX_USER_JWT` 的终端使用下列只读请求。没有凭据时使用上面的页面步骤。请求只取登记信息，不会查询商品。

```bash
(
  set -euo pipefail
  set +x
  : "${POWERX_USER_JWT:?请使用已授权的开发环境凭据}"
  printf 'Authorization: Bearer %s\n' "$POWERX_USER_JWT" |
    curl -q --fail --silent --show-error --noproxy powerx.home.test \
      --header @- --get 'https://powerx.home.test/api/v1/admin/capabilities' \
      --data-urlencode 'plugin_id=com.powerx.plugins.ecommerce' \
      --data-urlencode 'search=com.powerx.plugins.ecommerce.product.spu.status.read' \
      --data-urlencode 'source=plugin' |
    jq -e '.data.items[] | select(.capability_id == "com.powerx.plugins.ecommerce.product.spu.status.read") | {plugin_version,status,channels:[.protocols[].channel]}'
)
```

旧版 0.4.14 没有匹配项，`jq -e` 会以非零状态退出。若收到 401 或 403，先核对登录身份及租户。已接入 0.4.16 的环境与下列预期比对。

```json
{"plugin_version":"0.4.16","status":"published","channels":["core_internal"]}
```

**复验已实现的 Core 功能**　从 Mac 的 Core 仓库根目录核对分支和本次快照后，调用项目入口在 Home 启动以下专项隔离用例。无需另开 Core、插件或数据库。核对每个用例的 `PASS`，不要把 `no tests to run` 当成通过。

```bash
powerx-home test -- -count=1 -race -vet=all -v \
  -run '^Test(SPUStatus(TenantSkillAndRevocation|DelegationBindsOnlyFinalBytes|ScopeAndRevocation|NoForwardedDecisionOrMalformedResponse|ReplyAsksForCode)|StaticActionAndTextReadSameBusinessRow|ConditionsConfirmationUnknownAndReplay|ConcurrentPlanningAndExecutionDoNotReplay|BusinessRuntime(ApprovalResumeAndRedactedHistory|WorkerHistory|TraceFollowsHistoryWithoutRawInput))$' \
  ./internal/service/agent_routing ./internal/service/agent_routing/spustatus \
  ./internal/server/agent/bootstrap ./internal/server/agent/runtime
```

这组用例覆盖同一对象的动作与文本查询、并发与重放、委托、撤权、澄清和业务历史。Home 本次通过 4 个包、11 个顶层用例。若失败，保留调度号、源码摘要、包名和失败用例。真实电商调用仍应以 7.2～7.6 的记录验收。

## 8. 预期结果与验收标准

| 可记录的结果 | 最低证据 |
| --- | --- |
| 待接入 | 无托管智能体、没有可用路由或缺少受支持的调用方式，写明停止在哪一步 |
| 页面结果相符，待核实 | 两次独立查询与 SPU 列表状态一致，刷新后能找到原回复，尚未核对对应的插件回执 |
| 文本查询已验证 | 两次独立查询各有正确对象、状态和有效回执，刷新不产生新读取 |
| 整条链路通过 | 文本、受信任动作、越权拒绝和原请求重放均有核对记录，商品业务写入为 0 |

**验收记录模板**　每次只记录测试标识。没有执行的项目填“未验证”。

| 时间与测试租户 | 智能体 Key 与测试编码 | 后台状态 | 两次回答及刷新结果 | 运行 ID 与回执引用 | 动作、拒绝、重放 | 结论 |
| --- | --- | --- | --- | --- | --- | --- |
|  |  |  |  |  |  |  |

## 9. 代码实现映射

| 环节 | 可核对的位置 |
| --- | --- |
| 对话提示与历史回读 | [回复选择](../../../../web-admin/app/utils/agent/businessReply.ts)、[消息显示与复制](../../../../web-admin/app/components/agent/MessageItem.vue)、[单元测试](../../../../web-admin/tests/unit/agent/business-reply.spec.ts)、[浏览器验收](../../../../web-admin/tests/e2e/agent-sessions/session-scope.spec.ts) |
| 选择智能体、核对插件能力 | [智能体管理](../../../../web-admin/app/pages/settings/ai/agents.vue)、[插件能力](../../../../web-admin/app/pages/settings/ai/capability-registry.vue)、[查询客户端](../../../../web-admin/app/composables/api/services/capabilityRegistryService.ts) |
| 管理端只读接口 | [路由](../../../../backend/internal/transport/http/admin/capability_registry/api.go)、[处理器](../../../../backend/internal/transport/http/admin/capability_registry/catalog_handler.go)、[返回字段](../../../../backend/internal/transport/http/admin/capability_registry/dto/dto.go) |
| 商品查询 | 电商插件 0.4.14 的 `plugin.merged.yaml` 菜单、`web-admin/app/pages/product/spus/index.vue`、`backend/internal/contracts/commerce/product_configuration.go` |
| 会话与发送 | [侧栏](../../../../web-admin/app/components/agent/AgentSidebar.vue)、[会话工作区](../../../../web-admin/app/components/agent/AgentWorkspace.vue)、[输入框](../../../../web-admin/app/components/agent/ChatInterface.vue) |
| 目标与权限检查 | [调用约束](../../../../backend/internal/service/capability_registry/routing_invocation.go)、[业务目录](../../../../backend/internal/server/agent/bootstrap/routing_directory.go)、[回执核对](../../../../backend/internal/service/agent_routing/execute.go) |
| 追踪与拒绝 | [追踪入口](../../../../web-admin/app/components/agent/MessageItem.vue)、[运行列表](../../../../web-admin/app/pages/agent/traces/index.vue)、[运行节点](../../../../backend/internal/server/agent/runtime/business_routing.go)、[同步与后台拒绝测试](../../../../backend/internal/server/agent/runtime/business_routing_test.go) |

## 10. 常见问题与排障

- **想查商品总数和最新 10 件。** 在同一个智能体里问「我能查看多少件商品？列出最近更新的 10 件」。查询结果限于已批准的商品范围，可能少于后台 SPU 列表。参见[列表查询和核对步骤](usecase-ecommerce-product-list.md#71-在会话里试用)。

- **升级安装包时报 413。** 把发生时间、目标版本和任务编号交给 Core 维护者，不要转发浏览器凭据。维护者先恢复原租户，核对原任务和 Home 上的交付包，再按[安装和失败恢复](../../develop/ecommerce-spu-status-core.md#install)操作。

- **能搜到插件，搜不到智能体。** 先确认测试租户，改为“全部分类”和“全部状态”，查看是否已停用。若已停用，请由管理员核对停用原因和当前批准范围。如果仍无结果，请管理员确认当前账号的可见范围和插件归属。
- **发送按钮是灰色。** 若打开了只读的 **旧版记录** 窗口，先关闭它。核对左上角智能体、当前会话、非空输入，确认上一轮已结束。不能选中目标时请管理员核对可见范围。
- **答案正确却没有追踪按钮。** 普通用户不会看到此按钮。Root 也需要原消息有可用的运行信息。按 7.5 查找原运行，找不到证据时保留“待核实”。
- **结果与后台不符或一直等待。** 记下测试编码、时间和原运行号，先查是否选错对象、状态变化或回执不确定。不要循环重发。

## 11. 回滚与风险控制

前置检查只读，关闭页面即可。接入后的对话会产生会话和执行记录。若发生越权、意外写入或错误路由，停止测试并保留运行记录。由获准的维护者暂停本次测试绑定，核对上一修订及原授权后按[接入指南](../../develop/agent-business-routing.md#routing-rebind)恢复。无需重装电商插件、修改真实商品或回退共享数据库。

## 12. 变更记录

2026-12-23，PowerX Core。增加从 Home 商品卡获取真实编码的入口，方便直接核对单品状态和补码回复。

2026-12-21，Core 024。补充智能会话的查询提示、历史回读检查和商品列表查看步骤。

2026-12-21，Core 024。补充站点上传超限的处理方式、两次真实对话与电商回执结果，说明验收后智能体状态和下一次开通步骤。

2026-12-19，统一通用电商智能体的名称与 Key。测试前需核对首个 Skill 可运行、路由已生效及用户已获准查询。

2026-12-18，Core 024，验收说明 v1。依据[开发版验收记录](../../../../specs/024-ai-engineering-skills/business-routing-home-update.md)、已部署页面资源、插件菜单、商品列表和只读登记信息核对。已确认匿名能力接口返回 401。未使用登录账号完成真实电商查询。
