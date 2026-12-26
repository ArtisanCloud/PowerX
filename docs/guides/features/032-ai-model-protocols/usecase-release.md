# 数据库升级、网关容量与运行验收

[返回手册](guide.md) · [配置和试跑](usecase-configure.md) · [交付清单](../../../../specs/032-ai-model-protocols/tasks.md)

## 迁移和程序更新

1. 由部署负责人核实目标环境、租户、数据库和备份。暂停新的媒体提交，排空旧版尚未提交给供应商的队列。已受理、等待上游、转存中的任务分别记录 `task_uuid`、阶段和上游标识。禁止通过重复提交清空队列。
2. 在仓库根运行下列检查。`POWERX_CONFIG` 使用已核实的配置文件**绝对路径**。迁移和 seed 会写入目标数据库，仅在已批准的维护窗口执行。集成环境应先在独立副本演练。

```sh
python3 deploy/powerx/container/upgrade_registry.py --check || exit 1
make capability-check || exit 1
test -n "$POWERX_CONFIG" && test -r "$POWERX_CONFIG" || exit 1
(cd backend && GOWORK=off go run ./cmd/database migrate -config "$POWERX_CONFIG") || exit 1
make capability-seed CAPABILITY_SEED_CONFIG="$POWERX_CONFIG" \
  CAPABILITY_SEED_FLAGS="-capability-ids=com.corex.ai.catalog.providers.read,com.corex.ai.catalog.models.read,com.corex.ai.vlm.invoke,com.corex.ai.image.invoke,com.corex.ai.video.invoke,com.corex.ai.tts.invoke,com.corex.ai.media.tasks.read,com.corex.ai.media.tasks.cancel,com.corex.ai.llm.invoke,com.corex.ai.llm.stream"
```

3. 在配置对应的 schema 核对 `ai_model_bindings` 与 `uk_ai_binding`、`ai_media_tasks` 的绑定、版本摘要、协议、试跑、上游状态和耗时列。升级时通过 `backend/pkg/corex/db/database/migration.go` 统一迁移。正式迁移还会处理其他已注册模型，需审阅迁移日志。
4. 按实例原有发布方式重编译并更新 Core、任务执行进程、Web Admin 和供应商 YAML。避免混用新旧 worker。默认连接按租户、规范化环境和供应商派生 UUID，保留已有画像与凭据。命名连接单独存储。旧版没有可验证运行快照的排队任务会以 `AI_TASK_CONFIGURATION_UNAVAILABLE` 停止。原幂等键继续指向已有任务。
5. 先核对只读授权和目录，再按需安排真实试跑。缺少资源或授权时停止发布验证，保留原授权，禁止用管理员权限替代服务权限。

### 已安装实例的离线升级和绑定迁移

已有升级履历的容器使用镜像内的 `/app/database migrate`。上述源码开发命令不能替代已安装实例的发布流程。使用已核实的数据库来源、目标镜像内嵌版本和当前实例配置。仅替换过应用的热修复可能保留较早的数据库来源，需同时核实镜像和最近一次成功的数据库履历。使用目标镜像在隔离副本预演，核对每个待执行步骤及备份可用性。

```sh
# 在使用原实例配置和数据卷的目标镜像内执行。环境变量由发布负责人核实。
/app/database migrate --action=plan --source-sha="$SOURCE_SHA" --target-release="sha-$TARGET_SHA"
# 停止 Core 与 worker、确认无其他写入者且备份完成后，重新核对本库计划。
/app/database migrate --action=apply --source-sha="$SOURCE_SHA" --target-release="sha-$TARGET_SHA" \
  --expected-plan="$PLAN_HASH" --confirm-offline
/app/database migrate --action=status
```

迁移后按上文范围执行保留现有授权的能力注册。只使用实库自己生成、核对过的 `plan_hash`。若预演库通过逻辑备份恢复，PostgreSQL 对象次序可能不同，不能把副本的摘要用于实库。

