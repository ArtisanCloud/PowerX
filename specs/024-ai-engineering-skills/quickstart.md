# Quickstart — PowerX Skills 管理与治理

当前 024 / V5 的单 Agent 页面验收请先使用[单 Agent 页面验收指南](../../docs/guides/features/024-ai-engineering-skills/guide.md)。该指南覆盖创建 Agent、可复制原始/替换材料、缺口、历史与 Trace；下文保留各阶段开发和接入回归，不能把旧示例或旧事件清单当成本轮全部验收标准。

<a id="routing-offline"></a>

## 业务任务分发 v1 离线校验

先阅读[路由包与决策示例](contracts/business-routing-contract.md#example)及[兼容与授权矩阵](contracts/business-routing-contract.md#4-宿主和传输边界)。在 Home 的 Core 工作树根目录发起下列隔离测试。Mac 用 [SSH 入口](../../docs/ops/powerx-build.md) 进入对应工作树。校验器不需要运行中的 Core、插件或业务数据库。

```sh
powerx-build test -race -cover -vet=all ./pkg/corex/agent/routing
powerx-build test -v -race -run '^(TestBusinessRoutingApprovalAndRevocation|TestSignedSTSHTTPContract|TestWorkerRecoveryNeverRepeatsUncertainBusinessExecution)$' ./internal/server/agent/runtime ./internal/transport/http/openapi/agent_session ./internal/service/agent_run
```

第一条应通过三份 Schema、预检和单目标决定的正反例。第二条应显示三个具名用例通过，分别检查确认与审批、会话传输与重连、未知回执恢复。用例使用模拟执行器或隔离数据。

文档或 Schema 变化时，同步更新 `backend/pkg/corex/agent/routing/contracts/` 中对应的 Schema。常规 `powerx-home test` 快照只含后端。另在保留同版 `specs/` 的 Home 隔离源码目录中，从 `backend/` 运行 `go test -count=1 -vet=all ./tests/contract/routing ./internal/transport/http/openapi/agent_session`，核对原件、三个文档示例及现有 OpenAPI 绑定。

接入现有托管 Agent 和 STS 会话见[插件接入指南](../../docs/guides/develop/agent-business-routing.md)。现有同步接口暂不接收路由包。任务范围和验收记录见 [Phase 26](tasks.md#business-routing)。

<a id="routing-runtime"></a>

## 业务任务分发 v1 运行时隔离回归

从获准的工作站主机上的 Core 工作树根目录执行。先核对 `powerx-build node list` 和 `powerx-build doctor`，确认默认节点正是该主机。编译、运行和测试数据均位于该节点的隔离任务目录。不要在开发服务目录执行，不使用 `pg-test`、现网凭据或真实插件。

```sh
powerx-build test -count=1 -race -vet=all -timeout 180s -cover ./internal/service/agent_routing ./internal/server/agent ./internal/server/agent/runtime ./internal/server/agent/bootstrap ./internal/service/agent_authz ./pkg/corex/agent/routing
powerx-build test -vet=all -count=1 -race -timeout=120s -run '^(TestResolver.*|TestConditions.*|TestBusinessRuntime.*|TestBusinessRouting.*|TestRoutingBound.*|TestRoutingArguments.*)$' ./internal/service/agent_routing ./internal/server/agent/runtime ./internal/server/agent/bootstrap ./internal/service/capability_registry
powerx-build test -count=1 -vet=all -timeout=160s -race -run '^(TestInvocationSignals.*|TestInvocationIdempotencyDisconnectAndCancel|TestSignedSTSHTTPContract|TestBusinessRuntime.*|TestDurableRunEventsReplayAndOwnerBoundary)$' ./internal/service/agent_session ./internal/transport/http/openapi/agent_session ./internal/server/agent/runtime
powerx-build test -count=1 -race -vet=all -timeout 140s -run '^(TestPublicTasks.*|TestRunStreamWait.*|TestAdminRun.*|TestBusinessRuntime.*|TestDurableRunEventsReplayAndOwnerBoundary|TestSignedSTSHTTPContract|TestInvocationIdempotencyDisconnectAndCancel|TestWorkerRecoveryNeverRepeatsUncertainBusinessExecution)$' ./internal/service/agent_run ./internal/server/agent/runtime ./internal/transport/http/openapi/agent_session ./internal/service/agent_session
powerx-build web-test tests/unit/agent/plugin-grants.spec.ts
```

- 首条覆盖路由包、注册表、Runtime、Manager、Bootstrap 和授权。遇到测试失败，先记录快照 SHA-256 和包名。显示 `[no tests to run]` 的包只能计作编译检查。
- 打样查询应分别走精确动作与受控自然语言选择，两次回执对应同一条测试记录。查看[能力配置与排障步骤](../../docs/guides/develop/agent-business-routing.md#core-routing)。
- `TestBusinessRuntimeSyncAndWorkerDenials` 的五个场景各走同步和 031 Worker。加 `-v` 核对每个拒绝原因及业务读写计数。`TestConditionsConfirmationUnknownAndReplay` 在结果未知后重新规划，审批和确认均不能导致重复写入。
- `TestBusinessRuntimeAdminSubscription` 验证受理、队列、SkillState、SSE、消息和 Trace。`TestRunStreamWaitDoesNotPollOrConsume` 检查 031 阻塞读。`TestInvocationSignalsNoPollingAndReplay` 检查旧会话等待期间的 SQL 次数与显式取消。
- Home 已具备 Playwright Chromium 时，在对应的 Core 工作树中执行以下浏览器验收命令。脚本加载实际页面和客户端，以固定响应模拟授权接口，不启动开发服务。

```sh
xdocker-build run --project PowerX --kind build --dir web-admin -- bash --noprofile --norc -euc '
  job=${TMPDIR%/tmp}
  [[ "$job" == /*/job.???????? && $(pwd -P) == "$job/src/web-admin" && "$XDOCKER_BUILD_OUT" == "$job/output" ]]
  [[ ${XDOCKER_JOB_ID:-} =~ ^[a-f0-9]{32}$ ]]
  grep -Fq "/xdockerwork.slice/xdjob-$XDOCKER_JOB_ID.scope" /proc/self/cgroup
  export CI=1 NUXT_TELEMETRY_DISABLED=1
  npm ci --prefer-offline --ignore-scripts --no-audit --no-fund
  node_modules/.bin/nuxt prepare
  node tests/support/agent-grants-browser.mjs
'
```

上述回归使用内存 SQLite、进程内 Redis 模拟器、测试能力、固定模型输出和受控身份。专用插件生命周期单独验证。实际启用仍需另行核对 PostgreSQL 迁移、真实模型与业务插件、应用版本切换和回退。

<a id="routing-native"></a>

## T219 专用原生插件复验

仅在获准运行两款测试插件的 Home 隔离目录执行。命令从 Home 的 Core 工作树发起，使用[验收清单](business-routing-acceptance.md#routing-live)所列固定提交。宿主使用进程内 SQLite 和测试 STS，两款插件各自监听一个回环端口。无需启动标准 Core、准备业务租户或导入密钥。

```sh
ref=dd548bfdd803f7b0d850bf3bca288a1a2a1e26ca
powerx-build doctor
xdocker-build run --project PowerX --kind build --dir backend --ref "$ref" --list
xdocker-build run --project PowerX --kind build --dir backend --ref "$ref" -- bash --noprofile --norc -euc '
  set -o pipefail
  job=${TMPDIR%/tmp}
  [[ "$job" == /*/job.???????? && $(pwd -P) == "$job/src/backend" && "$XDOCKER_BUILD_OUT" == "$job/output" ]]
  [[ ${XDOCKER_JOB_ID:-} =~ ^[a-f0-9]{32}$ ]]
  grep -Fq "/xdockerwork.slice/xdjob-$XDOCKER_JOB_ID.scope" /proc/self/cgroup
  [[ "$TMPDIR" == "${PWD%/src/backend}/tmp" && -O "$TMPDIR" && ! -L "$TMPDIR" ]]
  for part in "$job:30" /:15; do
    [[ $(df -BG --output=avail "${part%:*}" | tail -1 | tr -dc "[:digit:]") -gt ${part#*:} ]]
  done
  cmd=(env GOWORK=off GOPROXY=off GOTOOLCHAIN=local GOFLAGS="-p=4 -mod=readonly"
       GIN_MODE=release POWERX_ROUTING_ACCEPTANCE=1 NO_PROXY=127.0.0.1,localhost
       go test -tags=routing_acceptance -race -vet=all -count=1 -timeout=240s -v
       -run "^TestBusinessRoutingPluginLifecycle$" ./internal/infra/plugin/manager)
  [[ -n ${XDOCKER_JOB_ID:-} ]]
  code=0
  "${cmd[@]}" > "$TMPDIR/acceptance.log" 2>&1 || code=$?
  grep -E "T219 (proof|process)|^\[XDocker\]|^--- (PASS|FAIL)|^FAIL|^ok" "$TMPDIR/acceptance.log" || exit 1
  [[ "$code" == 0 ]] || exit "$code"
  grep -q "^--- PASS: TestBusinessRoutingPluginLifecycle " "$TMPDIR/acceptance.log"
  grep -Fq "\"event\":\"totals\"" "$TMPDIR/acceptance.log"
  grep -Fq "\"event\":\"cleanup\"" "$TMPDIR/acceptance.log"
'
```

[用例](../../backend/internal/infra/plugin/manager/business_routing_lifecycle_test.go)只在 Linux、显式构建标签和进程开关都具备时运行。核对以下结果。

- `package` 的归档和可执行文件各有独立摘要，`rollback` 复用原归档。每次启动都核对实际 PID、端口、可执行文件、安装修订和启用编号。
- `binding` 的授权和租户覆盖保持一致。`read` 的操作号、审计 Trace、业务回执可逐项关联，重放不增加业务查询。`denied` 逐项给出拒绝原因和新增读取数。
- `totals` 应为 16 次读取、0 次业务写入，剩余插件为 0。`cleanup` 确认 8 次启动对应的进程和监听均已释放。任务退出后复核回执中的隔离目录和进程归属，按 Home 规范仅归档脱敏证据。

<a id="routing-home-db"></a>

## 业务分发限定迁移与复验

[Home 共享库的实测结果](business-routing-home.md)已记录。下次仅在已授权的 dev/test PostgreSQL 变更中使用这一流程。正式安装升级继续使用原升级计划与载荷清单。

1. 在 Home 工作树中核对分支和固定提交。通过项目入口运行定向回归。按受审提交构建 `./cmd/database`，检查 `database --version` 中的提交号、文件摘要和 `upgrade_registry.py --check`。不要直接使用旧镜像内的工具。
2. 对照实际入口、组件归属、数据库映射和恢复版本。先检查七张 `agent_routing_*` 表、审批列及索引。仅缺少表、三个审批字段或两个对应索引时适用。已存在的路由表结构不兼容会导致回滚。若有旧路由表，先确认其数据及依赖。无变更需求时只读核对即可。
3. 在 Home 为本次任务建立受限迁移归档，备份审批表、所属序列和相关恢复资料，验证可恢复。用 `SELECT count(*) FROM public.agent_capability_approvals` 读取总行数，含软删除行。将经过核对的工具、配置路径、实际库名及备份行数分别赋给下面的变量。不要将凭据或配置内容写入项目文档。
4. 在已调度的 Home 任务内先执行演练。该命令实际申请锁并在同一事务执行两遍 DDL，结束后回滚。遇到库名、schema、行数不符或审批表被占用时停止，重新核查现场。

```bash
args=(migrate -config "${CONFIG_PATH:?}" -scope agent-business-routing
      -confirm-database "${DB_NAME:?}" -confirm-schema public
      -confirm-approval-rows "${APPROVAL_ROWS:?}")
"${DATABASE_BIN:?}" "${args[@]}" -rollback-only
```

5. 要求返回 `verified=true` 和 `rollback_only=true`。另开只读连接，对照演练前的定义、行数和升级记录。只有授权范围包含正式提交、恢复点仍有效、重查结果一致且确实缺少结构时，才在同一套参数下执行提交。

```bash
"${DATABASE_BIN:?}" "${args[@]}" -confirm
```

6. 核对 `verified=true` 和 `rollback_only=false`。再用独立连接核对七表的主键、业务唯一键、事件历史索引、三列类型及默认值、两个时间索引和旧审批行，复查授权与运行版本。若客户端在提交时中断，先查实库再决定如何恢复。按记录回收临时工具，保留校验过的受限归档。此操作不会切换应用版本、发布路由或分配权限。

## 1. 前置条件

- Go 1.26.7、Node 20、Nuxt 4 开发环境可用
- PostgreSQL、Redis 已启动并可连接
- 已切换到分支 `024-ai-engineering-skills`

## 2. 合同准备

```bash
# 确认本 feature 的合同文件
ls specs/024-ai-engineering-skills/contracts/

# 后续实现阶段同步到 backend proto 合同时执行
make proto-lint
make proto-gen
```

## 3. 数据迁移准备（实现阶段）

```bash
# 迁移脚本接入后执行
make db-migrate
```

预期：Skills registry 与 trace/audit 相关表创建成功，重复执行幂等。

补充校验（tooling 落库权威）：

```sql
-- capability registry（tooling catalog）应存在数据
select count(*) from capability_records;
-- skills registry（skill catalog）应存在数据
select count(*) from skills_registry_records;
```

## 4. 管理侧最小闭环验收

1. 访问 Web Admin `设置 -> AI -> Skills`。
2. 查看“官方固有 Skills 目录”（来源为后端内置 catalog）。
3. 上传一个第三方 skill bundle，并填写 `source_url/source_ref` 元数据。
4. 记录应进入 `draft`。
5. 管理员执行人工审批发布。
6. 绑定 capability。

预期：发布前若 checksum 校验失败必须阻断。

## 5. 调用侧最小闭环验收

### 5.0 Agent 主入口（统一编排，推荐）

```bash
curl -N -G "$POWERX_BASE_URL/api/v1/agents/stream/sse" \
  -H "Authorization: Bearer $TENANT_TOKEN" \
  --data-urlencode "agent_id=1001" \
  --data-urlencode "q=请先调用合适技能汇总告警，再给我修复建议"
```

预期：

- 请求只传自然语言与 `agent_id/session_id`，不传 `flow_id`。
- SSE 事件顺序包含：`intent -> plan -> node_start/node_end(可选) -> final -> end`。
- 计划节点可为 `workflow|skill|tooling|llm`，不再限定 flow。
- `node.kind=skill|tooling` 为真实执行调用（非占位结果）。
- 若无可执行意图，直接输出普通上下文回答（`final`），不中断会话。

### 5.1 直接调用

```bash
curl -X POST "$POWERX_BASE_URL/api/v1/tenant/skills/invoke" \
  -H "Authorization: Bearer $TENANT_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "skill_id": "incident-triage",
    "payload": {"incident_id": "INC-1001"}
  }'
```

### 5.2 统一入口调用

```bash
curl -X POST "$POWERX_BASE_URL/api/v1/tenant/invocations" \
  -H "Authorization: Bearer $TENANT_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "capability_id": "com.powerx.skill.incident-triage.invoke",
    "preferred_protocol": "skill",
    "payload": {"skill_id": "incident-triage", "incident_id": "INC-1001"}
  }'
```

预期：tenant 两条路径返回一致的 `status` 语义，且带 `trace_id`。

## 6. 治理与审计检查

- 检查审计日志存在：`import/publish/rollback/bind_capability`。
- 检查调用 trace 包含：`tenant_uuid/skill_id/version/entrypoint/status`。
- 验证跨租户访问 trace 被拒绝。
- 验证未传 `version` 时路由到最新 published。

## 7. 回滚演练

1. 发布版本 `1.1.0`。
2. 触发异常后执行回滚到 `1.0.0`。
3. 再次调用验证默认版本已切回 `1.0.0`。

预期：历史版本保留，latest published 指针正确切换。

## 8. Skill Source Policy（动态下发）

统一入口 `preferred_protocol=skill` 的匹配流程支持 source allowlist 动态策略，优先级如下：

1. 请求 `context.skill_source_allowlist`（或 `context.skills_source_allowlist`）
2. Agent 级策略：`agent_settings.quota_policy.skill_source_allowlist`
3. 租户级策略：`cfg_tenant_settings.key = ai.skills.source_allowlist`
4. 默认值：`["builtin","plugin","third_party"]`

示例（统一入口，按请求上下文收敛来源）：

```bash
curl -X POST "$POWERX_BASE_URL/api/v1/tenant/invocations" \
  -H "Authorization: Bearer $TENANT_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "capability_id": "com.powerx.skill.incident-triage.invoke",
    "preferred_protocol": "skill",
    "context": {
      "agent_id": 1001,
      "skill_source_allowlist": ["builtin","plugin"]
    },
    "tool_grant_ids": ["ops.read"],
    "payload": {"query": "incident triage"}
  }'
```

## 9. 本地验证记录（2026-03-19）

本轮按 `T046-T049` 执行的本地验证命令与结果如下：

```bash
cd backend && GOCACHE=$PWD/.gocache GOMODCACHE=$PWD/.gomodcache \
  go test ./internal/service/skills \
  -run 'TestLifecycleService_PublishRollbackStateMachine|TestIntegrityPolicy_ValidateImportAndPublish|TestInvokeService_ResolveDefaultVersion'
# 结果：ok   github.com/ArtisanCloud/PowerX/internal/service/skills

cd backend && GOCACHE=$PWD/.gocache GOMODCACHE=$PWD/.gomodcache \
  go test ./tests/integration/skills -run TestSkillNonFuncBaseline_ImportInvokeAudit
# 结果：ok   github.com/ArtisanCloud/PowerX/tests/integration/skills
```

说明：

- 当前验证覆盖了状态机、完整性策略、默认版本解析，以及非功能基线（导入耗时、调用一致性、审计写入）。
- 涉及 HTTP/SSE 的 quickstart 实机链路仍依赖 `POWERX_BASE_URL/ADMIN_TOKEN/TENANT_TOKEN`，未在本地离线测试中执行。

## 10. 候选分层与组合规划回归（T080/T081）

```bash
cd backend && GOCACHE=$PWD/.gocache GOMODCACHE=$PWD/.gomodcache \
  go test ./tests/integration/skills \
  -run 'TestSkillAgentCandidateLayering_SystemAgentDedupeAndAuthzFilter|TestSkillAgentCompositePlanExecuteWithEventSourceScope' \
  -count=1
```

预期：

- `T080`：同名候选保留 `agent custom`，`system builtin` 被覆盖；未授权候选不会进入候选池。
- `T081`：`workflow->skill/tooling` 组合计划可执行，`node_start/node_end` 事件均带 `node_kind/node_ref/source_scope`。

## 11. Context 优化回归（Phase 12）

目标：验证 Context 分层、预算裁剪、结构化摘要、缓存策略和 token 观测字段是否对齐。

### 11.1 启用配置（示例）

```yaml
agent:
  context_optimizer:
    enabled: true
    max_prompt_tokens: 12000
    reserved_completion_tokens: 1200
    recent_messages: 8
    retrieval_top_k: 6
    cache_mode: auto
    summary_refresh_interval_sec: 900
```

### 11.2 多轮会话压测（建议 30+ 轮）

1. 在 Agent 聊天页连续发送 30 轮以上混合请求（短问答 + 检索型问答 + skills 编排型问答）。
2. 观察是否出现上下文超窗错误。
3. 删除会话后重建并重复，确认行为稳定。

### 11.3 日志与观测检查

- 检查 `backend/logs/agent_debug/<YYYYMMDD>/trace-*_stream_*.json`：
  - `prompt_tokens`
  - `completion_tokens`
  - `cached_tokens`（provider 支持时）
  - `context_layers_size`
  - `trim_actions/trim_reason`
- 检查 Planner 调试日志 `trace-*_planner_*.json` 的 prompt 前缀顺序是否稳定（L0-L2 固定）。

### 11.4 滚动摘要压缩检查

当会话超过 `max_tokens/max_kb` 或触发手动压缩后，检查数据库：

```sql
select id, summary_at, summary
from agent_chat_sessions
where tenant_uuid = '<tenant_uuid>'
order by updated_at desc
limit 5;

select count(*), min(id), max(id)
from agent_chat_messages
where session_id = <session_id>;

select summary_id, source_summary_id, from_message_id, to_message_id,
       compressed_messages, recent_messages_kept, compression_policy, checksum
from agent_chat_context_summaries
where session_id = <session_id>
order by id desc
limit 10;
```

预期：

1. `agent_chat_sessions.summary` 是 `schema=powerx.agent.summary.v1` 的结构化 JSON。
2. `agent_chat_sessions.meta.active_context_summary_id` 指向 `agent_chat_context_summaries.summary_id`。
3. `agent_chat_context_summaries` 每次 compact 新增一条记录，包含 `from_message_id/to_message_id/compressed_messages/recent_messages_kept/compression_policy/checksum`。
4. `agent_chat_messages` 保留最近窗口原文与 pinned 消息；被 summary 覆盖的非 pinned 旧消息可被删除。
5. Agent Trace / 上下文状态面板能看到 `session_summary` 与 `recent_messages` 两层同时参与本轮上下文。

定向测试：

```bash
cd backend && go test ./tests/integration/skills -run TestSkillAgentContextBudget_RollingCompressionKeepsRecentWindow -count=1
```

### 11.5 验收门槛（与 spec Success Criteria 对齐）

- `prompt_tokens` P50 相比基线下降 >= 30%。
- 缓存能力模型前缀命中率 >= 60%。
- 30+ 轮会话中超窗失败率 <= 1%，并可通过 `trim_actions` 回放定位。

## 12. Planner 提速回归（Phase 13）

目标：验证候选预筛（Top-K）、Prompt 瘦身与决策缓存是否生效，并确认输出仍为真实 skill 结果透传。

### 12.1 启用配置（示例）

```yaml
agent:
  planner_optimizer:
    enabled: true
    candidate_top_k: 32
    prompt_slim_mode: compact
    decision_cache_enabled: true
    decision_cache_ttl_sec: 60
    per_kind_quota:
      workflow: 8
      skill: 16
      tooling: 16
      llm: 4
```

### 12.2 UI 复测建议（hello-echo / prompt-template）

1. 新建会话发送：`把 INC-1001 原样返回给我。`
2. 发送：`请使用 prompt-template 输出：事故 影响 ，修复建议 。其中 id=INC-1001，scope=华东支付，action=先回滚 v2.3.7。`
3. 预期：
   - `intent` 与 `plan` 都能显示候选与最终节点；
   - 最终回答是 skill 实际内容（不是“任务已执行完成”占位语）；
   - 第二次发送同类请求，planner latency 明显缩短（命中短 TTL 决策缓存时更明显）。

### 12.3 定向集成测试

```bash
cd backend && GOCACHE=$PWD/.gocache GOMODCACHE=$PWD/.gomodcache \
  go test ./tests/integration/skills \
  -run TestSkillAgentPlannerLatencyAndTokenRegression \
  -count=1
```

### 12.4 日志检查

- `backend/logs/agent_debug/<YYYYMMDD>/trace-*_planner_*.json` 关注：
  - `candidates_before / candidates_after`
  - `prompt_slim_mode`
  - `planner_cache_hit`
  - `parse_retry_count`
- `backend/logs/agent_debug/<YYYYMMDD>/trace-*_stream_*.json` 关注：
  - `usage.total_prompt_tokens / total_completion_tokens / total_tokens`
  - `usage.hops[phase=planner].latency_ms`
  - `usage.planner_candidates_before / usage.planner_candidates_after`

## 13. A2A 页面验收（搭团队 + 三个场景）

目标：只通过页面操作验证“1 个 TL 调度多个子智能体协作执行”已跑通。Team Role 是平台固定协作枚举，不开放用户自定义维护。

### 13.1 页面搭建团队（先做）

1. 打开：`/settings/ai/agent-teams`，点击 `创建团队`。
2. 选择 2~3 个可用智能体（至少 `1 TL + 1 子智能体`）。
3. 设定 TL：在成员卡片点击 `设为 TL`。
4. 角色设置：
   - TL 由 `parent_agent_id` 表示，语义上对应 `planner`。
   - 子智能体 Role 固定可选：`retriever / executor / reviewer`。
5. 团队名建议：`a2a-minimal-demo`，创建后确认团队状态为 `active`。
6. 在团队列表点击该团队的 `进入任务`（或手动打开 `/agent/team-tasks` 后在顶部选择器选团队）。

推荐角色组合：

1. TL：planner
2. 子智能体 A：retriever
3. 子智能体 B：executor（可选）
4. 子智能体 C：reviewer（可选）

### 13.2 场景 A：最小并行协作（先跑）

在 `/agent/team-tasks` 会话输入：

`请并行完成两件事：1）检索 INC-支付网关-延迟飙高 最近24小时变更；2）给出三条可执行修复建议。最后汇总成一个结论。`

页面通过标准：

1. 助手消息出现“执行过程”卡片。
2. 出现 `Intent：候选 N 个`，`N >= 2`。
3. 出现 `Plan：节点 M 个`，`M >= 2`。
4. 节点状态最终进入 `completed` 或 `failed`（不能长期停留在 `running`）。
5. 最终正文包含：变更摘要 + 3 条建议 + 汇总结论。
6. 若有子步骤失败，正文必须明确失败步骤（不能假装全成功）。

### 13.3 场景 B：上下文串联协作（先查再判）

推荐使用：`retriever + reviewer` 子智能体组合。

会话输入：

`先查询 INC-订单服务-连接池耗尽 的变更记录，再根据查询结果输出风险复核结论（高/中/低）和依据。`

页面通过标准：

1. 执行过程先出现检索类节点，再出现复核类节点。
2. 节点数至少 2 条，且体现串联关系。
3. 最终正文包含“风险等级 + 依据”。
4. 依据与前序检索结果一致，若证据不足必须明确说明。

### 13.4 场景 C：插件组合协作（业务闭环）

前置：告警/工单/通知等插件能力已接入，否则该场景不计通过。

会话输入：

`拉取当前 P1 告警，自动创建工单，并发送值班通知。最后返回告警数、工单号、通知状态。`

页面通过标准：

1. 执行过程节点数 >= 3。
2. 节点状态完整展示执行生命周期。
3. 最终正文包含：`告警数`、`工单号`、`通知状态` 三项回执。
4. 某步失败时，返回“部分成功 + 失败步骤说明”。

### 13.5 页面审计核验（推荐）

1. 打开：`/settings/ai/skills`。
2. 点击：`按 Team 查看 A2A 审计`。
3. 输入 `team_id`（来自团队管理列表），可选 `handoff_task_id` / `handoff_trace_id` 过滤。
4. 预期可见字段：`team / task / trace / node / protocol / status`。
5. 失败场景应可对上 `error_summary` 与失败节点。

### 13.6 API/日志核验（可选兜底）

API：

- `GET /admin/skills/traces?team_id=<TEAM_ID>&limit=50`

日志：

- `backend/logs/agent_debug/<YYYYMMDD>/trace-*_stream_*.json`
- `backend/logs/agent_debug/<YYYYMMDD>/trace-*_planner_*.json`

重点字段：

- `plan_id`
- `team_id`
- `task_id`
- `parent_agent_id`
- `child_agent_id`
- `failure_policy`
- `node_status`

### 13.7 验收记录（每次执行必须留档）

1. 执行时间
2. 团队名称 / `TEAM_ID`
3. TL 名称 / `PARENT_AGENT_ID`
4. 场景编号（A/B/C）
5. 输入指令
6. 页面可见节点数
7. 最终状态：成功 / 部分成功 / 失败
8. 回执摘要
9. `trace_id`
10. 失败节点与原因（如有）

## 14. Agent Skill Bridge 插件验收（Phase 16）

目标：验证插件 Skill 源定义、PowerX 治理态导入、Agent Runtime 调用插件 capability handler、插件调试 Chat 统一走 PowerX Agent Session。

### 14.1 插件 Skill 发现

示例插件暴露：

```bash
curl -X GET "$PLUGIN_BASE_URL/api/v1/plugin/skills" \
  -H "Authorization: Bearer $PLUGIN_RUNTIME_TOKEN"
```

预期返回包含：

```json
{
  "skill_id": "mediax.video_rebuilder.cn",
  "provider": "com.powerx.plugin.mediax-studio",
  "version": "1.0.0",
  "executor": {
    "type": "capability",
        "capability": "creation.video_automation.ingest"
  }
}
```

强校验：

1. 缺少 `skill_id/version/description/input_schema/executor` 时，PowerX 导入必须拒绝。
2. 插件源定义只进入 `draft`，不得直接对租户或 Agent 可见。
3. 发布后 `source=plugin`，并能在 Agent Skill 候选池看到。

### 14.2 Agent 调用插件 Skill

通过 PowerX Agent Stream 发起自然语言请求：

```bash
curl -N -G "$POWERX_BASE_URL/api/v1/agents/stream/sse" \
  -H "Authorization: Bearer $TENANT_TOKEN" \
  --data-urlencode "agent_id=1001" \
  --data-urlencode "q=帮我用篮球模板重构这个视频：https://example.com/video.mp4"
```

预期：

1. SSE 出现 `intent -> plan -> node_start -> node_end -> final -> end`。
2. `plan` 中存在 `node.kind=skill`，`skill_id=mediax.video_rebuilder.cn`。
3. PowerX 调用插件：

```text
PowerX Capability Invocation
```

4. 插件收到完整 context：

```json
{
  "tenant_uuid": "tenant_xxx",
  "user_uuid": "user_xxx",
  "agent_id": "agent_xxx",
  "session_id": "session_xxx",
  "message_id": "message_xxx",
  "trace_id": "trace_xxx"
}
```

5. 最终回复来自插件 `PluginSkillResult` 归一化结果，例如任务号、状态、摘要。

### 14.3 插件调试 Chat 验收

打开插件调试 Chat 页面，发送同样请求。

预期：

1. 页面通过 PowerXPlugin Framework Client 调用 PowerX Agent Session/Stream。
2. 网络请求目标是 PowerX：

```text
POST /api/v1/agents/invoke
GET  /api/v1/agents/stream/sse
WS   /api/v1/agents/stream/ws
```

3. 页面不得直接调用：

```text
POST /api/v1/creation/video-automation/ingest
```

4. 本地 Chat 与 Web Agent Chat 的 trace 均能关联到 `session_id/skill_id/plugin_id`。

### 14.4 Fail-fast 验收

构造缺失上下文请求应走 Capability Invocation：

```bash
curl -X POST "$PLUGIN_BASE_URL/api/v1/integration/capabilities/invoke" \
  -H "Authorization: Bearer $PLUGIN_RUNTIME_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "capability_id": "com.powerx.plugins.mediax.video_rebuilder.create",
    "payload": {"urls": ["https://example.com/video.mp4"]},
    "context": {"trace_id": "trace_missing_tenant"}
  }'
```

预期：

```json
{
  "success": false,
  "error": {
    "code": "skill.plugin_context_missing",
    "message": "tenant_uuid is required for plugin skill invocation"
  }
}
```

审计检查：

```bash
curl -X GET "$POWERX_BASE_URL/api/v1/admin/skills/traces?skill_id=mediax.video_rebuilder.cn&limit=20" \
  -H "Authorization: Bearer $ADMIN_TOKEN"
```

重点字段：

1. `trace_id`
2. `tenant_uuid`
3. `provider_plugin_id`
4. `skill_id`
5. `agent_id`
6. `session_id`
7. `executor_path`
8. `status`
9. `error_code`

### 14.5 本地验证记录（2026-06-08）

```bash
cd backend && go test ./internal/service/skills ./internal/server/agent -count=1
# 结果：ok

cd backend && go test ./tests/integration/skills -count=1
# 结果：ok

cd /private/var/www/html/ArtisanCloud/X/PowerX/Core/Plugins/PowerXPlugin/framework/backend/go && \
  go test ./runtime/skills ./runtime/powerx/agent ./runtime/powerx/sts -count=1
# 结果：ok
```

当前实现边界：

1. 已完成插件 Framework runtime/client、插件 skill discovery service、plugin HTTP executor、context fail-fast、trace 字段与错误码映射。
2. `T125` 的服务能力已具备，但尚未挂入 `backend/internal/infra/plugin/manager/*` 的安装/启用生命周期。
3. `T130/T134` 已补验收规格，真实插件调试 Chat 页面仍需在插件 connector 或 Web Admin 插件页实现后再完成勾选。
4. `web-admin/tests/e2e/plugin-agent-skill-bridge.spec.ts` 当前为 `describe.skip`，原因是本阶段尚未交付插件调试 Chat 页面与可用连接前置；启用前需先完成 `T130`。

## 15. Agent Run Trace & Report 验收

目标：验证一轮 Agent 消息可以生成结构化运行时日志，root 用户可查看节点链路并下载智能对话报告。

### 15.1 本地配置

建议本地开发默认启用 Local Sink：

```bash
export AGENT_TRACE_ENABLED=true
export AGENT_TRACE_LOCAL_ENABLED=true
export AGENT_TRACE_LOCAL_DIR=backend/logs/agents
export AGENT_TRACE_ARTIFACT_POLICY=redacted
export AGENT_TRACE_MAX_ARTIFACT_BYTES=1048576
```

预期写入目录：

```text
backend/logs/agents/{tenant_uuid}/{session_id}/{message_id}/
  run.json
  timeline.jsonl
  nodes/*.json
  artifacts/*
  report.md
  report.json
```

### 15.2 触发一轮 Agent Run

```bash
curl -N -G "$POWERX_BASE_URL/api/v1/agents/stream/sse" \
  -H "Authorization: Bearer $TENANT_TOKEN" \
  --data-urlencode "agent_id=$AGENT_ID" \
  --data-urlencode "session_id=$SESSION_ID" \
  --data-urlencode "q=帮我分析这个视频并给出重构建议"
```

记录返回或服务端生成的：

```text
tenant_uuid
session_id
message_id
trace_id
run_id
```

本地文件检查：

```bash
find backend/logs/agents -path "*/$SESSION_ID/*" -maxdepth 5 -type f | sort
```

必须至少存在：

1. `run.json`
2. `timeline.jsonl`
3. `nodes/*receive_message*.json`
4. `nodes/*intent_recognition*.json`
5. `nodes/*planner*.json`
6. `nodes/*final_response*.json`

### 15.3 Root 查询 Message Trace

```bash
curl -G "$POWERX_BASE_URL/api/v1/admin/agent-traces/messages/$MESSAGE_ID" \
  -H "Authorization: Bearer $ROOT_TOKEN" \
  --data-urlencode "tenant_uuid=$TENANT_UUID" \
  --data-urlencode "source=local"
```

预期响应包含：

```json
{
  "tenant_uuid": "tenant_xxx",
  "session_id": "session_xxx",
  "message_id": "message_xxx",
  "run_id": "run_xxx",
  "trace_id": "trace_xxx",
  "summary": {
    "status": "completed",
    "node_count": 6,
    "event_count": 12,
    "error_count": 0
  }
}
```

### 15.4 下载 Message 报告

Markdown：

```bash
curl -L "$POWERX_BASE_URL/api/v1/admin/agent-traces/messages/$MESSAGE_ID/report?format=markdown&source=local" \
  -H "Authorization: Bearer $ROOT_TOKEN" \
  -o agent-message-report.md
```

JSON：

```bash
curl -L "$POWERX_BASE_URL/api/v1/admin/agent-traces/messages/$MESSAGE_ID/report?format=json&source=local" \
  -H "Authorization: Bearer $ROOT_TOKEN" \
  -o agent-message-report.json
```

报告必须包含：

1. Summary
2. User Message
3. Runtime Timeline
4. Intent Recognition
5. Planner
6. Skill / Tool Invocation
7. Final Response
8. Errors / Warnings

### 15.5 Root-only 权限验收

非 root token：

```bash
curl -i "$POWERX_BASE_URL/api/v1/admin/agent-traces/messages/$MESSAGE_ID" \
  -H "Authorization: Bearer $ADMIN_OR_TENANT_TOKEN"
```

预期：

```json
{
  "code": 403,
  "message": "AGENT_TRACE_ROOT_REQUIRED"
}
```

### 15.6 Loki 查询样例

生产环境启用：

```bash
export AGENT_TRACE_LOKI_ENABLED=true
export AGENT_TRACE_LOKI_ENDPOINT=http://loki:3100
```

LogQL 示例：

```logql
{service="powerx-agent", component="agent-runtime", tenant_uuid="$TENANT_UUID", session_id="$SESSION_ID", message_id="$MESSAGE_ID"}
```

节点筛选：

```logql
{service="powerx-agent", component="agent-runtime", run_id="$RUN_ID", node_kind="skill_invoke", status="success"}
```

### 15.7 页面验收

Root 用户打开：

```text
/agent/traces
```

验收点：

1. 可按 `tenant_uuid/session_id/message_id/run_id/trace_id` 搜索。
2. 顶部指标卡显示状态、节点、事件、错误。
3. 中间展示节点链路 timeline。
4. 右侧展示节点快照、Skill/Tool 输入输出、错误详情。
5. 可点击下载 Message JSON 与 Markdown 报告。

### 15.8 回归命令

```bash
cd backend && go test ./internal/service/agent_trace ./internal/server/agent ./internal/server/agent/runtime ./internal/transport/http/admin/agenttrace -count=1
cd backend && go test ./tests/integration/skills -run TestAgentRunTraceReportQueryByMessageID -count=1
cd backend && go test ./tests/contract/http/agent_trace -run TestAgentTraceRootOnlyContract -count=1
cd web-admin && npm run test:e2e -- tests/e2e/agent-run-trace-report.spec.ts
```

### 15.9 本地验证记录（2026-06-08）

本轮已执行：

```bash
cd backend && go test ./internal/bootstrap ./internal/infra/plugin/manager ./internal/transport/http/admin/agenttrace ./tests/contract/http/agent_trace ./tests/integration/skills -run 'TestAgentRunTraceReportQueryByMessageID|TestSkillAgentCompositePlanExecuteWithEventSourceScope|TestSkillAgentNoIntentFallbackToNormalReply'
cd backend && go test ./tests/contract/http/agent_trace -run TestAgentTraceRootOnlyContract
cd web-admin && npm run build
```

结果：

1. Agent Trace API、root-only contract、目标 integration 均通过。
2. Nuxt build 通过；存在项目既有 Browserslist、dynamic import、chunk size warning。
3. `go test ./tests/integration/skills` 全量当前仍受既有 SQLite `agent_settings` 表缺失测试影响，目标 Agent Trace/Skill Bridge 用例已定向通过。

### 15.10 回滚策略

1. 设置 `AGENT_TRACE_ENABLED=false` 可关闭 Agent Trace Logger。
2. 设置 `AGENT_TRACE_LOKI_ENABLED=false` 可仅保留本地文件 sink。
3. 删除或隐藏 `/agent/traces` 菜单入口不影响后端 API；后端 root-only 仍保留权限边界。
4. 插件 Skill 发现接入在插件 enable 阶段执行；如插件暂未实现 `GET /api/v1/plugin/skills`，启用会 fail-fast，应先补插件 Framework Skill 路由再启用。

## 16. 已废止：Core-only A2A 发布准备 MVP

本节保留为历史验证记录，不能用于当前 seed、验收或运行时实现。当前唯一默认示例是营销活动复盘协作，且只允许通过 `SkillDefinitionRevision` 的声明式 Runtime 执行；请使用 [`docs/guides/agent/runtime/declarative-skill-runtime.md`](../../docs/guides/agent/runtime/declarative-skill-runtime.md) 的迁移、seed 与验证步骤。

### 16.1 Seed 初始化

执行：

```bash
cd backend
make seed
```

预期 seed 以 upsert 方式初始化以下对象，重复执行不会重复插入或唯一索引冲突：

| 类型 | Key |
| --- | --- |
| Agent | `release.coordinator` |
| Agent | `release.knowledge_analyst` |
| Agent | `release.workflow_planner` |
| Agent | `release.notification_scheduler` |
| Team | `发布准备协作团队` |
| Skill | `powerx.release.knowledge_analysis` |
| Skill | `powerx.release.workflow_planning` |
| Skill | `powerx.release.notification_schedule` |
| Skill | `powerx.release.report_synthesis` |

SQL 校验示例：

```sql
select key, name from agents
where key in (
  'release.coordinator',
  'release.knowledge_analyst',
  'release.workflow_planner',
  'release.notification_scheduler'
);

select skill_id, status, is_latest_published
from skills_registry_records
where skill_id like 'powerx.release.%';

select team_key, display_name_i18n, status
from agent_teams
where team_key = 'release.readiness';
```

预期：

1. 四个 Agent 均存在。
2. 四个 `powerx.release.*` Skill 均为 `published` 且 `is_latest_published=true`。
3. `发布准备协作团队` 为 active。
4. Agent-Skill Binding 与 TeamMember 关系存在。

### 16.2 MVP 测试命令

```bash
cd backend && go test ./tests/integration/skills \
  -run 'TestSkillAgentA2AReleaseReadinessSeed|TestSkillAgentA2AReleaseReadinessMVP|TestSkillAgentA2AReleaseReadinessPartialFailure' \
  -count=1
```

测试必须满足：

1. 不启动 PowerXPlugin。
2. 不安装任何插件。
3. 不调用插件 capability handler。
4. 从数据库读取 seed 出来的 Agent、Skill、Team。
5. 显式执行包含三个 `agent_handoff` 节点的发布准备 plan。

### 16.3 业务验收输入

用于页面或 API 调试的自然语言输入：

```text
帮我准备 6 月 18 日 PowerX Core v0.9.2 的发布准备报告，
重点检查 Agent Skill Bridge、插件安装、回滚风险，并生成通知计划。
```

预期最终报告包含：

1. 发布目标与范围。
2. Agent Skill Bridge / 插件安装 / 回滚风险摘要。
3. 发布执行步骤。
4. 验证 checklist。
5. 回滚步骤。
6. 通知对象、通知时间和值班升级路径。
7. 子任务状态，如果某个子 Agent 失败，必须明确标注部分失败。

### 16.4 Trace 验收

root 用户在 Agent Trace 中应能看到：

1. `node_kind=agent_handoff` 的三个子节点。
2. 每个节点包含 `team_uuid/team_key/parent_agent_uuid/child_agent_uuid/handoff_task_id/failure_policy`。
3. 汇总节点依赖三个子节点。
4. Message 报告包含三个子 Agent 的输入摘要、输出摘要或失败原因。

### 16.5 设计参考

团队角色说明：

- Team Role 是平台固定枚举，集中维护为 `planner/retriever/executor/reviewer`。
- 页面只给子 Agent 展示 `retriever/executor/reviewer`。
- 后端写入成员时拒绝 `planner` 或未知 role。
- Role 只表达团队职责语义；实际可用能力仍取决于 Agent-Skill Binding。

完整设计见：

```text
docs/plan/ai_engineering/agent/multi_agent_a2a.md
```

### 16.6 本地验证记录（2026-06-15）

本轮已执行：

```bash
cd backend && go test ./tests/integration/skills -run 'TestSkillAgentA2AReleaseReadiness' -count=1
cd backend && go test ./internal/server/agent/persistence/repository -run 'TestAgentSkillBinding|Test.*Agent' -count=1
cd backend && go test ./internal/server/agent -run 'Test.*Invoker|Test.*Handoff|Test.*Execute' -count=1
```

结果：

1. Core-only A2A seed 幂等测试通过，重复 seed 后 Agent、Skill、Binding、Team、TeamMember 数量稳定。
2. 发布准备 MVP plan 测试通过，3 个 `agent_handoff` 节点和 1 个 `powerx.release.report_synthesis` 汇总节点可执行。
3. `failure_policy=continue` 部分失败测试通过，最终报告标注部分成功。
4. 上下文隔离测试通过，子 Agent 只收到 release metadata/context refs，不包含完整 session 或全局候选池。

## 17. Agent Response Planning 回归

目标：验证 Agent 最终回复已按 `ResponsePlanner -> Context Builder -> Final Response -> Message Meta` 分层执行，避免把全局候选池误当成当前 Agent 能力。

### 17.1 能力介绍只展示当前 Agent 绑定能力

前置条件：

1. 准备一个只绑定单个 Skill 的 Agent。
2. 确认该 Skill 为 `published` 且 `is_latest_published=true`。
3. 确认当前租户有该 Agent 和 Skill 的使用权限。

操作：

```text
在 Agent Chat 中发送：你能做什么？
```

预期：

1. SSE/debug event 出现 `response_plan`。
2. `response_plan.response_mode=capability_intro`。
3. `response_plan.target_capability_ids` 只包含当前 Agent 已绑定能力。
4. 最终回答不出现未绑定的全局 system/public skills 或平台内部 tools。
5. Agent Trace 中存在 `response_planner/context_builder/final_response/history_persist` 节点。

失败定位：

1. 如果回答出现全局能力，检查 Context Builder 是否仍注入全局候选池。
2. 如果没有 `response_plan`，检查 Agent Stream handler 是否透传 debug event。

### 17.2 能力使用说明不重复完整介绍

操作：

```text
第一轮：你能做什么？
第二轮：第一个能力怎么用？
```

预期：

1. 第一轮 assistant message meta 写入 `response_mode=capability_intro`。
2. 第二轮 `response_mode=capability_howto`。
3. 第二轮回答只说明目标能力需要哪些信息和示例，不重新完整介绍所有能力。
4. 去重依据来自 assistant message meta，不是文本匹配。

### 17.3 缺参数进入澄清模式

操作：

```text
帮我创建一个模板
```

预期：

1. 如果目标 Skill `input_schema.required` 缺少必要字段，`response_mode=clarify_params`。
2. `missing_fields` 列出缺失字段。
3. 最终回答引导用户补充参数，不直接执行失败。

### 17.4 执行结果进入 skill_execution

操作：

```text
帮我创建一个名称为 Release Notice 的模板，类型是通知
```

预期：

1. Planner 产生 skill/tool task。
2. 执行后 `response_mode=skill_execution`。
3. 最终回答总结成功/失败状态和下一步，不暴露 executor path、stack 或 raw trace。

### 17.5 错误解释进入 error_explain

操作：构造一个 executor 返回稳定错误码的测试用例。

预期：

1. `response_mode=error_explain`。
2. 回复包含用户可理解的失败原因和可操作下一步。
3. Agent Trace 节点保留 `error_code/error_summary`。

### 17.6 建议测试命令

```bash
cd backend && go test ./internal/server/agent/... \
  -run 'Test.*ResponsePlan|Test.*ContextBuilder|Test.*FinalResponse|Test.*AssistantMessageMeta' \
  -count=1
```

验收口径：

1. ResponsePlan schema 校验通过。
2. Context Builder 按 mode 注入正确上下文层。
3. Message meta 持久化并可用于下一轮去重。
4. Trace 报告可查看 response plan、context layers 和 final response model。
