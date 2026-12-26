# PowerXECommerce 第二个 Skill 交接单 · 商品总数和最近更新的商品

**2026-12-21，待双方确认的开发方案。** 电商先做第 7.1 至 7.4 节，Core 负责第 7.5 节。新增标识、接口和回执均为提案。现有电商 `0.4.15` 只完成了[按编码查单件商品状态](ecommerce-spu-status-core.md)的智能会话验收。

## 1. 功能背景与目标

用户在 PowerXECommerce 中问「目前我们最新的有多少个商品，给我前十个就行」。一次查询同时返回可见 SPU 总数和最近更新的前十件商品。无需提供商品编码。

**电商先交什么**　先给 Core 一份包含 `limit=10` 的请求、成功与空结果回执、拒绝样例，以及插件怎样限制商品范围的说明。双方先对齐这些字段，再联调签名。查询逻辑和合成数据测试可同时开发。最终交付完整包，插件侧不直接升级 Home。

首版把“最新”解释为**最近更新**，与 SPU 管理列表的默认顺序一致。回复写明排序口径。明确要求“最新创建”“最近上架”或“销量前十”时，不用更新时间代替。

## 2. 角色与范围

| 负责人 | 交付 |
| --- | --- |
| 电商插件 | 复用现有查询逻辑，提供受控的只读列表能力、Skill、路由、回执、测试和完整候选包 |
| Core | 提供可验证的商品范围，核对版本和能力，绑定原 Agent，选择路由，核验并展示列表，负责 Home 升级和会话验收 |
| 业务验收人 | 用同一租户、同一成员和相同可见范围，比对商品管理页与智能会话 |

## 3. 模块关系

```mermaid
flowchart LR
  A["PowerXECommerce · 保留原 UUID"] --> S["已有技能 · 单件状态"] --> C["按完整编码读取"]
  A --> L["新增技能 · 商品列表"] --> Q["可见总数和前 N 条摘要"]
```

## 4. 查询流程

```mermaid
flowchart TD
  I["识别总数或商品列表请求"] --> P["校验返回条数"]
  P --> G{"用户和智能体均有可核验的列表权限？"}
  G -->|否| D["停止，不透露数量或明细"]
  G -->|是| R["同一数据快照统计并读取"]
  R -->|成功且总数为零| E["自然说明没有可显示的商品"]
  R -->|成功且有商品| T["总数和最近更新的商品"]
  R -->|超时或回执异常| U["说明暂时查不到，保留排查记录"]
```

## 5. 双方协作顺序

```mermaid
sequenceDiagram
  participant E as 电商
  participant C as Core
  participant B as 验收人
  E->>C: 输入和回执样例、可执行的商品范围、权限与路由草案
  C->>E: 确认签名字段、范围核验和回执格式
  E->>C: 完整候选包、校验值和隔离测试记录
  C->>B: 获准后接入原智能体，提供验收入口
  B->>C: 核对数字、顺序、空结果和单件查询
```

## 6. 可复用的实现与限制

电商基线为 `release/ecommerce-0.4.15` 的 `aa371fdba593b265e3413ba99858bfafd69f01ed`。从完整基线核对差异，保留原有功能。

- `backend/internal/services/commerce/query.go` 中的 `Service.Query` 已按租户查询 SPU、统计数量并按 `updated_at DESC, id ASC` 分页。复用其筛选、计数和排序，省去购买选项、价格、套餐和 SKU 的加载。
- `backend/internal/services/admin/product/spu/service.go` 中的 `Service.List` 已有名称、编码、状态和更新时间。保留管理端接口原有用户身份和权限。现有 `/plugin/commerce/products/query` 会带出购买配置，不能直接暴露给模型。
- 单件状态的委托只批准一个 `granted_spu_code`。列表需要独立批准的商品范围。不能传空编码、通配符、遍历单件查询或在拒绝后改用通用搜索。

## 7. 开发任务

### 7.1 电商先提交列表合同和合成样例

保留 `PowerXECommerce`、Key `powerx-ecommerce` 和原 Skill `com.powerx.plugins.ecommerce.spu-status-query`。建议新增以下标识。

| 用途 | 建议值 |
| --- | --- |
| Skill | `com.powerx.plugins.ecommerce.spu-list-query` |
| 只读业务路由 | `com.powerx.plugins.ecommerce.product.spu.list.lookup`，分类 `fact_query`，目标为下表的 `read` |
| 能力前缀 | `com.powerx.plugins.ecommerce.product.spu.list.` |
| 插件固定路径前缀 | `POST /api/v1/plugin/commerce/spu-list/` |

