# Home 模型协议部署与 MediaXStudio 验收

部署时间为 2026-12-12 21:58（北京时间）。[交付清单](tasks.md)单列了生产调用和共享入口的验收。

## 给 MediaXStudio 的验收通知

PowerX Home 已发布，AI 服务端沿用 `http://127.0.0.1:18084`。Host 的 8 项授权已实测通过。请刷新分镜图片目录，按原 `model_key` 选择 Flare。先核对参数、格式和大小，再由管理员按次确认费用，依次验收文字生图、单图编辑和多图编辑。不得把参考图失败降级为文字生图，或因响应丢失重新提交生图。

| MediaXStudio 阶段 | 当前选定的完整键 | 本次检查 |
|---|---|---|
| 参考图理解 | `openai/gpt-6-luna` | 视觉目录没有该精确键。另一条 `openai/openai/gpt-6-luna` 尚未配置。已有文本画像不授予视觉能力 |
| 分镜图片 | `openai/openai/gpt-image-2.6-flare` | 已发现、已配置、可用。默认 `1024x1024`、`auto`、`png` |
| 镜头视频 | `agnes/agnes-video-2.5-flash` | 目录返回 `AI_MODEL_NOT_CONFIGURED`，目标租户缺少 Agnes 连接凭据 |
| 旁白合成 | `qwen-cn/qwen3-tts-flash` | 语音目录没有该精确键，目标租户缺少 Qwen CN 连接凭据 |

检查使用 MediaXStudio Home 已保存的第 5 版阶段设置和进程所用的 Host Key。未修改 MediaXStudio 设置、代码或运行进程。上述三项待配置能力均不得自动代选。管理员确认目标连接、完整键和对应模态后，从服务端重读目录。以精确命中且条目和操作同时可用为准。

`operations.image_generation` 本次实测摘录如下。

```json
{
  "available": true,
  "input_types": ["text", "image_url", "image_base64"],
  "requires_image": false,
  "input_formats": ["png", "jpeg", "webp"],
  "verified": {},
  "max_images": 16,
  "max_image_bytes": 5242880,
  "max_total_image_bytes": 20971520,
  "max_image_pixels": 36000000
}
```

原有 16 张的数量上限与单张 5 MiB、总量 20 MiB 同时生效。空对象表示该绑定还没有管理员试跑记录。旧历史任务未补记为已验证。普通业务调用与管理员试跑分开核验。

1. 文字请求使用 `openai.images.generations.json.v1`。含图请求使用 `openai.images.edits.multipart.v1`，按输入顺序上传 `image[]`。插件始终提交标准 Media v2 请求。
2. 每类测试使用独立幂等键。保留脱敏任务标识、实际协议、上游状态、耗时和资产标识，确认返回资产可以读取。检查相同请求和幂等键复用任务且无额外计费。不得使用新幂等键找回响应。
3. 管理端试跑每次单独确认，目录分别检查 `text_to_image`、`image_edit`、`multi_reference`。单图成功不能代表多图验证通过。
4. 真实域名的上传限制处理前，插件服务端可继续从原回环入口联调。浏览器不能直接使用 Host Key。

## 已验证的部署结果

- 在原 Home 实例上升级，保留数据库、Redis、Gateway 容器、网络、端口和挂载。仅替换后端（含任务执行逻辑）与 Web Admin 的镜像。安装状态为 `installed`，无需重启。管理端[模型协议页](https://powerx.home.test/settings/ai?view=protocols&modality=image)及相关脚本从实际域名可读取，协议页面、接口路径和模板脚本的校验和均与容器内一致。未登录访问管理接口返回 401。
- Home 构建来源 `c748e80ae3f822ef61456b86b903bf56174f17ab`。这是在既有 Home 热修复版本上组装的独立发布包，未切换工作区分支，也未推送到远端。数据库基线取最近成功的升级记录 `6b8bfb1a7546d1bfe65579fcf3a30c6765dbe985`。实库计划在本库内重新核对过摘要。仅执行 Core 和 Agent 两个事务步骤。复查 `up_to_date`，待迁移 0 项。
- 先从备份恢复 703 张表进行隔离演练。正式停写后再次备份 PostgreSQL、Redis、配置、运行目录、归档、草稿和系统快照。实库新建 `ai_model_bindings`，媒体任务增加绑定、配置摘要、协议、试跑类型、耗时列。绑定唯一索引、幂等索引、试跑索引均有效。保留旧画像，通过默认连接的版本 1 绑定原键。
- 定向同步 10 项 AI 能力及对应租户注册。现有 Host 的 8 项媒体相关能力全部 `granted / CAPABILITY_GRANTED`。实际目录请求使用 `core_internal`，无回退。把现场图像目录响应交给 MediaXStudio 的 Framework 与导演服务，用临时 SQLite 验证选择和参数保存。未将该检查计为实际付费生成。
- 复核了 2 个租户、19 条 API Key 记录、10 个授权配置、393 条权限关联、3 份加密凭据、5 条画像、5 条路由、2 份在线目录、8 个历史任务和 17 条媒体资产。校验摘要一致。原有媒体资产记录共 12,414,802 字节，另有 76 个上传文件逐一校验通过。用原 Host Key 从 `com.corex.ai.media.tasks.read` 实际读回全部 8 条记录，7 个成功和 1 个失败。14 条有效资产的本地文件均可读且大小匹配，3 条原本已软删除。成功任务中保留的 5 个结果文件与任务 SHA-256 一致，另 2 个结果在升级前已软删除。归档接管文件仅刷新发布时间和有效期。演练数据库、临时卷和隔离网络已释放。
- Home 私有运维目录为 `/data/backups/migrations/PowerX/20261212-133119-model-protocols`。`rollback/offline.sha256` 记录停写备份校验，`instance/<构建来源>/` 保留迁移、绑定、服务与数据核对证据。该目录含实例私有资料，严禁转发或提交仓库。恢复时先核验备份、备份后的新任务及新资产，按[回滚手册](../../docs/guides/features/032-ai-model-protocols/usecase-release.md)处理。不要直接覆盖运行中的数据库。

## 待 XDocker Service Hub 验收

| 路径 | 验证方式 | 结果 |
|---|---|---|
| `127.0.0.1:18084/api/v1/tenant/invocations` | 现有 Host 鉴权，缺少能力和业务输入的无效信封 | 1,214,296、27,963,056、33,554,432 字节均到达 Core，返回参数错误 400。33,554,433 字节返回 422 和 `AI_INPUT_LIMIT_EXCEEDED` |
| `https://powerx.home.test` 的下列三条路径 | 不带身份、无模型和参数，仅验证入口 | 1,214,296 字节均被外层 Nginx 拒绝，HTTP 413。日志中有对应路径和字节数 |

受影响的路径为 `/api/v1/tenant/invocations`、`/api/v1/ai/image/invoke` 和 `/api/v1/admin/agents/settings/model-bindings/trials`。这些检查未创建任务和资产。

请 XDocker 负责人检查 `services/admin/gateway_runtime.py` 生成的 HTTPS 路由。现场 `data/native-admin/service-hub/gateway/active.conf` 的 `powerx.home.test` 仅用 `location /` 代理到 `127.0.0.1:18084`。PowerX 内部网关已有 100 MiB 上限。建议针对这三个路径增加 32 MiB 的受控规则，保持转发、鉴权与超时行为。不要仅修改生成文件。先做配置测试，按 Service Hub 流程发布并确认其他站点未变化。复测原样本、20 MiB 原图对应的信封、32 MiB 整和超限 1 字节。此次未修改共享网关。
