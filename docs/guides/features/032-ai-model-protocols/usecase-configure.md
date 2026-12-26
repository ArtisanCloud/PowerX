# 配置连接、模型与试跑

[返回使用手册](guide.md) · [插件调用](usecase-consume.md) · [发布验收](usecase-release.md)

## 从页面配置新型号

以 LiteLLM 上的 `openai/gpt-image-2.6-flare` 为例，以下步骤也适用于网关返回的其他 ID。具体模板应以该网关支持的报文为准。

| 操作 | 成功判据 | 遇到问题时 |
|---|---|---|
| 在 `/settings/ai` 点击「模型能力与协议」，选环境和 OpenAI，切换到「供应商连接」或「新建连接」 | 能看到连接名称和当前是否为默认连接 | 确认租户、管理员角色及迁移状态 |
| 输入名称、网关类型、API 根地址和密钥。点击「测试连接」 | 「地址和密钥验证通过。」或「网关可访问，未使用密钥。」 | 核对地址、证书及鉴权。修改地址后必须为新地址输入密钥 |
| 在「请求限制、预算与允许的协议」设置允许模板和上限，点击「保存连接」 | 「连接已保存。请读取目录后选择型号。」 | 若提示版本冲突，重新加载后核对另一位管理员的变更 |
| 在「模型能力与协议」选择「图像生成」，点「读取模型目录」并选完整 ID | 列表显示上游原始 ID，当前连接有更新时间 | 模型缺少用途元数据时仍可选。检查当前凭据的目录权限，不能凭名称推测协议 |
| 开启「文字生图」和「参考图生图与图片编辑」，按该网关选择 Multipart。展开「查看固定请求格式」 | 编辑字段为 `image[]`，编码为 `binary` | 无可用选项时先检查连接允许的模板与数量上限 |
| 在「参数与限制」选择允许的格式、尺寸、质量及默认值。例为 8 张、单张 5 MiB、总计 20 MiB、每张 3600 万像素 | 「检查参数」显示检查通过及实际生效限制。点击「保存模型配置」显示新版本 | 保存前的检查只读已同步的目录。超过驱动硬上限、默认参数不在枚举内时先修正 |
| 切换「图像能力验证」，选择文字、单图或多图，输入提示词，按顺序选图 | 点击「开始试跑」后显示「确认付费试跑」。取消不会提交 | 每一项需独立验证，仅在允许产生费用后点「确认费用并执行」 |
| 查看任务、上游状态、耗时和媒体资产 UUID | 选定项目验证成功，其他未运行项目保持未验证 | 上游结果不明时先查原任务和供应商记录。禁止换协议重发 |

默认连接共享旧版设置的凭据。新增的独立连接有自己的 UUID、密钥、目录和限制。OpenAI 使用 Bearer。OpenAI Compatible 还可选「无鉴权」，保存时会清除此连接的已存密钥。切回 Bearer 需要重新输入。测试连接不保存，读取目录只更新该连接的目录快照。两者都不调用生成接口。

## 六个受控模板

所有模板使用 POST。以供应商 API 根地址为前缀，兼容末尾已有或缺少 `/v1`。路径、字段、鉴权头和序列化器由 Core 固定。

| 模板 ID | 路径 | 用途与约束 |
|---|---|---|
| `openai.images.generations.json.v1` | `/images/generations` | 文字生图，JSON |
| `openai.images.edits.json.v1` | `/images/edits` | 按序写入 `images[].image_url`，使用 data URL |
| `openai.images.edits.multipart.v1` | `/images/edits` | 按序写入重复的 `image[]` 文件字段，保留 MIME |
| `openai.chat.completions.v1` | `/chat/completions` | 文本或单图视觉理解，按消息传递 |
| `openai.responses.v1` | `/responses` | 文本或单图视觉理解，使用 Responses 输入和输出事件 |
| `openai.audio.speech.v1` | `/audio/speech` | 文本转语音，要求音色，返回二进制音频并转存资产 |

「查看固定请求格式」显示当前模板和上游字段。协议版本固定这些映射，更新参数时只能选择受支持的值。

| 业务字段 | 上游字段 |
|---|---|
| 图像 `model/prompt/size/quality/n/background` | 保留原字段名，`format` 映射到 `output_format` |
| 对话 `messages/max_tokens` | Chat 使用 `messages/max_tokens`，Responses 使用 `input/max_output_tokens` |
| 对话 `model/temperature/top_p/stream` | 两个模板均保留原字段名 |
| 语音 `prompt/format` | 映射到 `input/response_format`，`model/voice/speed` 保留原字段名 |

编辑与参考图生图共享同一协议。最大参考图数为 1 时只允许单图。只启用编辑时纯文字请求返回 `AI_REFERENCE_REQUIRED`。透明背景要选择 PNG 或 WebP。Mask 控件暂不可用，当前驱动没有 Mask 输入合同。对话与视觉理解可设置 Token 上限、温度和 Top P 等默认值。语音要求默认音色，支持 MP3、WAV、FLAC、Opus、AAC 和 0.25 到 4 倍语速，文本限制为 4096 个字符。管理页的付费试跑仅覆盖图像。