已有默认连接和已选在线图像画像的实例可用 `ai-model-binding-migrate`。此命令要求目录指纹仍匹配、完整 ID 精确命中已登记的协议预设。预览和写入都不会刷新目录或发起推理。没有预设的新型号应在管理页直接选择受控模板。传入的 `MODEL_ID` 是供应商的原生 ID，保留其命名空间。不得传入外层包含供应商的插件 `model_key`。

```sh
set -- /app/ai-model-binding-migrate -config /etc/powerx/config.yaml \
  -tenant "$TENANT_UUID" -env "$DEPLOYMENT_ENV" -provider "$PROVIDER" -model "$MODEL_ID"
"$@"
# 核实返回的 profile_id、model_key、effective 和 plan，再执行同一命令。
"$@" -apply-plan "$BINDING_PLAN"
"$@"
```

`BINDING_PLAN` 来自本次绑定预览的 `plan` 字段，与数据库计划摘要不同。新增时返回 `created` 和版本，重复核对返回 `unchanged`。若摘要、可用性或既有绑定发生冲突，应重新检查原连接与画像，禁止覆盖管理员已调整的配置。与管理员当前选择一致且原键可唯一解析后再启动新服务。参阅 [Home 发布与验收记录](../../../../specs/032-ai-model-protocols/home-acceptance.md)。

## 共享 Nginx 与 Ingress 交接

仓库内 `deploy/powerx/container/gateway.conf` 已设置 `client_max_body_size 100m`。共享域名还可能经过另一套反向代理或负载均衡器。每一跳分别检查实际命中的规则。对以下 POST 路径至少允许 32 MiB 的请求体。

| 入口 | 用途 |
|---|---|
| `/api/v1/tenant/invocations` | Framework 统一入口。Core 只对 `com.corex.ai.image.invoke` 加 `core_internal` 开放 32 MiB，其余保持 8 MiB |
| `/api/v1/ai/image/invoke` | 直接图片任务 |
| `/api/v1/admin/agents/settings/model-bindings/trials` | 管理员图像试跑 |

基础设施负责人可在**已有的匹配规则**中加入 `client_max_body_size 32m;`。已有更高上限可保留。Ingress Nginx 对应注解为 `nginx.ingress.kubernetes.io/proxy-body-size: "32m"`。保持现有转发地址、鉴权、请求头、限流、TLS 和 SSE 配置。不要新建绕开这些策略的空 location。先在目标配置上下文运行 `nginx -t`，通过后按基础设施项目的发布方式加载。Core 的协议模板不能改变外部代理。

一个 889 KiB 文件做 Base64 后可超过 1 MiB。20 MiB 原始数据约变为 26.7 MiB，另需容纳 JSON、提示词和字段。连接的上游请求体限制、单图字节、总字节、图片数和像素同时生效。Core 根据协议预留 16 KiB 请求开销并在实际编码后再次检查。若共享入口暂时只允许较小请求，先收紧连接的参考图限制，避免发布实际无法通过的容量。

## 授权验收

在已注入测试 Host 凭据的受控终端调用当前凭据自查。`POWERX_ORIGIN` 例如 `http://127.0.0.1:8077`。不传租户、插件或目标 Key 覆盖字段。

```sh
curl -fsS "$POWERX_ORIGIN/api/v1/tenant/capabilities:grant-status" \
  -H "Authorization: ApiKey $PX_GATEWAY_API_KEY" -H 'Content-Type: application/json' \
  --data-binary '{"capability_ids":[
    "com.corex.ai.catalog.providers.read","com.corex.ai.catalog.models.read",
    "com.corex.ai.vlm.invoke","com.corex.ai.image.invoke",
    "com.corex.ai.video.invoke","com.corex.ai.tts.invoke",
    "com.corex.ai.media.tasks.read","com.corex.ai.media.tasks.cancel"
  ]}' | jq '.data.items[] | {capability_id,status,reason_code}'
```

示例列出媒体和目录的 8 项能力。使用文本流式调用的 Host 还可将 `com.corex.ai.llm.stream` 加入自查。`com.corex.ai.llm.invoke` 沿用 REST 和 gRPC 合同，服务调用按现有 STS 规则验收。不要为其补授管理员权限或将它当作 API Key 的固定绑定。