| 能力及路径后缀 | 建议的插件本地权限 | 行为 |
| --- | --- | --- |
| `prepare` | `commerce.spu_list_preparation:read` | 仅规范化条数和校验输入，不查库 |
| `inspect` | `commerce.spu_list_inspection:read` | 核验签名委托和商品集合的可见范围，返回范围标识、版本与最低策略，不返回商品和数量 |
| `read` | `commerce.spu_list:read` | 重新核验范围与版本，返回一次查询的结构化回执 |

首版建议模型只传 `{"limit":10}`。默认 10，允许整数 1 到 10。固定取第一页。禁止由模型决定租户、成员、Agent、授权范围、原始排序表达式或接口地址。超出上限时明确提示最多展示 10 件。

以下仅展示 `read` 回执的业务字段，使用合成数据。正式回执另带租户、操作号、回执号、范围标识和范围版本，供 Core 校验。时间采用带时区的 RFC 3339。

```json
{
  "status": "completed",
  "total": 2,
  "items": [
    {"spu_code":"DEMO-02","name":"帆布包","status":"published","updated_at":"2026-12-21T10:00:00+08:00"},
    {"spu_code":"DEMO-01","name":"收纳袋","status":"draft","updated_at":"2026-12-20T09:00:00+08:00"}
  ]
}
```

成功但没有可见商品时返回 `{"status":"completed","total":0,"items":[]}`。未获授权、委托过期、范围变更、查询失败或回执不完整时，禁止返回成功的零条记录。

### 7.2 电商实现查询和授权检查

1. 参考电商 `docs/contracts/spu-status/README.md` 的服务身份和短期签名委托。与 Core 先约定**插件能实际执行的范围过滤条件**及版本。可从显式批准的 SPU ID 集合起步。只有用户和 Agent 均明确获准查看整个租户目录时，才能统计整个目录。范围无法核验就拒绝。
2. 将租户、成员、Agent、能力、操作号、请求体摘要和范围绑定到受信委托。核对有效期和实际安装版本。列表权限与单件权限分开，不追加普通角色默认授权，不扩大 API Key 权限。
3. 让计数和明细读取同一份数据快照。先限定当前租户，排除已删除商品，再按用户与 Agent 授权交集和业务可见性过滤。按不同 SPU 计数，再按更新时间倒序、同时间按 ID 升序取前 N 件。总数在分页前计算。不能先取十件再过滤，也不能把 SKU 当商品。
4. 每项只投影编码、名称、状态和更新时间。业务状态与操作完成状态分开。并发重试同一操作须重新核权，复用已核验回执。操作号相同但参数或范围不同应拒绝。新提问用新操作号。

### 7.3 电商补齐声明和路由

- 补齐 `contracts/capabilities/`、`contracts/schema/input/`、`contracts/schema/output/` 和 `plugin.d/` 下的能力、RBAC 和暴露声明。三项均使用固定的 `service_actor` 服务入口，按租户独立核权。保留 `runtime.pin_executable: true`。
- 在 `skills/spu-list-query/` 提供 `SKILL.md`、`schema.input.json` 和 `schema.output.json`。在其 `locales/zh-CN/` 下提供 `skill-sync.json` 和 `business-routing.v1.json`。附原 Agent 的增量绑定说明。路由示例包含原问句、“商品一共有多少件，列出最近更新的十件”和“最近更新的 3 个商品”。列表不要求 `spu_code`。
- 保留原单件 Skill 和路由。提供合并后的两条路由预览与新修订，不用新文件覆盖旧定义。不得自动创建第二个 Agent、登记授权或启用现有 Agent。
- 电商 `backend/internal/contracts/commerce/spu_status.go` 的 `SPUStatusVersion` 当前固定为 `0.4.15`。新包需同步检查原单件接口的 `resource_version`、Skill 版本声明和 Core 绑定。提供新版本下单件查询仍可调用的测试证据，不能直接去掉版本校验。

### 7.4 电商自测和交付

在 Home 已调度的电商隔离工作区，使用合成租户和模拟委托。参考原单件测试入口，建议把新增用例命名为 `TestSPUList...`。清单生成会写入工作区，核对实际差异。确认命令输出实际执行了新旧两组用例。

```sh
set -eu
unset COMMERCE_TEST_POSTGRES_DSN TEST_DATABASE_URL DATABASE_URL
make plugin-yaml-check
make manifest-align-check
cd backend
go test -count=1 -v -run '^TestSPU(Status|List)' ./internal/services/commerce ./internal/router ./internal/transport/http/plugin/skills
```

有已获准的本机模拟环境时，可用无委托请求验证拒绝逻辑。下例针对拟新增的路由，只用于服务已注册后的负例。预期为 401 或 403，正文不含数量和明细。404 代表路由尚未就绪。

```sh
curl -i -X POST "${TEST_PLUGIN_ORIGIN:?使用获准的本机测试入口}/api/v1/plugin/commerce/spu-list/read" \
  -H 'Content-Type: application/json' --data '{"inputs":{"limit":10}}'
```