字段依据可参阅 [Responses 创建](https://developers.openai.com/api/reference/resources/responses/methods/create/)、[流式事件](https://developers.openai.com/api/docs/guides/streaming-responses/)、[视觉输入](https://developers.openai.com/api/docs/guides/images-vision/)、[语音合成](https://developers.openai.com/api/reference/resources/audio/subresources/speech/methods/create/)及[图像编辑合同](../../../contracts/openai-image-reference.md)。各网关支持的子集须独立确认。

## 管理接口

基址为 `/api/v1/admin/agents/settings`。使用当前租户管理员 JWT。普通请求体不超过 128 KiB，试跑上限为 32 MiB。除试跑由请求体提供 `env`，其余接口均在查询参数中提供 `env`。不接受任意路径、鉴权头、请求方法或脚本。

| 方法和后缀 | 输入 | 结果 |
|---|---|---|
| GET `/connections` | `provider` | `connections/templates/connection_defaults/image_options/quota_targets` |
| POST `/connections/probe` | 连接草稿 | 仅检查可达性和鉴权 |
| PUT `/connections` | 连接草稿，新建时不带 UUID 和版本 | `connection_uuid/connection_version/has_key` 等脱敏字段 |
| GET `/model-bindings` | `provider/connection_uuid/modality/app` | 当前 `catalog` 与 `verifications` |
| POST `/model-bindings/refresh` | 同上四字段，放入 JSON | 读取并保存上游目录及更新时间 |
| POST `/model-bindings/check` | 模型配置草稿 | `effective/operation/config_digest`，不保存 |
| PUT `/model-bindings` | 同上，新增 `version=0`，修改传原版本 | `binding_uuid/version/model_key/config_digest` 等 |
| POST `/model-bindings/trials` | `env/kind/binding_uuid/config_digest/model_key/inputs/idempotency_key/confirm_cost` | 正式 Media v2 任务，出图数量固定为 1 |

连接草稿使用 `provider/primary/base_url/organization/auth_scheme/api_key/policy`。更新时携带原 `connection_uuid/connection_version`。以服务返回的 `connection_defaults` 为起点，填写 `name`、`gateway_type` 和允许的协议。可配置 `timeout_seconds` 为 1 到 300，`max_request_bytes` 为 65536 到 33554432，另可按相同环境的账本设置 `quota_profile_id`。

### 只读检查示例

先从页面保存一条连接，读取模型目录。以下命令在已设置 `POWERX_ORIGIN`（仅域名与协议）、`ADMIN_JWT` 和 `CONNECTION_UUID` 的终端执行，需要 `jq`。不要把密钥写入脚本或日志。示例仅检查新绑定，不保存、不试跑。

```sh
root="$POWERX_ORIGIN/api/v1/admin/agents/settings"
connections=$(curl -fsS -H "Authorization: Bearer $ADMIN_JWT" \
  "$root/connections?env=dev&provider=openai")
version=$(printf '%s' "$connections" | jq -er --arg id "$CONNECTION_UUID" \
  '.data.connections[] | select(.connection_uuid==$id) | .connection_version')
jq -n --arg id "$CONNECTION_UUID" --arg v "$version" '{
  provider:"openai", connection_uuid:$id, connection_version:$v, app:"",
  modality:"image", model:"openai/gpt-image-2.6-flare", version:0, enabled:true,
  policy:{
    protocol:"openai.images.generations.json.v1",
    edit_protocol:"openai.images.edits.multipart.v1",
    max_images:8, max_image_bytes:5242880, max_total_image_bytes:20971520,
    max_image_pixels:36000000, input_formats:["png","jpeg","webp"],
    sizes:["1024x1024"], formats:["png"],
    qualities:["auto","low","medium","high"], max_count:1
  },
  defaults:{size:"1024x1024",format:"png",quality:"auto",n:1}
}' | curl -fsS -H "Authorization: Bearer $ADMIN_JWT" -H 'Content-Type: application/json' \
  --data-binary @- "$root/model-bindings/check?env=dev" | jq '.data | {discovered, max_images:.effective.max_images}'
```

在当前目录包含该型号且连接允许 8 张图时，预期片段为 `{"discovered":true,"max_images":8}`。若连接仅允许 3 张，预期为 3。将 `max_images` 改为 17 应返回 HTTP 422，错误代码 `AI_MODEL_CONFIGURATION_INVALID`。

## 试跑状态与恢复

`kind` 为 `text_to_image`、`image_edit`、`multi_reference`，分别要求 0、1、至少 2 张参考图。必须确认费用、使用已保存的版本摘要，并有生成与任务读取权限。成功后仍要核对资产和实际效果。保存新版本后旧验证保留为 `stale`。清单向插件返回每种能力的布尔结果，详细耗时和上游状态仅供管理端核对。

发生网络中断时，已取得任务 UUID 的页面按 revision 恢复事件。提交响应丢失时，页面可用原请求和原幂等键恢复。若已收到 `AI_SUBMISSION_OUTCOME_UNKNOWN`，保留任务，核对上游计费和请求记录。不要创建新幂等键尝试找回结果。
