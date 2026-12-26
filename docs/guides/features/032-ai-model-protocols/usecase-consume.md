# 插件读取模型目录、调用与恢复

[返回使用手册](guide.md) · [Media v2 合同](../../../contracts/ai-media-v2.md) · [OpenAPI](../../../contracts/ai-media-v2.openapi.yaml)

## 只读检查

使用当前环境和租户已授权的 Host API Key 或已安装插件的 STS。Host 端只需要 Core 凭据，供应商密钥由 Core 保管。下面命令使用 API Key 语法，`POWERX_ORIGIN` 只包含协议、主机和端口。先在受控终端注入环境变量，关闭命令跟踪，不把密钥写入版本库。

```sh
curl -fsS "$POWERX_ORIGIN/api/v1/tenant/invocations" \
  -H "Authorization: ApiKey $PX_GATEWAY_API_KEY" -H 'Content-Type: application/json' \
  --data-binary '{
    "capability_id":"com.corex.ai.catalog.models.read",
    "preferred_protocol":"core_internal",
    "payload":{"body":{"operation":"list_models","provider":"openai","capability":"image_generation"}}
  }'
```

从响应中读取 `contract_version=2` 的业务结果，检查 `protocol_used=core_internal` 和 `fallback_used=false`。下例省略了无关字段，仅展示默认连接没有同名冲突、已验证单图编辑时的结果。

```json
{
  "contract_version": 2,
  "items": [{
    "provider": "openai",
    "model_key": "openai/openai/gpt-image-2.6-flare",
    "model": "openai/gpt-image-2.6-flare",
    "discovered": true,
    "configured": true,
    "available": true,
    "operations": {
      "image_generation": {
        "available": true,
        "input_types": ["text","image_url","image_base64"],
        "input_formats": ["png","jpeg","webp"],
        "max_images": 8,
        "max_image_bytes": 5242880,
        "max_total_image_bytes": 20971520,
        "max_image_pixels": 36000000,
        "verified": {"image_edit":true}
      }
    }
  }]
}
```

- 供应商目录使用 `com.corex.ai.catalog.providers.read` 与 `list_providers`。文本用途使用[独立的 AI Settings v1 合同](../../../contracts/ai-settings-llm-catalog.v1.md)。
- 选择可用的 `operations.image_generation`，按 `parameter_schema` 生成控件并合并 `defaults`。同名网关使用不同的 `model_key`，保存时原样保留，不能用斜线拼接或以 `model` 去重。旧键歧义时刷新目录并请用户选定。
- `requires_image=true` 时必须选图。`max_images`、输入格式、单图和总字节、单图像素同时生效。OpenAI 兼容编辑只接受 PNG、JPEG、WebP 的受控内嵌数据，远程 URL 会被拒绝。
- `verified` 各项独立。字段缺失表示未记录，`false` 可能对应过期、失败或仍在执行。插件可提示用户，最终以当前可用性和调用校验为准。旧 SDK 若忽略可选字段，仍由 Core 校验全部限制。

## 真实调用需事先确认费用

在业务端获准后，使用同一入口，能力改为 `com.corex.ai.image.invoke`。`payload.body` 形如下例。替换所有占位符，幂等键须在第一次提交前生成并随业务记录保存。

```json
{
  "operation": "invoke",
  "contract_version": 2,
  "model_key": "<目录原样返回的键>",
  "inputs": [
    {"type":"text","content":"保留参考图中花瓶的形状，改为蓝色"},
    {"type":"image_url","url":"data:image/png;base64,<图片数据>"}
  ],
  "params": {"n":1,"format":"png"},
  "idempotency_key": "<本次操作的 UUID>"
}
```

仅提交目录允许的参数。禁止传递供应商地址、密钥、头、协议或任意 HTTP 请求。成功受理得到 `task_uuid`。用创建任务的同一主体调用 `com.corex.ai.media.tasks.read`，`payload.body` 提交 `{"operation":"get","task_uuid":"<UUID>"}`。取消使用 `com.corex.ai.media.tasks.cancel` 和 `operation=cancel`。

页面初次加载、手动刷新或断线恢复时读取权威任务。进度使用已有 SSE 通道，按 `task_uuid:revision` 去重。切换用户或离开页面须释放连接。成功以 `assets` 内的 `media_asset_uuid` 可读为准。将生成与转存区分开，响应不明或转存中断时禁止重新生图。

| 情况 | 处理 |
|---|---|
| `AI_FORBIDDEN` | 核对 published capability、租户 registration、当前 Key 或 STS 的实时授权和任务创建者 |
| `AI_MODEL_CONNECTION_AMBIGUOUS` | 从最新目录选择连接限定键 |
| `AI_MODEL_NOT_IN_ONLINE_CATALOG` | 管理员在当前连接重新读取目录，确认精确 ID |
| `AI_INPUT_LIMIT_EXCEEDED` | 同时检查解码字节、像素、格式、数量和编码后的请求大小 |
| `AI_IDEMPOTENCY_CONFLICT` | 已经提交过不同的参数、图片或顺序，先核对原业务记录 |
| `AI_SUBMISSION_OUTCOME_UNKNOWN` | 关联 Core 和上游请求标识核对，禁止通过重复生图找回结果 |

## 隔离验收

从 PowerX 仓库根运行 `python3 scripts/qa/ai-media/check.py ../Plugins/com.powerx.plugin.mediax-studio`，将路径替换为当前插件目录。脚本使用 Core 测试生成真实目录结构，通过临时 Go overlay 在插件固定的 Framework 版本上反序列化并保存阶段设置。两条同名型号应具有不同的键、2 和 3 两个独立的参考图上限。测试不写入插件源码，不登录已部署实例。失败时先检查插件的 Go 依赖和合同版本，再核对是否出现错误的键重建或去重。