核对业务需要的每一项返回 `granted` 和 `CAPABILITY_GRANTED`。仅按实际需要授权。若返回 `CAPABILITY_TENANT_NOT_REGISTERED`，先核对租户注册。其余拒绝按能力发布状态和当前主体的实时授权逐项排查。执行 seed 不会赋予某个 Host API Key 任意权限。

## 本地联调与隔离测试

日常服务由实例所有者启动。已有服务无需重复启动。普通开发环境在仓库根运行 `make dev`，另一个终端运行 `cd web-admin && pnpm dev`，按实际输出的本地地址打开 `/settings/ai`。托管实例沿用现有 `RECOVERY_PROFILE`。环境启动失败时先检查配置文件、数据库、Redis 与端口，不要初始化覆盖已有库。

以下测试不需要真实供应商凭据。测试中的 Nginx 使用独立回环端口。PostgreSQL 用例只允许一次性测试库，名称以 `powerx_ai_media_test_` 开头。不要向测试提供开发库或线上库的 DSN。

```sh
(cd backend && POWERX_AI_MEDIA_TEST_DSN= GOWORK=off go test -count=1 \
  ./internal/server/ai/... ./internal/server/agent/catalog ./internal/service/agent \
  ./internal/service/ai ./internal/transport/http/admin/agent \
  ./internal/transport/http/openapi/ai ./internal/transport/http/openapi/capability_registry)
(cd backend && GOWORK=off POWERX_TEST_NGINX_BINARY="$(command -v nginx)" \
  go test -v -count=1 ./internal/transport/http/openapi/capability_registry -run '^TestTenantImageNginxRequestBudget$')
(cd web-admin && pnpm exec vitest run tests/unit/ai)
(cd web-admin && PLAYWRIGHT_BASE_URL=http://127.0.0.1:3030 \
  pnpm exec playwright test -c playwright.ai-models.config.ts)
python3 scripts/qa/ai-media/check.py ../Plugins/com.powerx.plugin.mediax-studio
```

Playwright 基址应与当前 Web Admin 开发端口一致。Nginx 缺失时该条测试会跳过，须确认日志为 PASS。要使用独立 PostgreSQL，向 `cd backend && GOWORK=off go test -count=1 ./internal/service/ai` 提供 `POWERX_AI_MEDIA_TEST_DSN`，测试按用例创建并清理随机 schema。

## 边界验收与回滚

- 受控代理验证使用本地模拟上游。约 889 KiB 图片形成的信封应在 1 MiB 基线被拒绝、在 32 MiB 规则被接收。32 MiB 整应进入 Core 解码，超 1 字节应被代理拦截，直接到 Core 也应被拒绝。部署验收需沿真实域名复测，使用隔离测试路由或无计费模拟上游。
- 接口边界测试分别检查三条入口。超出 1 字节时，直接生图与统一调用返回 HTTP 422，管理试跑返回 HTTP 413。两类错误均应带有 `AI_INPUT_LIMIT_EXCEEDED`。验收时区分返回 HTTP 413 的代理和 Core。
- 服务验证使用四张各 5 MiB 的合法 PNG，核对按序传输、资产 UUID 和可读性。单图或合计超 1 字节均应在登记前失败。不要把代理测试的 HTTP 204 当作生成成功。
- 通过[插件目录](usecase-consume.md)核对 model_key、上限和可用性。经管理员明确批准后分别试跑文字、单图和多图。按 `task_uuid` 和 `trace_id` 对照审计、协议、配置摘要、上游状态、耗时、资产 MIME 和校验值。记录结果时排除密钥、提示词、原始图片和上游正文。
- 若异常，先暂停新请求，区分尚未发送、供应商受理状态不明、等待结果和资产转存。保留原任务，核对上游费用。停用问题连接或恢复原模板和参数，重新读取目录并验证。需要回退二进制时先确认无新版本在途任务，按发行流程同步恢复 Web Admin、Core、worker 和 YAML。保留新增表列，禁止直接删除任务、凭据和绑定或用旧程序重放新任务。共享网关配置由其负责人独立回滚。
