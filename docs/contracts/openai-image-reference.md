# OpenAI 兼容网关参考图输入

本合同对应 Core 的 AI Media v2；MediaXStudio 继续使用现有 Framework，不新增人物、阶段造型、分镜或项目 API。

## 调用和输入

入口仍是 `POST /api/v1/tenant/invocations`，`capability_id=com.corex.ai.image.invoke`，`preferred_protocol=core_internal`。`payload.body` 保持 `operation=invoke`、`contract_version=2`、目录返回的 `model_key`（如 `openai/gpt-image-2`）、`inputs/params/idempotency_key`。

- 开启文字生图且没有参考图时，驱动提交 `POST /v1/images/generations`。
- 有参考图时，驱动提交 `POST /v1/images/edits`。模型绑定决定使用 JSON `images[].image_url` 或重复的 Multipart `image[]`。两种请求都保留 `inputs` 中图片的顺序。
- 当前接通 `image_url` 中的 `data:image/png;base64,...`、JPEG/WebP data URL，以及 `image_base64` 的内嵌数据。先严格解码、核验 MIME 和实际图片、尺寸，再规范化为 data URL；不改变像素、不合成或调换参考图。
- 普通远程 HTTP(S) 图片 URL 本轮未开放，返回 `AI_INPUT_UNSUPPORTED` / `reference_requires_data_url`，不由 Core 抓取或静默忽略。
- 型号与供应商保持调用方固定的选择；不会失败后切换型号、改走文字生图或重发其他协议。