交付完整候选包 `package.tar.gz`、版本、源提交、包和后端程序 SHA-256、与 0.4.15 的权限及文件差异、回退说明。建议在电商 `docs/contracts/spu-list/` 放置独立能力绑定表、委托字段说明、成功、空结果、越权和恢复样例及测试记录。用合成值，排除真实凭据和商品。由 Core 负责安装。

### 7.5 Core 接手

1. 当前 [单件合同](../../../backend/internal/contract/spustatus/contract.go) 固定了 0.4.15、三个能力和文件摘要。[单件 Skill](../../../backend/internal/contract/spustatus/skill.go) 也核验版本和内容。双方核对新包中原单件版本检查和新列表文件，先完成兼容验证。
2. 增加可核验的列表范围和签名委托，映射三个 `core_internal / INVOKE` 操作到固定路径，登记 Skill 的执行目标和辅助检查。保留原 UUID、其他技能和授权，合并发布新路由。按实际批准范围核对用户与 Agent 的授权及启用状态。
3. 扩展[现有回执核验](../../../backend/internal/service/agent_routing/execute.go)。单件回执只映射一个状态值。列表需要独立校验范围、操作号、非负总数和明细，首屏条数应等于 `min(total, limit)`。商品名称作为数据处理。禁止把整段 JSON 拼入单件状态值，禁止拿任务完成数当商品数。
4. 在批准的 Home 版本和授权范围内，进入 **智能体 → 智能会话 → PowerXECommerce → 新建会话**，发送第 1 节原问句。对照 **电商中台 → 商品中心 → SPU 管理** 的相同范围和排序，检查刷新回读、撤权和原单件技能。打开旧会话只验证历史展示。

## 8. 验收标准

| 合成场景 | 必须看到的结果 |
| --- | --- |
| 可见 23 件，另有已删除、其他租户或未授权商品，部分 SPU 有多个 SKU | 回复“你有权限查看的商品共 23 件。以下是最近更新的 10 件。”只列 10 条正确摘要 |
| 可见 3 件，要求前 10 件 | 总数 3，显示 3 条。更新时间相同时顺序稳定 |
| 可见 23 件，要求最近 3 件 | 总数仍为 23，显示 3 条 |
| 已获列表权限，查询成功且可见 0 件 | 回复“当前可查看的范围内还没有商品。”没有红色失败条 |
| 单件权限有效，列表未授权，或用户、Agent 任一无权 | 不泄露数量和明细，不误报零。已确认缺少权限时说明缺少列表查询权限 |
| 只有单件问题，或明确提供商品编码查询状态 | 继续走原单件路由，不自动枚举商品 |
| 服务超时、委托过期、伪造参数、范围变更、回执不一致 | 不输出未经核验的数字，保留诊断原因。故障时提示稍后重试 |
| 并发恢复、刷新、再提问 | 同操作不重复读取，刷新不重发，新提问重新核权并查最新数据 |

## 9. 实现位置

电商路径相对电商仓库。新列表文件建议与原单件文件并列。

| 任务 | 现有参考 |
| --- | --- |
| 列表计数、排序、轻量字段 | 电商 `backend/internal/services/commerce/query.go`、`backend/internal/services/admin/product/spu/service.go` |
| 委托、请求、回执与路由 | 电商 `backend/internal/{contracts,services,transport/http/plugin}/commerce/spu_status.go`、`backend/internal/router/spu_status_test.go` |
| 清单与技能 | 电商 `backend/cmd/capability_catalog/main.go`、`skills/spu-status-query/`、`docs/contracts/spu-status/` |
| 授权和调度 | Core [对象授权](../../../backend/internal/service/agent_routing/spustatus/scope.go)、[固定调用](../../../backend/internal/server/agent/bootstrap/spu_status.go)、[路由约定](agent-business-routing.md) |

## 10. 排障

追问商品编码先看路由是否误选单件。总数等于十时核对计数是否在分页前。只见“已连接”时核对 Agent 是否启用、列表路由是否生效、用户与 Agent 是否均获准。使用操作号和回执号排查，不记录服务凭据。

插件返回结构化业务结果和可区分的拒绝原因，Core 负责组织自然语言。若已核实当前版本缺少该技能，就说明“我暂时还不能统计商品总数或列出最新商品。你可以在商品中心的 SPU 管理里查看。”不能仅凭通用的 `routing.unavailable` 推断用户无权、插件缺少技能或商品数为零。

## 11. 回退

上线前留存原包、能力与路由修订、绑定和授权快照。若新版本影响原单件查询，暂停新列表路由，由 Core 按已批准方案恢复兼容的插件与 Core 版本、原路由和绑定。核对原有授权和单件查询，保留原会话。

## 12. 变更记录

2026-12-21，基于电商 0.4.15 和 Core 024 的开发交接草案。尚未接入、安装或授权列表查询。
