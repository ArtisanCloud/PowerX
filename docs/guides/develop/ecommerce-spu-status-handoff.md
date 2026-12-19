# PowerXECommerce 开发交接单 · 首个 Skill 查询 SPU 状态

**可以直接把下面这段发给电商插件开发。** 用 Codex 接手时，在电商仓库打开会话，把本单和同目录下的 `examples/ecommerce-spu-status/` 一起给它。

> 请在 `com.powerx.plugins.ecommerce` 维护一个通用托管智能体 **PowerXECommerce**，固定 Key 为 `powerx-ecommerce`。把“按完整 SPU 编码查当前状态”作为它的第一个 Skill。查到已有记录时复用其 UUID，不为商品查询单独建智能体。先用测试数据做通一件事。租户 A 同时有 `PX-DEMO-001`（草稿）和 `PX-DEMO-0010`（已发布）时，有权限的人查 `PX-DEMO-001` 只能得到“草稿”。换成无权账号后看不到状态。保留现有商品搜索，别改商品、价格、库存和授权。
>
> 交回两个只读操作的代码和契约、一个路由文件、插件托管智能体配置，以及可复现的测试结果。请标明实际提交、版本、测试租户别名、可查与不可查的测试编码，附一对脱敏的请求与回执。先交代码和样例给 Core 核对，无需先安装或启用。先完成 7.1～7.2，把成功和拒绝各一例交给 Core 并行接入。随后补齐 7.3～7.4。7.5 由 Core 负责。

