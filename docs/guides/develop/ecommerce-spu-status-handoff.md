# PowerXECommerce 开发交接单 · 首个 Skill 查询 SPU 状态

**2026-12-21 交接结果**　Home 电商已升级至 `0.4.15`，交付提交 `aa371fdba593b265e3413ba99858bfafd69f01ed`。两种真实问法均命中同一个获准商品，各有一张独立的电商读取回执。缺编码时要求补充，撤销商品范围后拒绝新请求。详见 [Home 验收记录](../../../specs/024-ai-engineering-skills/ecommerce-spu-status-acceptance.md#home-result)。

> 电商团队无需重新打包。Root 使用 [Home 预置包确认](../../contracts/plugin-install-request-recovery.md#staged-package) 完成安装，临时副本已移除。站点网关配置保持原样。
>
> 验收后已收回临时授权。再次获准查询时，Core 维护者按[复用步骤](ecommerce-spu-status-core.md#reuse)重新核对同一个 `PowerXECommerce`（`powerx-ecommerce`）、成员、三项能力、路由和对象审批。电商团队仅需协助确认获准商品的准确编码、当时状态和独立读取回执。后续库存、订单等技能继续复用该智能体，分别审核能力及权限。

[电商分步实现](#plugin-work) · [五份样例](#files) · [Core 接手条件](#core-work) · [验收表](#acceptance) · [浏览器操作](../features/024-ai-engineering-skills/usecase-ecommerce-product-status.md#check-product)

## 1. 功能背景与目标

按[插件领域智能体规范](agent-skill-tool-boundaries.md#domain-agent)，本次仅验收商品状态查询。库存、订单、售后和经营分析可以随后按实际需求增加 Skill、能力和路由，默认沿用同一智能体。插件归属本身不授予能力。绑定已发布的 Skill 时，Core 会按依赖重新计算自动授权。需要面向独立人群或隔离数据与审批时再评估拆分。

用户只提供一个 SPU（商品主档）编码。最终答复只展示允许公开的状态，例如“草稿”。SKU 是商品规格，不能用 SKU 编码替代 SPU 编码。

升级前，电商 0.4.14 的 `product.configuration.read` 支持按 UUID 或关键字查询。关键字会匹配名称和编码的子串，结果还可能包含购买选项和价格。0.4.15 把参数准备、对象核验和状态读取拆成 `prepare`、`inspect`、`read` 三项独立能力，原查询、原权限和既有调用方维持现状。

## 2. 角色与适用范围

| 谁来做 | 完成时交给谁、交什么 |
| --- | --- |
| 电商后端 | 交付三项能力和契约、精确查找与鉴权实现、路由、可核验的完整包及回退说明 |
| 电商测试 | 给 Core 可复现的合成数据、正反例、读取次数和脱敏回执。给验收人测试租户别名和可查编码 |
| Core 开发与获准管理员 | 接入实际插件，核对普通用户、智能体与对象权限，登记路由，交回可用的智能体名称、Key 与联调记录 |
| 业务验收人 | 对照后台状态提问，记录时间和回答。无需改权限、发 API 请求或编辑插件 |

## 3. 整体架构与模块关系

```mermaid
flowchart LR
  A[用户给出完整编码] --> B[Core 核对身份并选择路由]
  B --> P[电商 prepare 核对参数]
  P --> C[电商 inspect 核对归属与版本]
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

**原型与实际文件**　目录名 `com.powerx.plugin.ecommerce` 与正式插件 ID `com.powerx.plugins.ecommerce` 拼写不同。下表五个文件是最初的教学样例，版本 `0.4.15-demo.1`。0.4.15 接入使用[已核对的电商合同](../../../backend/internal/service/agent_routing/spustatus/testdata/0.4.15/)与实际安装包，请勿提交教学样例、替换版本号或直接导入数据库。

| 文件 | 谁用、怎么用 |
| --- | --- |
| [请求与回执](examples/ecommerce-spu-status/exchange.example.json) | 电商先按 `inspect` 与 `read` 的 `request`、`response` 写测试。顶层是对照表，不能把整份文件当作一次 HTTP 请求 |
| [能力登记对照表](examples/ecommerce-spu-status/capabilities.example.json) | 展示核验和读取两条记录。实际接入还需要独立的参数准备能力。插件仍按自身 YAML 与 Schema 规则声明，禁止向数据库直接导入样例 |
| [业务路由](examples/ecommerce-spu-status/business-routing.v1.json) | 电商交给 Core 预检。文字和受信任动作指向同一个读取目标 |
| [Skill 同步请求](examples/ecommerce-spu-status/skill-sync.example.json) | 采用插件 Skill 同步流程时使用，准备参数与校验商品归属分开执行 |
| [智能体草稿请求](examples/ecommerce-spu-status/agent-draft.example.json) | `PowerXECommerce`（`powerx-ecommerce`）首期绑定 `com.powerx.plugins.ecommerce.spu-status-query`。先核对本租户已发布且可运行的对应 Skill 定义 |

<a id="plugin-work"></a>

## 7. 操作步骤

### 7.1 电商后端先实现精确查询

1. 在电商 `backend/internal/contracts/commerce/spu_status.go` 定义输入输出。用户可填的业务字段只有 `spu_code`，例如 `{"spu_code":"PX-DEMO-001"}`。空白、超出 120 个字符、重复键、额外字段都要拒绝。缺少编码时由会话提示补充。
2. 在 `backend/internal/services/commerce/spu_status.go` 复用 `service.go` 的 `withTenant`。租户和调用者来自验证过的身份上下文。以 `product.SPU` 为模型，按当前租户和完整编码等值匹配，沿用软删除过滤。只选取鉴权、识别对象、生成版本和核对状态所需的列。用 `Where("tenant_uuid = ? AND code = ?", tenant, code).Limit(2).Find(&rows)` 区分 0、1、多条，检查查询错误和对象可见范围。禁用模糊匹配、取第一条和缺省列出全部商品。
3. 在 `backend/internal/transport/http/plugin/commerce/` 对照 `configuration.go` 的服务身份校验和权限映射，为三个操作各登记专用权限。实际路径为 `POST /plugin/commerce/spu-status/prepare`、`POST /plugin/commerce/spu-status/inspect` 和 `POST /plugin/commerce/spu-status/read`。沿用 `RequireServiceActor` 验证服务身份。它不会自动证明原用户有权查看商品。按[已联调的用户委托](ecommerce-spu-status-core.md#delegation)验证上下文，绑定租户、实际调用主体、目标能力、操作与有效期。不要把浏览器 JWT 直接转给服务接口，也不要相信请求体或自填请求头里的用户身份。缺少可信上下文或商品权限时拒绝。

### 7.2 电商后端实现核对和读取

以下能力 ID 均以 `com.powerx.plugins.ecommerce.product.spu.status.` 开头。插件接收的操作号、资源版本和对象标识由受信任的调用方提供，不能交给用户或模型填写。

| 操作 | 插件实际要做的事 | 成功时返回 |
| --- | --- | --- |
| `prepare` | 校验完整编码，缺少时提示补充。无商品查询 | 参数检查结果或缺失字段 |
| `inspect` | 验证服务权限、调用主体、租户、唯一 SPU 和对象访问权。此步骤可能重复执行 | `allowed`、`tenant_uuid`、`object_uuid`、`object_version` 和完整 `minimum`，见样例。此时不返回商品状态 |
| `read` | 在同一租户内重新核对身份、编码、对象、版本和权限，再读取这件商品的状态 | 当前租户和对象 UUID、**本次 read 的** `operation_uuid`、有效 `receipt_uuid`、`status=completed`、`value=draft` 等 |

- `resource_version` 对应当前插件版本。`object_version` 是商品版本，建议使用覆盖租户、对象、状态、更新时间与当前发布版本的稳定摘要。草稿的 `current_version_id` 可以为空。状态变化必须使旧版本失效。
- `completed` 表示查询完成。商品状态读 `value`。首轮只映射 `draft` → 草稿、`reviewing` → 审核中、`published` → 已发布。其他值先停止展示，补齐双方认可的映射后再开放。禁止附带价格、SKU、购买选项、客户资料或整行记录。
- 找不到、重复、已删除、越权时不给出商品信息。检查后权限或版本变化则拒绝旧请求。复核权限后，按租户、主体、操作号和请求摘要核对重放，保持回执一致。冲突请求须拒绝。结果不确定时先核对原回执，避免重新发起目标读取。

### 7.3 电商补齐插件声明并交给 Core

1. 在 `contracts/capabilities/<完整能力 ID>.yaml` 和 `contracts/schema/{input,output}/<完整能力 ID>.json` 声明三项服务、权限和请求响应。参考 `com.powerx.plugins.ecommerce.product.configuration.read.yaml` 的目录结构。建议用 `commerce.spu_status_inspection:read` 与 `commerce.spu_status:read`，对照 Core 登记后的插件前缀。不要复用管理员权限或扩大原查询的可见范围。若对 API Key 开放，分别声明插件自有的服务权限、能力 ID 和资源范围，明示 `service_actor`、`tenant`，单独审核授权。
2. 核对 `plugin.yaml`、`plugin.d/capabilities.yaml`、`exposure.yaml`、`rbac.yaml` 和实际使用的工具声明。若字段由 `backend/cmd/capability_catalog` 生成，改声明源并检查生成结果，避免手改生成物后丢失。用户可见的提示和名称沿用电商本地化资源。
3. 路由文件用 `lookup` 这条路由，动作 ID 以 `.show` 结尾，唯一目标为 `.read`。在读取能力的 `policy.business_routing.inspect_capability_id` 指向 `.inspect`。交付候选插件版本、文件清单、实际能力 ID、权限码、输入输出 Schema 和测试记录。提供包时附本次提交号与 SHA-256。
4. 按[托管智能体同步规则](plugin_agent_skill_bridge.md#domain-binding)准备 `PowerXECommerce`（`powerx-ecommerce`）。保留 Skill `com.powerx.plugins.ecommerce.spu-status-query`，显示名“电商商品状态查询”。使用只做参数检查的 `.prepare`，缺编码就要求补充。Skill 的 `lookup` 动作映射到 `.read`。`.prepare` 不查库，不代替 `.inspect`，也不能直接让模型调用 `.read`。三项操作完成后还需核对 Skill 绑定与路由。

### 7.4 电商先自行验证

电商已提交第一轮隔离记录，见电商仓库 `docs/contracts/spu-status/README.md`。下列命令供电商在已调度的 Home 隔离工作区复验。先确认使用合成数据，清除真实数据源变量，无外部写入或新服务。

```sh
# 在电商插件仓库根目录执行。plugin-yaml-check 会重新生成声明，请先确认工作区范围。
set -eu
unset COMMERCE_TEST_POSTGRES_DSN TEST_DATABASE_URL DATABASE_URL
make plugin-yaml-check
make manifest-align-check
cd backend
go test -count=1 -v -run '^(TestSPUStatus.*|TestTenantIsolationAndExistingProductQueries|TestProductConfigurationThroughActualRouterAndSchemas)$' ./internal/services/commerce ./internal/router
```

逐项核对新增用例名称和 `PASS`，同时保留旧查询回归。按原路由用例覆盖 `local`、`delegated`。出现无匹配用例、跳过或未知字段丢失时，标记未通过。交接结果按第 8 节填写。

<a id="core-work"></a>

### 7.5 Core 接手后完成真实调用

1. **验包并核对版本**　按[第 7.5 节操作单](ecommerce-spu-status-core.md)核对完整包、安装修订、可执行文件摘要与三项能力。`0.4.15` 完整交付已包含 `runtime.pin_executable: true`。单独使用早期增量提交 `462bd1d` 仍然缺少基线。
2. **按批准范围接入**　确认升级与授权范围后，同步 `skill-sync.json`。Core Root 逐步预检并登记三个定型调用、发布只绑定 `.read` 的 V5 Skill。检查 `powerx-ecommerce` 是否已存在，复用同一托管 UUID。分别确认用户、Agent、成员访问权和具体商品范围。
3. **启用与验收**　由具备该 Agent 访问权的 Root 核对后首次发布路由，回读代次与修订。再按[浏览器操作](../features/024-ai-engineering-skills/usecase-ecommerce-product-status.md)和内部受信任动作各查一次，核对回执、重放及拒绝路径。

[验收记录](../../../specs/024-ai-engineering-skills/ecommerce-spu-status-acceptance.md)分别列出合成数据验证与 [Home 实机验证](../../../specs/024-ai-engineering-skills/ecommerce-spu-status-acceptance.md#home-result)。真实浏览器完成了文本查询、刷新、缺编码澄清和撤销对象授权后的拒绝。受信任动作和原请求重放仅有隔离验证。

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
- 以上为前期样例验证。2026-12-20 的电商真实处理代码隔离联调与 2026-12-21 的 Home 浏览器实测结果见[第 7.5 节](#core-work)。