官方依据：[Create image edit](https://developers.openai.com/api/reference/resources/images/methods/edit)、[GPT Image 2 参数](https://developers.openai.com/api/docs/guides/image-prompting#gpt-image-2-reference)。PowerX 的具体限额与编码以当前连接的模型绑定和驱动支持范围为准。

## 配置入口与兼容

在 `/settings/ai?view=protocols&modality=image` 进入「模型能力与协议」。先保存连接并读取目录，再按用途选模板。文字生图使用 `openai.images.generations.json.v1`，编辑可选 `openai.images.edits.json.v1` 或 `openai.images.edits.multipart.v1`。只启用编辑时 `requires_image=true`。使用相同协议的新型号，完成配置即可使用。

`backend/config/agents/providers.d/openai.yaml` 保留旧版已登记型号的精确预设。管理员保存的绑定优先，停用后也不会回退。额外连接独立配置，响应中的 `model_key` 可能包含连接 UUID，插件必须原样使用。见[管理员手册](../guides/features/032-ai-model-protocols/guide.md)。

## LiteLLM Flare 图像编辑示例

在没有同名连接冲突的默认连接上，OpenAI 供应商下的在线型号 `openai/gpt-image-2.6-flare` 使用完整的 `model_key=openai/openai/gpt-image-2.6-flare`。第一个 `openai/` 标识供应商，其余部分是网关返回的原始型号。只有租户在线目录包含该精确型号、管理员明确选择生图用途，且授权和连接均有效时，插件才能调用。

- 旧预设沿用 GPT Image 2 的图片输入限制及参数。显式绑定可独立收紧限制，也可以选择其他已支持协议。以下行为对应 Multipart 编辑配置。
- 文字生图继续发送 JSON。有参考图时，驱动把已校验的原始图片字节按序写入 `multipart/form-data` 的重复文件字段 `image[]`，携带实际 MIME。表单中的 `model` 保留 `openai/gpt-image-2.6-flare`。
- 仅在 PowerX 向网关发请求时转换格式。MediaXStudio 仍使用 Media v2，提交 `text` 与内嵌的 `image_url`。插件无法指定上传协议、路径或放宽校验。编辑请求遇到重定向或网关拒绝就返回错误，不尝试改发 JSON 或重新生成。
- 其他在线型号须单独验证编辑能力，名称前缀相似的型号不会自动开放参考图。

## Core 实际限制

| 限制 | 数值 |
|---|---:|
| 参考图数量 | 最多 16 张，可按连接收紧 |
| 单图解码字节 | 5 MiB |
| 全部图片解码字节合计 | 20 MiB |
| 单图像素数 | 36,000,000 |
| 图片调用 JSON 信封及任务快照 | 32 MiB |
| 供应商成功响应 JSON | 128 MiB；超过时明确报错 |

PNG、JPEG、WebP 共享以上限制。数量、字节和像素限制同时生效；16 张不表示每张都可以达到 5 MiB。能力网关仅对 `com.corex.ai.image.invoke` + `core_internal` 开放 32 MiB，其余能力保留 8 MiB。直接媒体入口中的其他模态仍保留 16 MiB。管理端试跑同样允许 32 MiB。反向代理也必须按[入口容量与验收](../guides/features/032-ai-model-protocols/usecase-release.md)核对。

目录 `operations.image_generation` 提供 `input_types/max_images` 和可选的 `max_image_bytes/max_total_image_bytes/max_image_pixels/input_formats/requires_image/verified`。按 `parameter_schema` 与 `defaults` 形成参数。`available` 合并配置、凭据、预算与调用主体授权，`verified` 按文字生图、单图编辑、多图编辑分别记录。旧预设中的 `gpt-image-2-2026-04-21` 与 `chatgpt-image-latest` 显式配置了 JSON 编辑。

## 连接限制与自定义通道

旧供应商连接可选声明 `image_edit_max_images`，值必须为 0..16 的整数：0 关闭参考图；1 仅开放单图；更小限制同时用于目录返回、提交校验与驱动发送。

这些是连接字段，不是生成 `params`。通过现有供应商连接保存机制持久化，不能由插件单次调用传入路径或扩大上限。正常 OpenAI 通道无需新增配置。已有非标准生成 `api_path` 时不会推测对应编辑路径；必须通过连接显式提供 `image_edit_api_path`，只允许固定相对 API 路径，禁止绝对 URL、查询串、片段、模板、通配或路径穿越。编辑请求使用同一连接的 Base URL、API Key 和组织标识。

新绑定只接受模板定义的路径，忽略旧自定义路径。仅支持文件上传的通道应选 Multipart 模板。尚未适配的私有协议应保持关闭。供应商拒绝编辑时保留结构化错误，不自动重试为文字生成。

## 错误与恢复

- 不支持的输入类型、远程 URL、未接通编辑的通道：`AI_INPUT_UNSUPPORTED`。
- 超数量、字节或像素限制：`AI_INPUT_LIMIT_EXCEEDED`。
- 损坏 Base64、MIME 不匹配、图片无法完整解码：`AI_INPUT_INVALID`。
- 非法生成参数：`AI_PARAMETER_INVALID`；错误包含参数位置。
- 图片内容错误在登记任务之前拒绝；驱动发送前使用同一校验再次防御。
- 供应商拒绝：保留 `AI_PROVIDER_REJECTED`、上游状态、业务机器码和供应商请求标识；公共错误不转发原始供应商正文。
- 成功响应损坏或超过响应上限时明确返回错误，不截断后继续解析。

幂等身份仍是租户 + 真实主体 + 能力 + 幂等键；请求摘要包含型号、参数、提示词、完整图片内容与图片顺序。同一键、同一请求返回原任务；换图或调换顺序返回 `AI_IDEMPOTENCY_CONFLICT`。供应商已经接收而响应丢失时保留 `AI_SUBMISSION_OUTCOME_UNKNOWN`，不会自动再次生成；这不等于供应商没有产生费用。

任务读取、SSE 和资产继续使用同一 Core `task_uuid`。恢复先读取权威快照，按 revision 去重，不通过重发生成恢复页面；资产转存可独立恢复。成功后保留 Core 媒体资产 UUID、MIME、大小和 SHA-256，以及供应商请求标识。供应商输入顺序和字节受控通过不等于人物一致性已经真实验收，后者必须检查实际生成结果。

## 验证和部署边界

受控测试使用隔离 SQLite、miniredis、本地模拟供应商及临时媒体目录；不使用日常数据库、真实供应商 Key 或付费模型。

```sh
cd backend && GOWORK=off go test -race ./internal/server/ai/drivers/openai ./internal/server/agent/catalog ./internal/service/ai ./internal/service/agent ./internal/transport/http/openapi/ai ./internal/transport/http/openapi/capability_registry ./internal/service/capability_registry
```

覆盖文字、单图、双图、16 图、顺序、坏图、超限、非法参数、响应大于 8 MiB、服务 Key 目录/授权、幂等冲突、资产读取、响应丢失不重发及现有 SSE 恢复。

本轮沿用已发布的 Media v2 服务能力与授权。模型绑定、任务快照和验证记录需要正式数据库迁移。先排空待执行任务，再更新 Core 与 Web Admin，按照[升级与验收步骤](../guides/features/032-ai-model-protocols/usecase-release.md)核对授权和入口容量。实际双图生成仅在管理员确认费用后执行，记录任务、上游请求和可读资产，独立核验画面效果。

旧版基线见 [2026-11-07 验证记录](evidence/openai-image-reference-validation-20261107.json)。新版隔离验证与待上线项见[交付清单](../../specs/032-ai-model-protocols/tasks.md)。
