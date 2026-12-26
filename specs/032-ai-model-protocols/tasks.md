# AI 模型协议交付清单

截至 2026-12-12，以下勾选表示源码实现及隔离验证。真实环境的迁移、授权、网关变更和计费验收单独记录。参阅[设计](plan.md)、[使用手册](../../docs/guides/features/032-ai-model-protocols/guide.md)和[发布操作与回滚](../../docs/guides/features/032-ai-model-protocols/usecase-release.md)。

## 源码与隔离验证

- [x] P0 连接、加密凭据、按连接扩展的画像和完整型号。默认连接兼容旧键，同名歧义明确拒绝。增量模型集中挂载 `backend/pkg/corex/db/database/migration.go`。独立 PostgreSQL 14 迁移、重复迁移、任务唯一索引和旧数据兼容测试通过。
- [x] P1 受控模板与能力解析。实现图片生成 JSON、编辑 JSON 和按序上传的 Multipart。旧型号按显式配置兼容，新型号无需增加 Go 白名单。
- [x] P2 在 `/settings/ai?view=protocols&modality=image` 管理连接、目录、用途、协议、默认参数、限制和预算。覆盖桌面及窄屏流程、四种语言和管理员访问边界。
- [x] P3 目录、参数校验与执行采用一致的有效配置。登记时记录绑定、协议、版本和请求摘要，执行时复核凭据、预算和配置完整性。覆盖禁止静默切换、降级、重复生图和恢复旧任务。
- [x] P4 分离连接测试、目录、参数检查与按次确认的付费试跑。文字、单图、多图独立记录，变更后旧结果失效。Nuxt、Go 管理与媒体接口、TaskBus、PostgreSQL、SSE、媒体存储联合验证使用模拟身份与本地供应商。
- [x] P5 实测 Media v2 契约、API Key 与 STS 准入、既有月度成本账本、幂等与资产。通过 `scripts/qa/ai-media/check.py` 将 Core 目录送入 MediaXStudio 固定的 Framework 版本，两个同名型号分别保留 2 和 3 张上限。`make capability-check` 通过，隔离库按 8 项媒体与目录能力和 2 项文本能力执行 `make capability-seed`，库内无业务租户。
- [x] P6 独立 Nginx 回环入口复现 1 MiB 下的 413，覆盖插件统一入口、直接生图、管理试跑的 32 MiB 整和超 1 字节。服务层使用四张各 5 MiB 的有效 PNG，覆盖单图与总量超限、资产落盘。已记录共享代理的三个路径及回滚步骤。
- [x] P7 Chat Completions、Responses 和 Speech 使用同一绑定。通过本地上游验证对话、视觉、流式事件、结构化输出与音频资产。管理页的付费试跑限于图像，驱动未实现的 Mask 输入保持禁用。

## 部署与真实环境验收

[Home 部署与验收记录](home-acceptance.md)按实库、实际入口和计费试跑分别列出证据。

- [x] P0/P3 已在 Home 实库完成停写备份、两项事务迁移、定向能力注册和 Flare 显式绑定。Core、任务执行逻辑与管理端已切换。旧凭据、画像、任务、资产和上传文件核对通过。演练资源已释放。
- [x] P5 通过 MediaXStudio 当前的 `http://127.0.0.1:18084` 和原 Host Key，实测 8 项授权均为 `granted` 且 `reason_code=CAPABILITY_GRANTED`。通过 `com.corex.ai.media.tasks.read` 实际读回 8 条历史任务。现场目录通过 Framework 和导演服务解析，Flare 的 `requires_image=false`、`input_formats` 和 `verified={}` 均保留。
- [x] P6 原回环入口使用无业务输入的请求实测 32 MiB 整可进入解码，超 1 字节被拒绝。
- [ ] P6 共享域名上 3 个图片入口仍会拒绝约 1.2 MB 的请求。由 XDocker Service Hub 负责人针对 PowerX 三条路由配置请求预算并沿真实域名复测。具体路径、证据和验收标准见 Home 记录。
- [ ] P3/P7 当前四类选定模型中，只有分镜图片具备调用条件。由管理员核实视觉模型精确绑定，配置视频与语音连接凭据和模型。逐项确认目录条目及选定操作均可用，不得代选其他模型。
- [ ] P4/P5 将[验收通知](home-acceptance.md#给-mediaxstudio-的验收通知)送达 MediaXStudio，并确认对方可从原地址读回 Flare 的协议能力。原会话正在其他客户端运行，消息接口拒收，当前未确认送达。
- [ ] P4/P5 获得逐次费用确认后，由管理员在实际网关分别执行文字、单图与多图试跑，核对任务、协议、上游状态、费用和资产，再由 MediaXStudio 核验业务可用性。保留脱敏证据。
- [ ] P7 对已使用的真实对话、视觉与语音网关逐项验收协议、流式终止和音频 MIME。产生费用的请求同样需要事先批准。

## 回归限制

- 能力注册服务的全量竞态测试依赖 `../Plugins/PowerXPlugin/skeleton`。当前本地归档没有该目录，`TestBaseToolDescriptorImportsThroughActualSyncWorker` 无法加载样例。其余用例单独运行，缺失的样例未补写。
- `vue-tsc` 检查仍受项目其他组件的类型错误影响，需在项目基线清理后再次全量验证。变更文件另以单测和浏览器流程验收。