[电商分步实现](#plugin-work) · [五份样例](#files) · [Core 接手条件](#core-work) · [验收表](#acceptance) · [浏览器操作](../features/024-ai-engineering-skills/usecase-ecommerce-product-status.md#check-product)

## 1. 功能背景与目标

按[插件领域智能体规范](agent-skill-tool-boundaries.md#domain-agent)，本期计划只启用商品状态查询。库存、订单、售后和经营分析可以随后按实际需求增加 Skill、能力和路由，默认沿用同一智能体。插件归属本身不授予能力。绑定已发布的 Skill 时，Core 会按依赖重新计算自动授权。需要面向独立人群或隔离数据与审批时再评估拆分。

用户只提供一个 SPU（商品主档）编码。最终答复只展示允许公开的状态，例如“草稿”。SKU 是商品规格，不能用 SKU 编码替代 SPU 编码。

Home 电商 0.4.14 的 `product.configuration.read` 支持按 UUID 或关键字查询。关键字会匹配名称和编码的子串，结果还可能包含购买选项和价格。**本次建议新增两项小范围读取能力**，原查询、原权限和既有调用方维持现状。

## 2. 角色与适用范围

| 谁来做 | 完成时交给谁、交什么 |
| --- | --- |
| 电商后端 | 给 Core 两份请求和响应定义、精确查找与鉴权实现、权限码、路由草案和可核对的候选版本 |
| 电商测试 | 给 Core 可复现的合成数据、正反例、读取次数和脱敏回执。给验收人测试租户别名和可查编码 |
| Core 开发与获准管理员 | 接入实际插件，核对普通用户、智能体与对象权限，登记路由，交回可用的智能体名称、Key 与联调记录 |
| 业务验收人 | 对照后台状态提问，记录时间和回答。无需改权限、发 API 请求或编辑插件 |

## 3. 整体架构与模块关系

```mermaid
flowchart LR
  A[用户给出完整编码] --> B[Core 核对身份并选择路由]
  B --> C[电商 inspect 核对归属与版本]
  C --> D[电商 read 复核并返回状态回执]
  D --> E[Core 校验回执并展示状态]
```

## 4. 核心流程

```mermaid
flowchart LR
  A{有完整编码吗} -->|缺少| B[请补充编码]
  A -->|有| C{有权限且唯一匹配吗}
  C -->|否| D[不返回商品信息]
  C -->|是| E{读取时权限和版本仍一致吗}
  E -->|否| D
  E -->|是| F[核对操作号与状态码]
```

## 5. 跨角色协作流程

```mermaid
flowchart TD
  A[电商交付契约和合成回执] --> C[两端对照字段与版本]
  B[Core 用样例对接受控调用] --> C
  C --> D[电商运行插件测试]
  C --> E[Core 验证真实调用及拒绝路径]
  D --> F[双方确认测试环境已接通]
  E --> F
  F --> G[业务人员登录并核对答案]
```

<a id="files"></a>

## 6. 前置条件与依赖

**先在电商仓库开发即可。** 目录名 `com.powerx.plugin.ecommerce` 与正式插件 ID `com.powerx.plugins.ecommerce` 拼写不同。通用智能体的名称、Key 与首个 Skill ID 见下表。样例路径、版本 `0.4.15-demo.1`、UUID 和商品用于联调说明。交接时替换为真实候选版本和专用测试标识。无需复制账号、令牌、客户数据或私有配置。

| 文件 | 谁用、怎么用 |
| --- | --- |
| [请求与回执](examples/ecommerce-spu-status/exchange.example.json) | 电商先按 `inspect` 与 `read` 的 `request`、`response` 写测试。顶层是对照表，不能把整份文件当作一次 HTTP 请求 |
| [能力登记对照表](examples/ecommerce-spu-status/capabilities.example.json) | 两端核对 Core 应读到的两条能力记录的关键字段。插件仍按自身 YAML 与 Schema 规则声明，禁止向数据库直接导入样例 |
| [业务路由](examples/ecommerce-spu-status/business-routing.v1.json) | 电商交给 Core 预检。文字和受信任动作指向同一个读取目标 |
| [Skill 同步请求](examples/ecommerce-spu-status/skill-sync.example.json) | 采用插件 Skill 同步流程时使用，准备参数与校验商品归属分开执行 |
| [智能体草稿请求](examples/ecommerce-spu-status/agent-draft.example.json) | `PowerXECommerce`（`powerx-ecommerce`）首期绑定 `com.powerx.plugins.ecommerce.spu-status-query`。先核对本租户已发布且可运行的对应 Skill 定义 |

<a id="plugin-work"></a>

## 7. 操作步骤

### 7.1 电商后端先实现精确查询

1. 在电商 `backend/internal/contracts/commerce/spu_status.go` 定义输入输出。用户可填的业务字段只有 `spu_code`，例如 `{"spu_code":"PX-DEMO-001"}`。空白、超出 120 个字符、重复键、额外字段都要拒绝。缺少编码时由会话提示补充。
2. 在 `backend/internal/services/commerce/spu_status.go` 复用 `service.go` 的 `withTenant`。租户和调用者来自验证过的身份上下文。以 `product.SPU` 为模型，按当前租户和完整编码等值匹配，沿用软删除过滤。只选取鉴权、识别对象、生成版本和核对状态所需的列。用 `Where("tenant_uuid = ? AND code = ?", tenant, code).Limit(2).Find(&rows)` 区分 0、1、多条，检查查询错误和对象可见范围。禁用模糊匹配、取第一条和缺省列出全部商品。
3. 在 `backend/internal/transport/http/plugin/commerce/` 对照 `configuration.go` 的服务身份校验和权限映射，为两个操作各登记专用权限。建议在原 API 前缀下新增 `POST /plugin/commerce/spu-status/inspect` 和 `POST /plugin/commerce/spu-status/read`。沿用 `RequireServiceActor` 验证服务身份。它不会自动证明原用户有权查看商品。由 Core 与电商约定可验证的委托上下文，绑定租户、实际调用主体、目标能力、操作与有效期。不要把浏览器 JWT 直接转给服务接口，也不要相信请求体或自填请求头里的用户身份。缺少可信上下文或商品权限时拒绝。

### 7.2 电商后端实现核对和读取

以下能力 ID 均以 `com.powerx.plugins.ecommerce.product.spu.status.` 开头。插件接收的操作号、资源版本和对象标识由受信任的调用方提供，不能交给用户或模型填写。

| 操作 | 插件实际要做的事 | 成功时返回 |
| --- | --- | --- |
| `inspect` | 验证服务权限、调用主体、租户、唯一 SPU 和对象访问权。此步骤可能重复执行 | `allowed`、`tenant_uuid`、`object_uuid`、`object_version` 和完整 `minimum`，见样例。此时不返回商品状态 |
| `read` | 在同一租户内重新核对身份、编码、对象、版本和权限，再读取这件商品的状态 | 当前租户和对象 UUID、**本次 read 的** `operation_uuid`、有效 `receipt_uuid`、`status=completed`、`value=draft` 等 |

- `resource_version` 对应当前插件版本。`object_version` 是商品版本，建议使用覆盖租户、对象、状态、更新时间与当前发布版本的稳定摘要。草稿的 `current_version_id` 可以为空。状态变化必须使旧版本失效。
- `completed` 表示查询完成。商品状态读 `value`。首轮只映射 `draft` → 草稿、`reviewing` → 审核中、`published` → 已发布。其他值先停止展示，补齐双方认可的映射后再开放。禁止附带价格、SKU、购买选项、客户资料或整行记录。
- 找不到、重复、已删除、越权时不给出商品信息。检查后权限或版本变化则拒绝旧请求。复核权限后，按租户、主体、操作号和请求摘要核对重放，保持回执一致。冲突请求须拒绝。结果不确定时先核对原回执，避免重新发起目标读取。

### 7.3 电商补齐插件声明并交给 Core

1. 在 `contracts/capabilities/<完整能力 ID>.yaml` 和 `contracts/schema/{input,output}/<完整能力 ID>.json` 声明两项服务、权限和请求响应。参考 `com.powerx.plugins.ecommerce.product.configuration.read.yaml` 的目录结构。建议用 `commerce.spu_status_inspection:read` 与 `commerce.spu_status:read`，对照 Core 登记后的插件前缀。不要复用管理员权限或扩大原查询的可见范围。若对 API Key 开放，分别声明插件自有的服务权限、能力 ID 和资源范围，明示 `service_actor`、`tenant`，单独审核授权。
2. 核对 `plugin.yaml`、`plugin.d/capabilities.yaml`、`exposure.yaml`、`rbac.yaml` 和实际使用的工具声明。若字段由 `backend/cmd/capability_catalog` 生成，改声明源并检查生成结果，避免手改生成物后丢失。用户可见的提示和名称沿用电商本地化资源。
3. 路由文件用 `lookup` 这条路由，动作 ID 以 `.show` 结尾，唯一目标为 `.read`。在读取能力的 `policy.business_routing.inspect_capability_id` 指向 `.inspect`。交付候选插件版本、文件清单、实际能力 ID、权限码、输入输出 Schema 和测试记录。提供包时附本次提交号与 SHA-256。
4. 按[托管智能体同步规则](plugin_agent_skill_bridge.md#domain-binding)准备 `PowerXECommerce`（`powerx-ecommerce`）。保留 Skill `com.powerx.plugins.ecommerce.spu-status-query`，显示名“电商商品状态查询”。提供只做参数检查的 `.prepare` 或已验证兼容的准备能力，缺编码就要求补充。Skill 的 `lookup` 动作映射到 `.read`。`.prepare` 不查库，不代替 `.inspect`，也不能直接让模型调用 `.read`。前两项只读操作可以先行联调，单独的路由联测通过后仍须验收 Skill 绑定。

### 7.4 电商先自行验证

只在 Home 已调度的电商项目测试工作区执行。先检查测试夹具使用专用合成数据，无外部写入或新服务。以下是给电商开发的命令，当前文档没有替电商执行。将新增用例以 `TestSPUStatus` 开头命名，两个包都要有对应的测试。

```sh
# 在电商插件仓库根目录执行。plugin-yaml-check 会重新生成声明，请先确认工作区范围。
set -eu
make plugin-yaml-check
make manifest-align-check
cd backend
go test -count=1 -v -run '^(TestSPUStatus.*|TestTenantIsolationAndExistingProductQueries|TestProductConfigurationThroughActualRouterAndSchemas)$' ./internal/services/commerce ./internal/router
```

逐项核对新增用例名称和 `PASS`，同时保留旧查询回归。按原路由用例覆盖 `local`、`delegated`。出现无匹配用例、跳过或未知字段丢失时，标记未通过。交接结果按第 8 节填写。

<a id="core-work"></a>

### 7.5 Core 接手后完成真实调用

1. **接通插件。** 在 Core 正式发布与调用链里补齐从插件声明到受控调用的映射，核对能力 UUID、契约、摘要、安装修订、版本与主体。逐项回读 `annotations.agent_usable`、`risk_level`、`permission_codes` 和 `policy.business_routing`，每个操作均须有唯一受支持的 `core_internal / INVOKE / service_actor / tenant` 绑定。示例 `core://plugin-routing/v1/...` 是拟议的内部地址，尚无对应的真实电商执行器。Core 只转交固定结构和可信身份，不接受任意 URL、HTTP 方法或请求头。商品查询逻辑留在电商插件内。
2. **核对 Skill 与托管智能体。** 同步前先核准授权变化。按 [Bridge 流程](plugin_agent_skill_bridge.md)使用 `POST /api/v1/admin/skills/plugin-registry/{skillId}/sync`，路径与请求体 `skill_id` 相同。使用 API Key 同步时，分别核对 `_scope.plugin.skill_registry.sync` 和 `_scope.plugin.agent_registry.sync` 对应的方法及资源范围。同步权限不包含路由发布权。记录返回的 `powerx_skill_id`。还须确认测试租户中对应的已发布定义、修订、制品校验值和固定工具依赖可用。当前 V5 外部工具只接入受支持的 `http / admin_user` 合同。两份 `core_internal / service_actor` 业务路由记录不能直接充当该合同。Core 须先验证可运行的工具绑定及用户权限，缺失时停在待接入状态。

   在测试租户用 `GET /api/v1/admin/agents?env=dev&owner_plugin_id=com.powerx.plugins.ecommerce` 查全部状态，按 `powerx-ecommerce` 精确核对 Key。确认没有记录后才由获准接入方提交 `POST /api/v1/admin/agents` 草稿。草稿也可能同步权限。已有同一托管记录时用 `PATCH /api/v1/admin/agents/{uuid}?env=dev` 并保留 UUID。传 `skillIds` 时包含所有要保留的 Skill，发布路由新修订时同样保留要继续使用的路由。创建失败时先查是否已留有草稿，避免反复提交。若发现以前的查询专用草稿，先核对归属、会话与绑定，单独评估迁移。不要重复创建或直接删除。
3. **核对谁能查。** 分别读取 `GET /api/v1/admin/agents/{uuid}/grants?env=dev` 和 `GET /api/v1/admin/agents/{uuid}/access-grants?env=dev`。确认测试用户可使用该智能体，用户与智能体能分别使用 `.inspect` 和 `.read`，且插件按对象复核。Skill 同步不会自动保证检查能力获权。插件服务会话另查服务身份和明确的能力范围。缺授权时记录具体缺项，按审批范围处理。
4. **登记并回读。** 获准启用后，按[内部注册步骤](agent-business-routing.md#core-routing)由具有该智能体访问权的 Core Root 在测试租户核对当前安装 UUID 和版本，预检并发布路由，记录修订、摘要和代次。当前没有插件自助上传路由的 HTTP 接口。用新会话和受信任动作各查一次，拿到真实回执后再交业务人员。会话框不能直接接收动作 JSON。

<a id="acceptance"></a>

## 8. 预期结果与验收标准

下面的商品只用于测试夹具。不要去共享库新建或修改真实商品。计数按目标 `read` 统计，`inspect` 允许重复核验。

| 谁验 | 操作 | 通过标准 |
| --- | --- | --- |
| Core 与电商 | 按插件和 Key 查找托管智能体，核对 UUID、已绑定 Skill 及权限 | 只出现一个通用入口 `PowerXECommerce`。首期可执行商品状态查询，无库存、订单或写权限。以后加功能仍保留原 UUID 和原功能 |
| 电商 | 租户 A 放入 `PX-DEMO-001` 草稿、`PX-DEMO-0010` 已发布。租户 B 放入同码 `PX-DEMO-001` 审核中 | A 查完整编码只得草稿，B 的获准身份查同码只得审核中，不能串租户或误取相似编码 |
| 电商 | 查不存在、同租户重复、软删除、无权对象，或额外传 `tenant_uuid`、`keyword` | 无商品信息。用例能区分参数拒绝和权限拒绝，外部看不到无权商品是否存在 |
| 电商与 Core | 缺编码、伪造对象、核验后撤权或改变测试夹具的状态 | 缺编码提示补充。越权或版本变化拒绝，目标成功读取数不增加 |
| 电商与 Core | 对同一操作重放，另发一条同样的问题，分别核对操作号 | 重放使用原回执，新增读取 0 次。新问题独立读取 1 次，使用新操作号和新回执 |
| Core | 提供不匹配的操作号、对象、租户或未声明的状态码 | 无有效结果，界面不能猜出状态 |
| 三方 | 测试用户用两种问法各查一次，刷新历史。工程侧再走一次已注册动作 | 三次独立请求各有一条匹配的读取回执。刷新不增加读取。后台状态与回复一致，商品业务写入 0 次 |

**交回这张表**，每个用例一行。没有跑的写“未验证”。业务人员独立查看后台状态，提问时不附正确答案。

| 插件提交与版本 | 测试租户别名、角色、SPU 编码 | 用例与时间 | 预期、实际 | 运行号、操作号与回执引用 | 读取增量、业务写入 | 结论 |
| --- | --- | --- | --- | --- | --- | --- |
|  |  |  |  |  |  |  |

## 9. 代码实现映射

| 位置 | 核对内容 |
| --- | --- |
| 电商 `backend/internal/contracts/commerce/product_configuration.go`、`backend/internal/services/commerce/query.go` | 原查询的关键字、分页和附加字段。保留现有行为 |
| 电商 `backend/internal/entity/models/product/models.go`、`backend/internal/router/product_configuration_test.go` | SPU 字段、两个身份模式和服务权限测试 |
| Core [调用限制](../../../backend/internal/service/capability_registry/routing_invocation.go)、[宿主组装](../../../backend/internal/app/shared/deps.go)、[运行目录](../../../backend/internal/server/agent/bootstrap/routing_directory.go) | 固定调用、发布者、角色、版本、权限与依赖回读 |
| Core [同步请求](../../../backend/internal/transport/http/admin/skills/plugin_registry_handler.go)、[可运行检查](../../../backend/internal/service/skills/definition_readiness.go)、[智能体绑定](../../../backend/internal/service/agent/agent_service.go)、[精确授权](../../../backend/internal/service/agent_authz/plugin_grants.go) | 注册记录、租户定义和实际授权分别检查 |
| Core [运行入口](../../../backend/internal/server/agent/runtime/business_routing.go)、[执行与回执](../../../backend/internal/service/agent_routing/execute.go) | 文本与受信任动作、重放、状态展示 |

## 10. 常见问题与排障

- **只搜到旧查询。** 让电商给出新能力声明与版本。Core 核对安装、发布和受控映射。仅配置 REST 路径或把 `agent_usable` 改为真无法接通。
- **Skill 同步返回 400。** 核对 URL 中的 Skill ID、请求体及 `executor.prepare_capability`。若同步后绑定失败，核对本租户的已发布修订、工具依赖和授权。
- **页面有答案但无回执。** 按[追踪步骤](../features/024-ai-engineering-skills/usecase-ecommerce-product-status.md#trace-check)查本轮执行记录。没有匹配的插件证据就标记待核实。

## 11. 回滚与风险控制

本清单中的准备工作无需更新 Home。联调时如发现越权、商品错配或写入，立即停止查询并保留脱敏记录。由获准管理员停用本次绑定，按[绑定恢复步骤](agent-business-routing.md#routing-rebind)检查原安装、代次和权限。不要自动回退到模糊搜索、重装插件或改动共享数据。

## 12. 变更记录

2026-12-19，统一采用 `PowerXECommerce` 和 `powerx-ecommerce`，保留商品状态 Skill、两项业务路由能力和首条路由。22:31（北京时间）只读复核 Home，仍为电商 0.4.14，未查到电商托管智能体或路由绑定。尚未安装新版本、创建智能体或修改授权。

本轮在 Home 的后端源码基线为 `124f6eb6fcb1b8ae3d3e9c96265cd960a01ff9af`，源码快照 SHA-256 为 `e9594c9747fdbbde0024f520b5058280a7e2ca3d15c04f339544625df97649bd`。调度任务 `abd278a9bffb42c8a19aa03672d5b2ff` 核对 18 个定向用例，见[多技能与路由回归](agent-business-routing.md#domain-checks)。任务 `80911fc3e55d45c49fa8abfc11cb31e6` 另用临时测试文件核对更新后的五份样例。首期一个 Skill 的创建草稿、以后两个 Skill 的更新示例及多动作声明通过解析与校验。三种商品状态经文本和动作入口共 6 次模拟读取，重放新增读取为 0。未向 Home 服务提交任何同步或授权请求。

2026-12-18 23:08（北京时间）只读复核 Home。电商 0.4.14 仍只有原商品配置查询的 REST 绑定，未查到上述专用能力、电商托管智能体或业务路由绑定。本次不包含电商插件代码变更、授权变更或真实商品查询。

**样例核对记录**　Home 调度任务 `10aa2d63ebff4450bbeeb91dc39edc89` 和 `da1fd339abcb4f09a0d92b243d167893` 使用 Core `69daded7701694c6436260f3195ea0481a5020df` 的后端快照与临时测试文件。第二次使用五份样例。Go 1.26.7、内存 SQLite、模拟电商读取器及固定文本选择结果。路由规范化摘要为 `sha256:53197c4e52a61bcfdb0a7068f4cbd63d3fce39c285e656d811285024daa172e6`。

- 三种状态逐一通过文本与受信任动作，共 6 次成功读取。重放新增读取 0 次。执行前改变权限或版本时阻断，错误操作号和未声明状态没有产生可展示的答案。
- Skill 请求通过字段与声明校验。省略路径 ID 或与正文不一致时，处理器均返回 400。智能体草稿通过字段解码。未调用实际同步、创建或授权接口。
- 这些结果只覆盖样例与 Core 调用约束。电商代码、真实登录用户、真实模型选择及真实回执仍待联调。临时测试文件随任务目录回收。
