# PowerXECommerce 第 7.5 节接入与实机验收

**2026-12-20 的下一步由电商发布负责人完成。** 先交可复现的 `0.4.15` 完整包和两份校验值。Home 在用版本为 `0.4.14`，业务人员暂时不用配置、授权或重启。需要转交任务时直接复制[交接单开头两段](ecommerce-spu-status-handoff.md)。

- [电商如何出包](#package) · [Core 如何验包](#check) · [管理员登记及授权](#admit) · [双方委托合同](#delegation) · [真实用户如何验收](#browser)
- [已完成的隔离联调与测试证据](../../../specs/024-ai-engineering-skills/ecommerce-spu-status-acceptance.md) · [浏览器逐步操作](../features/024-ai-engineering-skills/usecase-ecommerce-product-status.md)

<a id="package"></a>

## 1. 电商交什么

1. 在电商仓库确认 `0.4.14` 完整基线，合入 `462bd1d52793f30d287669789b4fc3fd349ed3d4` 的 37 个文件变更。这个交接提交依赖工作区中的商品服务等代码。只检出该提交缺少 `backend/internal/services/commerce/service.go` 等基础文件。在干净、可复现的已核准提交上构建，不把其他开发改动、私有配置或密钥装入包。
2. 在 `plugin.yaml` 已有的 `runtime` 下增加 `pin_executable: true`。保留 `kind: process`、`entry: backend/bin/plugin`、其他运行字段和 `endpoints.http_base_path: /api/v1`。检查生成清单、合并结果和最终包。固定程序文件后，Core 才能证明当前进程与所审程序一致。
3. 在电商已登记、已调度的 Home 构建目录按本仓库流程运行清单校验、回归和构建。当前电商工作区 `make-files/build.mk` 对应的完整目录目标为 `make dist PLATFORM=linux TARGET_ARCH=amd64 DIST_VERIFY=1 DIST_COMPACT=1`，须先核对核准提交仍具备同一目标、依赖锁和构建参数。它会重建输出目录，请只在此次私有构建任务执行。仅有描述文件的 `.pxp` 无法用于本次安装。
4. 交 `dist/0.4.15/package.tar.gz`、完整源码提交、依赖锁和构建记录、包内文件清单、**压缩包 SHA-256** 和 **压缩前 `backend/bin/plugin` SHA-256**。两份摘要分别从已核准产物计算，运行接入只用后者。确认升级是否会执行 `backend/bin/migrate`，已有 `integration_idempotency_records` 是否可用，列清需要的迁移、持久化影响与回退步骤。商品只读，电商仍会持久化幂等回执，Core 会记录会话和操作。
5. 告知测试负责人哪位已获准成员可以查看哪个专用 SPU，给出一对可查和不可查的编码及预期结果。通过受控渠道交接范围，不在文档里放真实账号或业务数据。无需新增 Agent、变更共享库或自行在 Home 安装。

包内以下文件均从 `payload/` 算起。

| 内容 | 必须核对 |
| --- | --- |
| 运行入口 | `plugin.yaml`、`backend/bin/plugin`、`backend/bin/migrate` 和完整 `web-admin/.output/`（含 `server/index.mjs`） |
| 目录和权限 | `plugin.d/` 下的 `capabilities.yaml`、`rbac.yaml`、`exposure.yaml`、`agent_tools.yaml`、`events.yaml`。保留已有能力和授权声明 |
| 三项能力 | `contracts/capabilities/<能力 ID>.yaml` 及 `contracts/schema/{input,output}/<能力 ID>.json`，共 9 个文件 |
| 通用 Agent 的首个 Skill | `skills/spu-status-query/` 下的 `SKILL.md`、`schema.input.json`、`schema.output.json`，以及 `locales/zh-CN/` 下的 `skill-sync.json`、`business-routing.v1.json`、`agent-draft.json` |

<a id="check"></a>

## 2. Core 收到包后先做只读检查

在已调度的 Home 验包任务中，从包含本次变更的 Core 源码根目录执行。`ARCHIVE` 指向交付的只读本地文件，两个摘要取自独立核准的交付记录。`ARCHIVE_SHA256` 是压缩包的摘要，`PLUGIN_SHA256` 是包内 `backend/bin/plugin` 的摘要。Home 使用 Python 3 和 PyYAML，Mac 不运行此脚本。

```sh
python3 -IB scripts/dev/check-ecommerce-spu.py "$ARCHIVE" \
  --archive-sha256 "$ARCHIVE_SHA256" --plugin-sha256 "$PLUGIN_SHA256"
```

[验包工具](../../../scripts/dev/check-ecommerce-spu.py)只读归档，不落地解包、不运行插件。退出码 0 时记录输出的 `implementation_sha256`。检查包括两个摘要、目录结构、程序头及执行位、必需的清单字段、两份完整索引和已审的 15 个能力与 Skill 文件。工具无法证明来源可信、完整管理端可用或程序可启动。摘要或清单不同先交双方审查，禁止手工补包、替换版本号或绕过校验。

**进入运行环境前**，按 项目 `AGENTS.md` 和本机 `docs/ops/home-development-and-release.md` 的 Home 开发与发布规则确认开发后端已包含本次变更，确认插件升级、可能的迁移、配置挂载、租户和最小授权均在批准范围内。在 Home 的 `/data/backups/migrations/PowerX/<时间>-<任务>/` 保留所需回退资料，核对当前可用版本和其他租户影响。使用 Core 现有安装型插件升级入口。升级后先核对三款插件的 API、管理端和健康状态，再核对该租户的成功安装 UUID、修订、运行版本和进程摘要。不得为验收新建租户、数据库或第二套服务。

<a id="admit"></a>

## 3. 管理员如何登记

以下是**通过验包并获准变更后**的操作。使用 [Home](https://powerx.home.test) 的管理端登录态，在同一个 `dev` 测试租户内用获准的 API 客户端执行。下表路径均相对 `https://powerx.home.test/api/v1`。使用有效的 Root 用户和成员身份。不要把登录令牌、委托凭据或完整响应粘贴到交接记录。`{skillId}` 固定为 `com.powerx.plugins.ecommerce.spu-status-query`，`{uuid}` 为此租户的 Agent UUID。

### 3.1 同步首个 Skill

使用 `POST /admin/skills/plugin-registry/{skillId}/sync`，请求体原样使用安装包 `skills/spu-status-query/locales/zh-CN/skill-sync.json`。核对路径与请求体 `skill_id` 一致，返回 `data.powerx_skill_id` 等于上面的 Skill ID，`version=0.4.15` 且 `status=published`。两种摘要的对象不同。

| 对象 | 预期值 |
| --- | --- |
| 规范化的注册清单 | `sha256:d8e37b75a3e48946d043f621c3f1b288310bdf03ee55ef684d3f261b320ef19a` |
| 已发布定义对应的 `SKILL.md` | `sha256:1939dfe70e443d5bf2b4620af20ab9b0fcdd4cc24632613807787e523b5fb104` |

普通插件 Skill 发现接口不自动覆盖这个受控条目。原有[托管同步](plugin_agent_skill_bridge.md)的 `_scope.plugin.skill_registry.sync` 与 `_scope.plugin.agent_registry.sync` 仍分开检查，二者都不赋予路由发布权。

### 3.2 每次先预览，核对后只走一步

1. 发送 `GET /admin/skills/{skillId}/routing-admission?implementation_sha256=sha256%3A<程序摘要>`。把 `<程序摘要>` 换成 64 位小写十六进制值。无正文，无其他参数。每次先核对 `data.tenant_uuid`、`env`、`installation_uuid`、`installed_revision`、`plugin_id`、`version`、`implementation_sha256`、`skill_id` 与当前环境。
2. 只对下表允许提交的阶段，核对所列能力与当前影响后，发送 `PUT /admin/skills/{skillId}/routing-admission`。去掉查询串，`Content-Type` 用 `application/json`。仅发送刚才 `data` 中的以下三个字段。不要提交全部预览、路由 JSON、业务参数或权限。
3. 每步完成后重新 GET。身份、授权、程序代次或审核摘要变化时重新核对。请求超时也先查当前阶段，避免重复提交。

```json
{
  "stage": "capabilities",
  "implementation_sha256": "sha256:<程序摘要>",
  "review_sha256": "sha256:<本次预览的审核摘要>"
}
```

| GET 返回的 `stage` | 该做什么 | 如何确认 |
| --- | --- | --- |
| `capabilities` | 核对安装时写入的 3 条独立 IAM 声明。确认本租户还没有这 3 条注册，再 PUT | 首次发布或复用全部匹配的全局能力，只为当前租户登记这 3 个调用。回读每项 UUID 和服务通道。已有完整注册可直接进入下一步 |
| `definition` | 核对 3 项能力和 Skill 摘要，PUT 发布本租户工具合同及 V5 Skill 定义 | 有 `definition_revision_uuid`。工具清单中只有 `.read`，绑定程序、能力与合同。参数准备和对象核验单独执行 |
| `agent_binding` | **不 PUT**。按 3.3 复用或登记托管 Agent，核对授权和启用状态 | 只有一个同租户、同 Key、同插件的记录。绑定和启用后预览进入 `routing` |
| `routing` | 具备该 Agent 访问权的 Root 核对 `agent_uuid`、`route_digest` 和 `generation` 后 PUT | 首次发布包内第 1 版路由。禁止覆盖已有差异、已停用的记录或其他路由 |
| `active` | **不 PUT**。回读并留存上述字段和 `routing_revision_uuid`，再做业务验证 | 再次 GET 修订和代次一致。此状态只说明已登记 |

此入口只处理这一个已经审核的 Skill。缺少一部分注册、已有冲突、升级或停用需要单独复核。定义与合同在同一数据库事务内提交。按内容寻址的 `SKILL.md` 可能在数据库回滚后保留，重试只复用内容相同的对象。不要手工清除共享存储。接口合同见 [OpenAPI](../../../specs/024-ai-engineering-skills/contracts/http-openapi.yaml)。

### 3.3 复用通用智能体并分别核权

1. `GET /admin/agents?env=dev&owner_plugin_id=com.powerx.plugins.ecommerce` 查全部状态，按 `powerx-ecommerce` 精确查找。已有同一托管记录就保留 UUID。需要补绑时使用 `PATCH /admin/agents/{uuid}?env=dev`，指定 `expectedOwnerPluginId`，`skillIds` 传**当前全部要保留的 Skill 加本项**。列表会整体替换，先记录原绑定和授权，重同步后复核差异。Key 冲突或归属不符时停下。
2. 确认没有记录且获准创建时才用 `POST /admin/agents`，正文原样使用 `locales/zh-CN/agent-draft.json`。核对 `env=dev`、`name=PowerXECommerce`、`status=draft`、`managedByPlugin=true` 和 `ownerPluginId=com.powerx.plugins.ecommerce`。若创建返回绑定失败，先查是否已经留下草稿，保留原 UUID。检查租户模型和 Agent 设置可用。
3. `GET /admin/agents/{uuid}/grants?env=dev` 核对。首次绑定本 Skill 仅带来目标 `.read` 的 Agent 授权。`.prepare` 和 `.inspect` 需要按审批分别补齐。每个 `capability_uuid` 取最新预览 `data.capabilities[完整能力 ID]`，使用 `PATCH /admin/agents/{uuid}/grants?env=dev` 仅发送缺少的项。示例如下。

```json
{
  "grants": [
    {"capability_uuid":"<prepare UUID>","permission_code":"com.powerx.plugins.ecommerce.commerce.spu_status_preparation:read","enabled":true},
    {"capability_uuid":"<inspect UUID>","permission_code":"com.powerx.plugins.ecommerce.commerce.spu_status_inspection:read","enabled":true}
  ]
}
```

4. `GET /admin/agents/{uuid}/access-grants?env=dev` 核对可使用 Agent 的成员或角色。需要单独授予获准测试成员时，对同路径 PATCH，正文为 `{"grants":[{"subject_type":"member","subject_uuid":"<成员 UUID>","enabled":true}]}`。成员 UUID 与用户 UUID 分开核对。
5. 通过现有租户 IAM 流程核对用户具有第 4 节列出的三条本地权限，来源为 `plugin:com.powerx.plugins.ecommerce`。不扩大默认角色，不增加 API Key 范围。核准第 4 节的商品范围。经批准后 `POST /admin/agents/{uuid}/enable?env=dev`，回读两组授权，使用对应用户核对 `GET /admin/agents/{uuid}/my-effective-permissions?env=dev`。实际商品查询时 Root 也需要有效的成员、访问、能力和对象授权。
6. 回到 3.2，核对 `routing` 并发布。以后新增库存、订单等功能沿用同一 Agent，另审新的 Skill、能力和路由。本次入口只发布当前商品状态路由。

<a id="delegation"></a>

## 4. 两边如何核对签名和对象权限

能力前缀为 `com.powerx.plugins.ecommerce.product.spu.status.`，三个能力的合同版本都是 `1.0.0`。Core 只允许每个能力绑定一个 `core_internal / INVOKE / service_actor / tenant`。实际插件路径均为 `POST /api/v1/plugin/commerce/spu-status/<后缀>`，不转发用户的请求头、地址或任意正文。

| 能力与 HTTP 后缀 | Core 内部地址 | 用户 IAM 与服务凭据中的插件本地权限码 |
| --- | --- | --- |
| `prepare` | `core://plugin-routing/v1/prepare` | `commerce.spu_status_preparation:read` |
| `inspect` | `core://plugin-routing/v1/inspect` | `commerce.spu_status_inspection:read` |
| `read` | `core://plugin-routing/v1/target` | `commerce.spu_status:read` |

**对象范围需要另行批准。** 电商要求 `granted_spu_code` 来自可信授权。当前实现使用 Core 进程环境变量 `POWERX_SPU_STATUS_GRANTS_FILE` 指向包外的私有、只读常规文件，建议文件权限 `0400`，使用绝对路径。现有环境尚未接入。若需首次增加配置或挂载，先核准变更范围与回退方式。下面是格式示例，尖括号内全部取审批与回读值。示例商品不代表真实授权。

```json
{
  "schema": "powerx.ecommerce.spu-status-grants/v1",
  "approvals": [{
    "approval_uuid": "<审批 UUID>",
    "env": "dev",
    "tenant_uuid": "<租户 UUID>",
    "user_uuid": "<用户 UUID>",
    "member_uuid": "<成员 UUID>",
    "agent_uuid": "<本租户 PowerXECommerce UUID>",
    "installation_uuid": "<成功安装 UUID>",
    "installed_revision": "<实际安装修订>",
    "implementation_sha256": "sha256:<程序摘要>",
    "spu_code": "PX-DEMO-001",
    "expires_at": "<UTC RFC3339 到期时间>"
  }]
}
```

- 每次按完整身份、安装、程序和精确编码核对一条未过期审批。文件缺失、路径指向符号链接文件、文件超过 1 MiB、组或其他人可写、重复审批号、同一范围命中多条有效审批均拒绝。不要从问句、模型或插件草稿生成审批。撤销时按审批流程移除对应项，检查进程看到更新后的文件。
- 使用 Core 的 `Auth.Issuer` 和 `Auth.JWTSecret` 与插件的委托校验配置对齐。HS256，`sub=powerx:business-routing`，唯一 `aud=plugin:com.powerx.plugins.ecommerce`，`tid` 为当前租户，`plats` 只有 `service`，每次仅带当前操作的本地权限码。不得携带用户登录令牌、Root 或通配权限。
- 电商允许最长 60 秒，Core 采用**最多 10 秒**，还受请求截止时间和对象审批到期时间限制。`inspect` 和 `read` 各用独立操作号。签名的 `business_routing` 绑定 `agent_key`、`agent_uuid`、`user_uuid`、`capability_id`、`operation_uuid`、最终 HTTP 正文字节的 `body_sha256`、已获准的 `granted_spu_code`、`user_allowed` 与 `agent_allowed`。读取带回检查所得对象和版本。
- Core 在发起调用、接收结果及业务路由重放、当前结果和历史回读时核权。**已签发的短期凭据尚不能由插件在线即时吊销。** 若要求撤权瞬间连在途调用也必须停止，双方须先接入在线逐次核验并复测。在此之前不要把短有效期写成即时吊销保证。

<a id="browser"></a>

## 5. 业务与 Core 如何一起验收

1. **业务验收人**　在同一测试租户进入“电商中台 → 商品中心 → SPU 管理”，精确核对获准编码、状态与时间。不要新建或编辑商品。到[智能体管理](https://powerx.home.test/settings/ai/agents)筛选“插件托管”和“启用”，找到 **PowerXECommerce**。点卡片上的双气泡“智能会话”，核对选中的 Agent，再新建会话。
2. 把下面的占位符替换为刚才的完整编码，先问“请查询电商 SPU 编码为 <编码> 的商品当前是什么状态。”再用新问题问“商城中 <编码> 这件 SPU 现在是什么状态？”不要在问题里写正确答案。两次均应和后台一致，答复不得披露价格、SKU、权限或内部标识。
3. **Core 验收人**　核对每次新问题的运行号、操作号、插件回执、目标读取次数和租户归属。以同一运行号重放或刷新，新增 `read` 应为 0。再次提问使用新操作号并各读取一次。`prepare` 和 `inspect` 允许重复。另由受信任的内部入口通过 `runtime.ContextWithBusinessAction` 注入 `{"action":"com.powerx.plugins.ecommerce.product.spu.status.show","inputs":{"spu_code":"<编码>"}}`。动作与文字应命中同一路由和对象。不要在会话框粘贴动作 JSON。
4. **双方一起**　验证缺编码需要补充，前缀、错编码、另一租户或无权用户不得得到状态。使用获准的拒绝样本，不能为了测试任意改授权。已审的撤权演练要同时核对新问、重放及业务路由历史回读，禁止回退到模糊搜索。对照[浏览器验收表](../features/024-ai-engineering-skills/usecase-ecommerce-product-status.md)留存脱敏记录。只拿到一段正确的文字仍算待核实。

## 6. 停在哪里，谁来处理

| 现象 | 下一步 |
| --- | --- |
| 验包失败或缺可用旧版 | 电商补齐完整包、清单、哈希和回退资料。保留原服务 |
| 接入接口 400 或 404 | Core 核对部署版本、Skill ID、摘要格式、请求体字段和请求方法 |
| 401 或 403 | 管理员核对当前身份、租户成员和 Agent 访问权。同步用的服务密钥不能发布路由 |
| 409，前置条件缺失 | 按安装记录、运行进程固定、能力声明、注册清单、Skill 文件和合同逐项核对 |
| 409，审核内容变化 | 重新 GET 核对版本、权限和修订。禁止覆盖其他人的发布、停用或升级结果 |
| 请求超时或服务端错误 | 用追踪号核对已完成步骤及是否已有回执。先回读再决定是否重试 |
| 已有路由却查不到 | 依次检查成员访问、三项用户权限、三项 Agent 授权、对象审批、程序摘要及委托验证。仅记录拒绝阶段 |
| 更新影响其他插件或回读不一致 | 停止新增请求。按审批范围收回本次对象授权，在已登记入口恢复上一可用版本。若有迁移先核对数据兼容性，不直接降级、不卸载共享插件。恢复后复查各插件 API、管理端和授权差异 |
