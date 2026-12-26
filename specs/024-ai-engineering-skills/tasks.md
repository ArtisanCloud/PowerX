# Tasks: PowerX Skills 管理与治理

**Input**: Design documents from `/specs/024-ai-engineering-skills/`  
**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/, quickstart.md

**Tests**: 本特性要求双路径一致性、审计追溯和多租户隔离，需包含契约测试与集成测试。  
**Organization**: 任务按用户故事分组，保证每个故事可独立实现、独立验证与独立演示。

## Format: `[ID] [P?] [Story] Description`
- **[P]**: 可并行（不同文件且无直接依赖）
- **[Story]**: 对应用户故事（US1/US2/US3/US4）
- 每个任务均包含明确文件路径

## Phase 1: Setup (Shared Infrastructure)

- [X] T001 [P] [Shared] 建立 Skills 模块目录骨架与占位 README：`backend/internal/service/skills/`, `backend/internal/transport/http/admin/skills/`, `backend/internal/transport/http/openapi/skills/`, `backend/internal/transport/grpc/skills/`, `backend/pkg/corex/db/persistence/model/skills/`, `backend/pkg/corex/db/persistence/repository/skills/`
- [X] T002 [P] [Shared] 将合同文件同步到后端权威位置并对齐命名：`backend/api/grpc/contracts/powerx/skills/v1/skills.proto`（基于 `specs/024-ai-engineering-skills/contracts/skills-service.proto`）
- [X] T003 [Shared] 生成并校验 proto 产物：`backend/api/grpc/gen/go/powerx/skills/v1/`
- [X] T004 [P] [Shared] 新建前端服务入口与页面壳：`web-admin/app/composables/api/services/skillsService.ts`, `web-admin/app/pages/settings/ai/skills.vue`

---

## Phase 2: Foundational (Blocking Prerequisites)

**⚠️ CRITICAL**: 本阶段完成前，不进入任何用户故事实现。

- [X] T005 [Shared] 定义核心实体模型 `SkillRegistryRecord` 与 `OfficialSkillCatalogEntry`：`backend/pkg/corex/db/persistence/model/skills/skill_registry_record.go`, `backend/pkg/corex/db/persistence/model/skills/official_skill_catalog_entry.go`
- [X] T006 [P] [Shared] 定义核心实体模型 `SkillCapabilityBinding` 与 `SkillLifecycleAudit`：`backend/pkg/corex/db/persistence/model/skills/skill_capability_binding.go`, `backend/pkg/corex/db/persistence/model/skills/skill_lifecycle_audit.go`
- [X] T007 [P] [Shared] 定义核心实体模型 `SkillExecutionTrace`：`backend/pkg/corex/db/persistence/model/skills/skill_execution_trace.go`
- [X] T008 [Shared] 挂载统一迁移入口：`backend/pkg/corex/db/database/migration.go`
- [X] T009 [P] [Shared] 实现 repository：`backend/pkg/corex/db/persistence/repository/skills/skill_registry_repository.go`
- [X] T010 [P] [Shared] 实现 repository：`backend/pkg/corex/db/persistence/repository/skills/skill_trace_repository.go`
- [X] T011 [Shared] 实现基础 service（状态机、latest published 指针、互斥发布/回滚）：`backend/internal/service/skills/lifecycle_service.go`
- [X] T012 [P] [Shared] 实现基础 service（导入校验、checksum/signature 策略、来源元数据登记）：`backend/internal/service/skills/import_service.go`
- [X] T013 [P] [Shared] 实现基础 service（调用路由、默认版本解析、权限前置检查）：`backend/internal/service/skills/invoke_service.go`
- [X] T014 [Shared] 接入审计与 trace 写入中间能力：`backend/internal/service/skills/audit_trace_service.go`

**Checkpoint**: 迁移、实体、仓储、核心服务可用；可进入用户故事开发。

---

## Phase 3: User Story 1 - 管理员统一管理 Skills 生命周期 (Priority: P1) 🎯 MVP

**Goal**: 管理员可完成登记、发布、回滚、停用与官方目录查看。  
**Independent Test**: 单个 Skill 可从 draft 发布、再回滚，且审计记录完整。

### Tests for User Story 1

- [X] T015 [P] [US1] HTTP 合同契约测试（admin 路由全集）：`backend/tests/contract/skills/http_admin_skills_contract_test.go`（对应 `specs/024-ai-engineering-skills/contracts/http-openapi.yaml`）
- [X] T016 [P] [US1] gRPC 合同契约测试（SkillAdminService）：`backend/tests/contract/skills/grpc_skill_admin_contract_test.go`（对应 `backend/api/grpc/contracts/powerx/skills/v1/skills.proto`）
- [X] T017 [P] [US1] 集成测试：发布/回滚状态机与 latest 指针正确：`backend/tests/integration/skills/skill_lifecycle_integration_test.go`

### Implementation for User Story 1

- [X] T018 [US1] 实现官方目录查询接口 `GET /admin/skills/catalog`：`backend/internal/transport/http/admin/skills/catalog_handler.go`
- [X] T019 [US1] 实现注册与列表接口 `POST/GET /admin/skills`：`backend/internal/transport/http/admin/skills/registry_handler.go`
- [X] T020 [US1] 实现发布接口 `POST /admin/skills/{skillId}/publish`（人工审批门禁）：`backend/internal/transport/http/admin/skills/publish_handler.go`
- [X] T021 [US1] 实现回滚接口 `POST /admin/skills/{skillId}/rollback`：`backend/internal/transport/http/admin/skills/rollback_handler.go`
- [X] T022 [US1] 实现管理路由装配与权限约束：admin root only：`backend/internal/transport/http/admin/skills/routes.go`
- [X] T023 [US1] 实现 gRPC SkillAdminService（List/Import/Publish/Rollback/Bind）：`backend/internal/transport/grpc/skills/admin_service.go`
- [X] T024 [US1] Web Admin 页面首版（目录 + registry 列表 + 发布/回滚按钮）：`web-admin/app/pages/settings/ai/skills.vue`

**Checkpoint**: US1 独立可演示（管理闭环完成）。

---

## Phase 4: User Story 2 - 开发者与第三方可受控导入 Skills (Priority: P1)

**Goal**: 支持上传 Bundle 导入、来源元数据登记、导入失败可解释。  
**Independent Test**: 完整导入成功进入 draft，缺失校验信息时被拒绝。

### Tests for User Story 2

- [X] T025 [P] [US2] 集成测试：上传导入 + metadata 追溯 + draft 状态：`backend/tests/integration/skills/skill_import_integration_test.go`
- [X] T026 [P] [US2] 集成测试：checksum 缺失/不匹配拒绝发布：`backend/tests/integration/skills/skill_integrity_integration_test.go`

### Implementation for User Story 2

- [X] T027 [US2] 实现导入接口 `POST /admin/skills/import`（仅 upload 模式）：`backend/internal/transport/http/admin/skills/import_handler.go`
- [X] T028 [US2] 实现导入业务规则（禁用远程仓库在线拉取）：`backend/internal/service/skills/import_service.go`
- [X] T029 [US2] 实现完整性策略开关（checksum 强制、signature 可配置强制）：`backend/internal/service/skills/integrity_policy.go`
- [X] T030 [US2] 实现 Web Admin 导入表单（bundle + source_url/source_ref）：`web-admin/app/components/settings/ai/skills/ImportForm.vue`
- [X] T031 [US2] 实现前端 API 调用与错误提示映射：`web-admin/app/composables/api/services/skillsService.ts`

**Checkpoint**: US2 独立可演示（受控导入闭环完成）。

---

## Phase 5: User Story 3 - 租户与 Agent 双路径调用一致 (Priority: P2)

**Goal**: `tenant/skills/invoke` 与 `tenant/invocations` 返回一致语义，默认版本解析稳定。  
**Independent Test**: 同一 skill 两条路径调用结果一致，未传 version 自动命中 latest published。

### Tests for User Story 3

- [X] T032 [P] [US3] 集成测试：直接调用路径（tenant/skills/invoke）：`backend/tests/integration/skills/skill_invoke_direct_integration_test.go`
- [X] T033 [P] [US3] 集成测试：统一入口路径（tenant/invocations, preferred_protocol=skill）：`backend/tests/integration/skills/skill_invoke_unified_integration_test.go`
- [X] T034 [P] [US3] 集成测试：未传 version 默认 latest published：`backend/tests/integration/skills/skill_default_version_integration_test.go`

### Implementation for User Story 3

- [X] T035 [US3] 实现 `POST /tenant/skills/invoke`：`backend/internal/transport/http/openapi/skills/invoke_handler.go`
- [X] T036 [US3] 实现统一入口 skill 适配（preferred_protocol=skill）：`backend/internal/service/skills/adapter_service.go`
- [X] T037 [US3] 实现 gRPC SkillInvokeService：`backend/internal/transport/grpc/skills/invoke_service.go`
- [X] T038 [US3] 实现 capability 绑定接口 `POST /admin/skills/{skillId}/bind-capability`：`backend/internal/transport/http/admin/skills/binding_handler.go`
- [X] T039 [US3] 对齐错误码与统一响应 envelope：`backend/internal/service/skills/response_mapper.go`

**Checkpoint**: US3 独立可演示（双路径一致性达成）。

---

## Phase 6: User Story 4 - 审计与隔离满足治理要求 (Priority: P2)

**Goal**: 全链路审计可追溯、跨租户访问严格阻断。  
**Independent Test**: 调用与管理动作均可按 trace_id 检索，跨租户查询被拒绝。

### Tests for User Story 4

- [X] T040 [P] [US4] 集成测试：关键管理动作审计记录完整：`backend/tests/integration/skills/skill_audit_integration_test.go`
- [X] T041 [P] [US4] 集成测试：跨租户 trace 查询阻断：`backend/tests/integration/skills/skill_tenant_isolation_integration_test.go`

### Implementation for User Story 4

- [X] T042 [US4] 实现审计查询接口与筛选：`backend/internal/transport/http/admin/skills/audit_handler.go`
- [X] T043 [US4] 补全审计字段（import/publish/rollback/bind/invoke）：`backend/internal/service/skills/audit_trace_service.go`
- [X] T044 [US4] 补全 trace 指标与标签（skill_id/version/tenant_uuid）：`backend/internal/service/skills/metrics.go`
- [X] T045 [US4] Web Admin 增加审计与版本历史抽屉：`web-admin/app/components/settings/ai/skills/AuditDrawer.vue`

**Checkpoint**: US4 独立可演示（治理与隔离闭环达成）。

---

## Phase 7: Polish & Cross-Cutting Concerns

- [X] T046 [P] [Shared] 补充单元测试（状态机、完整性策略、默认版本解析）：`backend/internal/service/skills/*_test.go`
- [X] T047 [P] [Shared] 运行 quickstart 全链路并记录结果：`specs/024-ai-engineering-skills/quickstart.md`
- [X] T048 [P] [Shared] 文档回写（实现偏差、接口样例、运维注意事项）：`specs/024-ai-engineering-skills/*.md`
- [X] T049 [Shared] 性能与可靠性基线验证（导入耗时、调用一致性、审计写入成功率）：`backend/tests/integration/skills/skill_nonfunc_integration_test.go`
- [X] T050 [Shared] 设计并落地 Skill 匹配硬过滤层（tenant/scope/status/tool_grants/source）：`backend/internal/server/agent/*`, `backend/internal/service/skills/*`
- [X] T051 [P] [Shared] 实现候选召回与重排流程编排（硬过滤后 top-k 输出）：`backend/internal/server/agent/intent/*`, `backend/internal/server/agent/manager_intent.go`
- [X] T052 [P] [Shared] 增加高基数场景回归测试（单 Agent 10k Skill 不走全量扫描主路径）：`backend/tests/integration/skills/skill_matching_scale_integration_test.go`
- [X] T053 [Shared] 增加租户来源策略配置接口（GET/PUT source allowlist）并接入租户设置存储：`backend/internal/transport/http/admin/agent/*`, `backend/internal/service/skills/*`, `backend/pkg/corex/db/persistence/repository/setting/*`
- [X] T054 [P] [Shared] 在 AI 设置页增加 Skills 来源策略可视化配置卡片（含校验与保存提示）：`web-admin/app/pages/settings/ai/*`, `web-admin/app/composables/api/services/*`

---

## Phase 8: Agent 统一编排基线（LLM Intent + Planner + Tool-Calling）

- [X] T055 [Shared] 在 Spec/Contract 层补充 Agent 主入口闭环契约（invoke/stream 的 plan 结构、node 事件语义）：`specs/024-ai-engineering-skills/contracts/http-openapi.yaml`, `docs/plan/ai_engineering/skills/api_contracts.md`
- [X] T056 [P] [Shared] 扩展技能候选模型（skills match candidate 增加 intent/tags/semantic metadata）：`backend/pkg/corex/db/persistence/model/skills/*`, `backend/pkg/corex/db/persistence/repository/skills/*`
- [X] T057 [Shared] 实现多技能召回与重排输出（top-k + reason），并接入 Agent 意图阶段：`backend/internal/server/agent/intent/*`, `backend/internal/service/skills/adapter_service.go`
- [X] T058 [Shared] 实现 Planner DAG（串并行分组、依赖、失败策略）并接入 Agent invoke 主链路：`backend/internal/transport/http/admin/agent/chat_handler.go`, `backend/internal/server/agent/runtime/*`
- [X] T059 [Shared] 在 Planner 决策层接入 LLM Tool-Calling（受控工具清单 + 参数校验 + fallback）：`backend/internal/server/agent/*`, `backend/internal/service/skills/*`
- [X] T060 [P] [US3] 新增集成测试：多技能并行计划执行一致性：`backend/tests/integration/skills/skill_multi_plan_integration_test.go`
- [X] T061 [P] [US3] 新增集成测试：Tool-Calling 命中未授权技能应被硬过滤拒绝：`backend/tests/integration/skills/skill_tool_call_authz_integration_test.go`
- [X] T062 [US4] 扩展审计/追踪模型（plan_id/node_id/node_status/retry_trace）并提供查询：`backend/internal/service/skills/audit_trace_service.go`, `backend/internal/transport/http/admin/skills/audit_handler.go`
- [X] T063 [P] [US1] Web Admin 增加 Planner/执行图可视化（按 plan_id 查看节点轨迹）：`web-admin/app/pages/settings/ai/skills.vue`, `web-admin/app/components/settings/ai/skills/*`

---

## Phase 9: 去除旧策略（移除 Flow-only 规划路径）

- [X] T064 [Shared] 文档对齐：移除“Flow-only/按 flow 路由候选”叙述，统一为 LLM 意图识别 + `workflow|skill|tooling|llm` 计划编排：`specs/024-ai-engineering-skills/*.md`, `docs/plan/ai_engineering/skills/*.md`
- [X] T065 [Shared] 重构 Agent 候选装载层：以统一候选池替换 `routesByFlow` 单一来源，并按 agent 绑定/租户策略过滤：`backend/internal/server/agent/manager_tool_calling.go`, `backend/internal/server/agent/manager_intent.go`, `backend/internal/server/agent/bootstrap/*`
- [X] T066 [P] [US3] 重构 Planner 节点模型：显式 `node.kind=workflow|skill|tooling|llm`，禁止以 flow 作为计划唯一节点类型：`backend/internal/server/agent/runtime/*`, `backend/pkg/dto/stream_events.go`
- [X] T067 [P] [US3] 重构执行分发器：按 `node.kind` 路由到 workflow/skill/tooling/llm 执行器，未命中时回落普通对话：`backend/internal/server/agent/runtime/engine.go`, `backend/internal/server/agent/manager_execute.go`
- [X] T068 [P] [US3] 集成测试：验证“仅 seed third-party skill、无 flow 路由”也能被 Agent 识别与执行：`backend/tests/integration/skills/skill_agent_unified_orchestration_test.go`
- [X] T069 [P] [US3] 集成测试：验证无意图命中时返回普通 LLM 回复，且 SSE 事件包含 `intent` + `final` 无执行节点：`backend/tests/integration/skills/skill_agent_no_intent_fallback_test.go`
- [X] T070 [US4] 观测增强：统一输出 `intent/plan/node_start/node_end/final` 事件结构，并标注 `planner_mode=unified`：`backend/internal/transport/http/admin/agent/chat_handler.go`, `backend/pkg/dto/stream_events.go`

---

## Phase 10: 真实执行链路升级（Skill/Tooling 落库权威）

- [X] T071 [Shared] 将 Agent `node.kind=skill` 执行器接入真实 Skill 服务链（direct invoke + unified adapter），移除占位返回：`backend/internal/server/agent/manager.go`, `backend/internal/server/agent/manager_execute.go`, `backend/internal/server/agent/bootstrap/init.go`
- [X] T072 [Shared] 将 Agent `node.kind=tooling` 执行器接入 Capability InvocationService（capability registry 为 tooling 落库权威）：`backend/internal/server/agent/manager.go`, `backend/internal/server/agent/manager_execute.go`, `backend/internal/server/agent/bootstrap/init.go`
- [X] T073 [P] [US3] 执行上下文补全：透传 `tenant_uuid/user_id/env/trace_id` 到统一编排执行元数据，保证 skill/tooling 调用具备租户语义：`backend/internal/server/agent/runtime/engine.go`
- [X] T074 [P] [US3] 单元测试：校验 `skill/tooling` 节点调用器已接线并返回统一结果元数据：`backend/internal/server/agent/manager_execute_unified_invoker_test.go`
- [X] T075 [Shared] 文档回写：明确 tooling 的数据库权威源为 capability registry（非内存-only），并同步开发计划：`specs/024-ai-engineering-skills/*.md`, `docs/plan/ai_engineering/skills/*.md`

---

## Phase 11: 候选分层与组合规划（System + Agent）

- [X] T076 [Shared] 设计并实现候选聚合器：按 `workflow|skill|tooling` 分区，合并 `system builtin + agent custom` 两层来源并去重：`backend/internal/server/agent/*`, `backend/internal/service/skills/*`, `backend/internal/service/capability_registry/*`
- [X] T077 [Shared] 统一硬过滤前置到候选构建阶段（tenant/visibility/status/source/tool_grants/agent binding），禁止未授权候选进入 LLM：`backend/internal/server/agent/manager_intent.go`, `backend/internal/server/agent/manager_tool_calling.go`
- [X] T078 [P] [US3] 重构 LLM 决策输入：从“单段工具文本”升级为结构化分区清单（workflow/skill/tooling + source 标记 + 参数 schema）：`backend/internal/server/agent/manager_tool_calling.go`
- [X] T079 [P] [US3] 扩展 Planner 节点元信息：新增 `source_scope=system|agent` 及组合依赖标注（workflow->skill/tooling）：`backend/pkg/corex/flow/schemas/plan.go`, `backend/internal/server/agent/manager_plan.go`, `backend/internal/server/agent/runtime/*`
- [X] T080 [P] [US3] 集成测试：验证“system + agent 同名候选去重优先级”和“未授权候选不可见”：`backend/tests/integration/skills/skill_agent_candidate_layering_test.go`
- [X] T081 [P] [US3] 集成测试：验证组合规划（workflow->skill/tooling）可执行且事件中包含 `node_kind/node_ref/source_scope`：`backend/tests/integration/skills/skill_agent_composite_plan_test.go`
- [X] T082 [Shared] 文档回写：补齐 system/agent 双层候选策略、组合规划与测试矩阵：`specs/024-ai-engineering-skills/*.md`, `docs/plan/ai_engineering/skills/*.md`

---

## Phase 12: Context 优化机制（Token 成本与延迟治理）

- [X] T083 [Shared] 设计并实现 Context 分层拼装器（L0-L5：固定前缀/能力目录摘要/结构化摘要/最近窗口/检索片段/当前输入）：`backend/internal/server/agent/runtime/*`, `backend/internal/service/agent/*`
- [X] T084 [Shared] 实现请求前 token 预算器与裁剪策略（retrieval trim -> recent window trim -> summary refresh）：`backend/internal/server/agent/runtime/*`, `backend/internal/service/agent/*`
- [X] T085 [P] [Shared] 将会话摘要升级为结构化 schema（facts/decisions/open_issues/constraints）并兼容旧文本摘要：`backend/internal/service/agent/chat_history_service.go`, `backend/internal/server/agent/persistence/model/session_gorm.go`
- [X] T086 [P] [Shared] 新增 context optimizer 配置（enabled/max_prompt_tokens/reserved_completion_tokens/recent_messages/retrieval_top_k/cache_mode/summary_refresh_interval_sec）：`etc/config.yaml`, `backend/internal/server/agent/config/*`, `backend/internal/server/agent/bootstrap/*`
- [X] T087 [Shared] 实现 Provider 无关缓存策略探测与透传（OpenAI/Anthropic/Gemini/自托管能力探测）：`backend/internal/service/ai/*`, `backend/internal/server/agent/runtime/*`
- [X] T088 [P] [US4] 观测增强：记录并落盘 `prompt_tokens/completion_tokens/cached_tokens/context_layers_size/trim_actions`：`backend/internal/transport/http/admin/agent/chat_handler.go`, `backend/internal/service/skills/audit_trace_service.go`, `backend/logs/agent_debug/*`
- [X] T089 [P] [US3] 集成测试：30+轮会话下预算裁剪可用且无上下文爆窗：`backend/tests/integration/skills/skill_agent_context_budget_integration_test.go`
- [X] T090 [P] [US3] 集成测试：缓存支持模型的前缀命中率与响应时延回归：`backend/tests/integration/skills/skill_agent_prompt_cache_integration_test.go`
- [X] T091 [Shared] 文档与操作手册回写：新增 Context 优化章节与验证步骤：`specs/024-ai-engineering-skills/context-optimization.md`, `specs/024-ai-engineering-skills/quickstart.md`, `docs/guides/agent/skills/*`

---

## Phase 13: Planner 提速专项（候选压缩 + Prompt 瘦身 + 决策缓存）

- [X] T092 [Shared] 实现 Planner 候选预筛（Top-K + 分区配额），禁止全量候选直接拼接进入 Planner：`backend/internal/server/agent/manager_tool_calling.go`, `backend/internal/server/agent/manager_intent.go`
- [X] T093 [P] [Shared] 实现 Planner Prompt 瘦身（compact schema + 去冗余说明），并保持 JSON-only 决策契约：`backend/internal/server/agent/manager_tool_calling.go`
- [X] T094 [P] [US3] 实现 Planner 决策缓存（短 TTL + 候选指纹），并接入统一缓存机制（Redis driver）：`backend/internal/server/agent/*`, `backend/internal/service/agent/*`
- [X] T095 [P] [US4] 增强观测字段（before/after 候选数、planner cache hit、planner parse retry），落盘到 `agent_debug` 与审计：`backend/internal/transport/http/admin/agent/chat_handler.go`, `backend/internal/service/skills/audit_trace_service.go`
- [X] T096 [P] [US3] 集成测试：hello-echo/prompt-template 场景下 planner 延迟与 token 回归（对比基线）：`backend/tests/integration/skills/skill_agent_planner_latency_integration_test.go`
- [X] T097 [Shared] Web Admin 配置扩展：Context Optimizer 页面增加 Planner Optimizer 配置项与发布流程：`web-admin/app/pages/settings/ai/context-optimizer.vue`, `web-admin/app/composables/api/services/aiSettingService.ts`, `web-admin/i18n/locales/zh.json`, `web-admin/i18n/locales/en.json`
- [X] T098 [Shared] 文档回写：补充 Planner 提速操作手册、灰度方案、回滚策略：`specs/024-ai-engineering-skills/context-optimization.md`, `specs/024-ai-engineering-skills/quickstart.md`, `docs/guides/agent/skills/test_use_cases/04_intent_to_planner_decision.md`

---

## Phase 14: A2A 多 Agent 协作（主 Agent 分发与子 Agent 回收）

- [X] T099 [Shared] 扩展 Agent 计划模型：新增 `node.kind=agent_handoff` 与 handoff metadata（team_id/task_id/failure_policy）：`backend/pkg/corex/flow/schemas/plan.go`, `backend/internal/server/agent/manager_plan.go`
- [X] T100 [P] [Shared] 新增 A2A 数据模型与迁移：`AgentTeam/AgentTeamMember/AgentHandoffTask/AgentSharedContextRef`：`backend/pkg/corex/db/persistence/model/agent/*`, `backend/pkg/corex/db/database/migration.go`
- [X] T101 [Shared] 实现 Team 管理服务（创建团队、成员绑定、启停、策略更新）：`backend/internal/service/agent/team_service.go`, `backend/pkg/corex/db/persistence/repository/agent/*`
- [X] T102 [P] [US3] 实现 A2A 分发执行器（主 Agent -> 子 Agent 调用、结果回传、超时控制）：`backend/internal/server/agent/runtime/engine.go`, `backend/internal/server/agent/manager_execute.go`
- [X] T103 [P] [US4] 实现上下文引用隔离与授权校验（context_ref allowlist）：`backend/internal/service/agent/context_ref_service.go`, `backend/internal/server/agent/runtime/*`
- [X] T104 [US4] 扩展审计与追踪字段（team/task/handoff 维度）：`backend/internal/service/skills/audit_trace_service.go`, `backend/internal/transport/http/admin/skills/audit_handler.go`
- [X] T105 [P] [US3] 集成测试：最小 A2A 并行用例（1 主 2 子）端到端通过：`backend/tests/integration/skills/skill_agent_a2a_basic_integration_test.go`
- [X] T106 [P] [US3] 集成测试：子 Agent 失败策略 `continue` 返回部分成功：`backend/tests/integration/skills/skill_agent_a2a_partial_failure_integration_test.go`
- [X] T107 [P] [US4] 集成测试：子 Agent 越权访问上下文被阻断并记录审计：`backend/tests/integration/skills/skill_agent_a2a_context_authz_integration_test.go`
- [X] T108 [US1] Web Admin 增加 A2A 团队配置页（主 Agent、子 Agent、失败策略）：`web-admin/app/pages/settings/ai/agent-teams.vue`, `web-admin/app/composables/api/services/agentTeamService.ts`
- [X] T109 [Shared] 文档回写与 runbook：A2A 调试步骤、回滚策略、指标口径：`specs/024-ai-engineering-skills/*.md`, `docs/guides/agent/skills/*`

---

## Phase 15: A2A 团队体验收敛（可见性、可操作性、验收一致性）

- [X] T110 [US1] 团队管理页信息层级重构：默认展示 Agent 名称/Key，ID 下沉为次级信息，修正成员表格与弹窗排版：`web-admin/app/pages/settings/ai/agent-teams.vue`
- [X] T111 [US1] 团队任务入口去硬编码：统一从路由参数与团队选择器驱动 `team_id`，并在无有效 team 时给出可操作提示：`web-admin/app/components/agent/AgentWorkspace.vue`, `web-admin/app/pages/agent/team-tasks.vue`
- [X] T112 [US1] 角色配置体验增强：团队页面提供 TL 选择与固定子 Agent Role 选择，子 Agent role 为 `retriever/executor/reviewer`：`web-admin/app/pages/settings/ai/agent-teams.vue`, `web-admin/i18n/locales/zh.json`, `web-admin/i18n/locales/en.json`
- [X] T113 [US3] 协作过程展示强化：执行过程卡片补充节点分组与状态可读性，减少“只看到状态看不懂语义”的情况：`web-admin/app/components/agent/MessageItem.vue`
- [X] T114 [US4] 增加 A2A 审计查询前端能力（按 team_id/handoff_task_id 过滤）并与会话页面建立跳转：`web-admin/app/composables/api/services/skillsService.ts`, `web-admin/app/pages/settings/ai/skills.vue`, `web-admin/app/components/settings/ai/skills/*`
- [X] T115 [US4] 后端补充 A2A trace 查询契约回归测试（team/handoff 维度筛选与租户隔离）：`backend/tests/integration/skills/skill_agent_a2a_trace_filter_integration_test.go`
- [X] T116 [US3] 前端 E2E：覆盖“1 主 2 子并行 + 部分失败 continue”场景，断言页面出现 Intent/Plan/Node 与最终汇总：`web-admin/tests/e2e/agent-team-collab.spec.ts`
- [X] T117 [US1] 文档对齐：将团队协作验收剧本接入 024 快速验收主线，补齐“页面可见 vs 审计可查”步骤：`specs/024-ai-engineering-skills/quickstart.md`, `docs/guides/agent/multi_agent/09_a2a_team_collab_progressive.md`
- [X] T118 [Shared] 回归与发布门禁：执行 `go test ./internal/transport/http/admin/agent ./internal/service/agent` 与前端 lint/E2E 基线，记录证据：`specs/024-ai-engineering-skills/quickstart.md`

---

## Phase 16: PowerX Agent Skill Bridge 与插件 Framework 对齐

- [X] T119 [Shared] 文档对齐：新增 Agent Skill Bridge 机制总说明并挂接 runtime/plugin/API/spec：`docs/plan/ai_engineering/agent/agent_skill_bridge.md`, `docs/plan/ai_engineering/skills/*.md`, `specs/024-ai-engineering-skills/*.md`
- [X] T120 [P] [US6] 定义插件 Skill Runtime 标准类型：`powerx-plugin/framework/skills`（`PluginSkillManifest/PluginSkillInvocation/PluginSkillInvocationContext/PluginSkillResult/PluginSkillError`）
- [X] T121 [P] [US6] 定义插件 Framework Client 标准接口：`powerx-plugin/framework/client`（STS、Agent Invoke、Agent SSE、Agent WS、Capability Invoke）
- [X] T122 [US6] 实现插件 Skill 发现路由封装：`GET /api/v1/plugin/skills`, `GET /api/v1/plugin/skills/:skill_id/schema`，并提供 manifest 校验器：`powerx-plugin/framework/skills`
- [X] T123 [US6] 实现插件 Capability Handler 路由封装：PowerX Capability Invocation，按 `skill_id` 分发到插件 capability handler：`powerx-plugin/framework/skills`
- [X] T124 [US6] 实现插件 capability handler 上下文强校验：缺少 `tenant_uuid/user_uuid/agent_id/session_id/skill_id/trace_id` 必须 fail-fast：`powerx-plugin/framework/skills`
- [X] T125 [US6] 在 PowerX 插件安装/启用流程接入 Skill 发现导入：调用插件 `GET /api/v1/plugin/skills`，导入为 `source=plugin` 草稿 Skill：`backend/internal/infra/plugin/manager/*`, `backend/internal/service/skills/import_service.go`
- [X] T126 [US6] 在 Agent Skill 执行链路接入插件 capability handler 调用：`node.kind=skill` 且 `source=plugin` 时调用 PowerX Capability Invocation：`backend/internal/server/agent/manager_execute.go`, `backend/internal/service/skills/adapter_service.go`
- [X] T127 [US6] 补齐插件调用 STS/delegated context 注入：禁止静态旧 token，按 `007-integration-gateway-and-mcp` delegated contract 获取 bearer：`backend/internal/infra/plugin/manager/*`, `powerx-plugin/framework/client`
- [X] T128 [P] [US6] 新增插件 Skill Invocation Trace 模型与审计字段：`backend/pkg/corex/db/persistence/model/skills/*`, `backend/pkg/corex/db/persistence/repository/skills/*`, `backend/internal/service/skills/audit_trace_service.go`
- [X] T129 [P] [US6] 扩展错误码映射：`skill.plugin_not_installed`, `skill.plugin_executor_unavailable`, `skill.plugin_context_missing`, `skill.plugin_capability_mismatch`：`backend/internal/service/skills/response_mapper.go`
- [X] T130 [US6] 插件调试 Chat 示例接入 Framework Client：通过 PowerX Agent Session/Stream API 调试插件 Skill，不直连插件业务 API：`powerx-plugin/connectors/*`, `web-admin/app/pages/plugins/*`
- [X] T131 [P] [US6] 集成测试：插件 Skill 发现导入为草稿，非法 manifest 被拒绝：`backend/tests/integration/skills/skill_plugin_discovery_import_integration_test.go`
- [X] T132 [P] [US6] 集成测试：Agent 命中插件 Skill 后调用插件 capability handler，并校验上下文完整：`backend/tests/integration/skills/skill_plugin_bridge_invoke_integration_test.go`
- [X] T133 [P] [US6] 集成测试：缺少上下文、capability 不匹配、插件未安装时 fail-fast 并写审计：`backend/tests/integration/skills/skill_plugin_bridge_failfast_integration_test.go`
- [X] T134 [P] [US6] E2E 验证：插件调试 Chat 与 Web Agent Chat 走相同 Agent Runtime 事件链路：`web-admin/tests/e2e/plugin-agent-skill-bridge.spec.ts`
- [X] T135 [Shared] Quickstart 回写：补充 MediaX `mediax.video_rebuilder.cn` 样例、插件调试 Chat、SSE/WS 验收和审计查询步骤：`specs/024-ai-engineering-skills/quickstart.md`

---

## Phase 17: Agent Run Trace & Report（Root 调试与智能对话报告）

- [X] T136 [Shared] 文档对齐：新增 Agent Run Trace & Report 机制说明，并挂接 runtime/spec/contracts/tasks：`docs/plan/ai_engineering/agent/agent_run_trace_report.md`, `docs/plan/ai_engineering/skills/runtime_architecture.md`, `specs/024-ai-engineering-skills/*.md`
- [X] T137 [P] [US7] 定义 Agent Trace DTO 与 Logger 接口：`backend/internal/service/agent_trace/types.go`, `backend/internal/service/agent_trace/logger.go`
- [X] T138 [P] [US7] 实现 Local Agent Trace Sink：按 `backend/logs/agents/{tenant_uuid}/{session_id}/{message_id}` 写入 `run.json/timeline.jsonl/nodes/*.json`：`backend/internal/service/agent_trace/local_sink.go`
- [X] T139 [P] [US7] 实现 Loki Agent Trace Sink 与 label 规范：`backend/internal/service/agent_trace/loki_sink.go`, `backend/internal/service/agent_trace/config.go`
- [X] T140 [US7] 实现 Composite Sink 与 fail-fast context 校验：缺少 `tenant_uuid/session_id/message_id/run_id/trace_id` 必须返回稳定错误：`backend/internal/service/agent_trace/logger.go`
- [X] T141 [US7] Agent Runtime 接入 StartRun/CompleteRun：`backend/internal/server/agent/manager.go`, `backend/internal/server/agent/runtime/engine.go`
- [X] T142 [US7] Agent Runtime 关键节点接入 StartNode/EndNode/FailNode：覆盖 `receive_message/session_restore/permission_check/context_load/intent_recognition/planner/skill_invoke/tool_invoke/llm_call/final_response/history_persist`：`backend/internal/server/agent/*`
- [X] T143 [US7] Agent Skill Bridge 与 A2A 节点补齐 trace 关联字段：`trace_id/run_id/plan_id/node_id/skill_id/plugin_id/capability_id/team_id/handoff_task_id`：`backend/internal/server/agent/manager_execute.go`, `backend/internal/service/skills/*`
- [X] T144 [P] [US7] 实现 Agent Run Report Builder（`report.md/report.json`）：`backend/internal/service/agent_trace/report_builder.go`
- [X] T145 [US7] 实现 root-only Agent Trace HTTP API：`GET /api/v1/admin/agent-traces/messages/:message_id`, `/timeline`, `/report`, `/sessions/:session_id/report`：`backend/internal/transport/http/admin/agenttrace/*`
- [X] T146 [US7] Web Admin 新增 root-only Agent Trace 页面：指标卡片、Message 列表、节点链路、节点详情、下载按钮：`web-admin/app/pages/agent/traces/`, `web-admin/app/components/agent/trace/*`
- [X] T147 [P] [US7] 前端 API service 与类型定义：`web-admin/app/composables/api/services/agentTraceService.ts`, `web-admin/app/composables/api/types/agentTrace.ts`
- [X] T148 [P] [US7] 后端单元测试：Local Sink 目录与文件格式、Logger fail-fast、Report Builder 输出：`backend/internal/service/agent_trace/*_test.go`
- [X] T149 [P] [US7] 后端集成测试：触发 Agent Stream 后可按 `message_id` 查询 timeline 与下载报告：`backend/tests/integration/skills/agent_run_trace_report_integration_test.go`
- [X] T150 [P] [US7] 权限测试：非 root 查询/下载 Agent Trace 返回 `AGENT_TRACE_ROOT_REQUIRED`：`backend/tests/contract/http/agent_trace/root_only_contract_test.go`
- [X] T151 [P] [US7] E2E：root 页面查看 Message Trace、节点详情并下载报告：`web-admin/tests/e2e/agent-run-trace-report.spec.ts`
- [X] T152 [Shared] Quickstart 回写：记录本地 `backend/logs/agents` 验收、Loki 查询样例、报告下载样例与回滚策略：`specs/024-ai-engineering-skills/quickstart.md`

---

## Phase 18: Runtime Intent 与节点级模型策略

- [X] T153 [Shared] 文档对齐：补齐 Runtime Intent / Control Command、自然语言意图识别边界、节点级模型选择策略：`docs/plan/ai_engineering/skills/runtime_architecture.md`, `docs/plan/ai_engineering/skills/api_contracts.md`, `specs/024-ai-engineering-skills/spec.md`
- [X] T154 [Shared] OpenAPI 对齐：Agent invoke/stream 增加结构化 `intent` 与 `model_policy` 契约，明确 `agent.bound_capabilities` 可绕过 LLM/Planner：`specs/024-ai-engineering-skills/contracts/http-openapi.yaml`
- [X] T155 [Shared] 实现 Runtime Intent Router：仅接受结构化 intent，禁止自然语言关键词穷举触发控制面查询：`backend/internal/server/agent/runtime/intent_router.go`, `backend/internal/transport/http/admin/agent/chat_handler.go`
- [X] T156 [Shared] 实现节点级模型策略骨架：默认继承 Agent 默认模型，预留 `runtime_intent/intent_classifier/planner/skill_param_extractor/final_response/reviewer` 节点选择结果：`backend/internal/server/agent/runtime/model_policy.go`
- [X] T157 [Shared] Planner 接入节点模型选择预留点：Planner LLM 调用读取 `planner` 节点 provider/model，默认不改变现有模型行为：`backend/internal/server/agent/manager_tool_calling.go`
- [X] T158 [P] [US4] 观测对齐：SSE meta/final metadata 输出 `runtime_intent`、`model_policy`、`model_selection`、`llm_bypassed`、`planner_bypassed`：`backend/internal/transport/http/admin/agent/chat_handler.go`

---

## Phase 19: 声明式 A2A 团队示例

- [X] T159 [Shared] 文档对齐：定义由 Team 配置、已发布 Skill Revision 和通用 Runtime 组成的 A2A 团队边界，业务场景不进入 Core 路由：`docs/guides/agent/runtime/declarative-skill-runtime.md`, `specs/024-ai-engineering-skills/*.md`
- [X] T160 [Shared] 实现声明式 A2A demo seed：创建营销活动复盘团队、成员绑定、对象存储包与营销 Skill Revision；不以业务 key 选择 Core executor：`backend/cmd/database/seed/seed_native_marketing_agents.go`, `backend/cmd/database/seed/seed.go`
- [X] T161 [P] [US5] Seed 回归测试：重复 seed 三次后 Agent、Skill、Binding、Team、TeamMember 数量稳定，Skill 均为 latest published：`backend/tests/integration/skills/skill_agent_a2a_release_readiness_mvp_test.go`
- [X] T162 [US5] Core-only A2A MVP 执行测试：读取 seed 数据，显式构造 3 个 `agent_handoff` 节点和 1 个汇总节点，注入 deterministic handoff invoker，验证最终报告包含风险摘要、发布流程、回滚步骤、通知计划：`backend/tests/integration/skills/skill_agent_a2a_release_readiness_mvp_test.go`
- [X] T163 [P] [US5] A2A 部分失败测试：`failure_policy=continue` 时单个子 Agent 失败，主 Agent 返回部分成功并在 trace/report 中标注失败子任务：`backend/tests/integration/skills/skill_agent_a2a_release_readiness_mvp_test.go`
- [X] T164 [P] [US5] A2A 上下文隔离测试：子 Agent 只收到主 Agent 显式下发的 release metadata/context_refs/上游摘要，不能默认继承完整 session 或未授权候选：`backend/tests/integration/skills/skill_agent_a2a_release_readiness_mvp_test.go`
- [X] T165 [US7] Agent Trace 对齐：`agent_handoff` 节点写入 `team_uuid/team_key/parent_agent_uuid/child_agent_uuid/handoff_task_id/failure_policy/child_run_id`，Message 报告展示三个子 Agent 输入输出摘要：`backend/internal/server/agent/manager_execute.go`
- [X] T166 [Shared] Quickstart 回写：记录 seed 命令、SQL 校验、Core-only 测试命令和 Agent Trace 验收证据：`specs/024-ai-engineering-skills/quickstart.md`

---

## Phase 20: A2A Fixed Team Role Enum

- [X] T167 [Shared] 明确 Team Role 为平台固定协作枚举，集中维护 `planner/retriever/executor/reviewer`，不建立数据库字典表：`backend/pkg/corex/db/persistence/model/agent/a2a_gorm.go`
- [X] T168 [US5] Team Service 写入成员时基于集中枚举校验子 Agent role，拒绝 `planner` 或未知 role：`backend/internal/service/agent/team_service.go`
- [X] T169 [US5] Team 管理页面使用固定子 Agent role 选项 `retriever/executor/reviewer`，不调用角色目录接口：`web-admin/app/composables/api/services/agentTeamService.ts`, `web-admin/app/pages/settings/ai/agent-teams.vue`
- [X] T170 [P] [US5] A2A release readiness 文档和测试移除 role catalog 依赖，保留 TeamMember 固定 role 验收：`backend/tests/integration/skills/skill_agent_a2a_release_readiness_mvp_test.go`, `docs/plan/ai_engineering/agent/multi_agent_a2a.md`, `specs/024-ai-engineering-skills/quickstart.md`

---

## Phase 21: Agent Response Planning

- [X] T171 [Shared] 文档对齐：补齐 Agent ResponsePlanner / Context Builder / Final Response 分层设计、上下文存储驱动、SSE event、message meta 和回归步骤：`docs/plan/ai_engineering/agent/agent_response_planning.md`, `docs/plan/ai_engineering/skills/runtime_architecture.md`, `docs/plan/ai_engineering/skills/api_contracts.md`, `specs/024-ai-engineering-skills/*.md`
- [X] T172 [Shared] 定义 ResponseMode / ResponsePlan / AssistantMessageMeta 类型与 schema 校验：`backend/internal/server/agent/runtime/response_plan.go`
- [X] T173 [Shared] 实现 ResponsePlanner 骨架：支持结构化 JSON 输出、schema 校验、非法输出稳定错误 `agent.response_plan_invalid`，首版模型选择继承 Agent 默认模型：`backend/internal/server/agent/runtime/response_planner.go`
- [X] T174 [Shared] 将节点级模型策略扩展到 `response_planner/context_builder/error_explain`，Trace/SSE metadata 输出节点模型选择结果：`backend/internal/server/agent/runtime/model_policy.go`
- [X] T175 [US3] 改造 Context Builder 按 `response_mode` 注入上下文，`capability_intro/capability_howto` 只能读取当前 Agent 绑定能力，禁止全局候选池进入用户可见上下文：`backend/internal/server/agent/runtime/context_builder.go`
- [X] T176 [US3] 实现 Final Response mode-specific prompt 模板：覆盖 `capability_intro/capability_howto/skill_execution/clarify_params/normal_chat/error_explain`：`backend/internal/server/agent/runtime/final_response_prompt.go`
- [X] T177 [US3] 持久化 assistant message meta：写入 `response_mode/capability_ids/response_plan_id/used_context_layers/tool_calls/final_response_model/model_selection`，并提供最近 capability intro 查询：`backend/internal/server/agent/runtime/sink_history.go`, `backend/internal/service/agent/chat_history_service.go`
- [X] T178 [US3] Agent Stream 输出 `response_plan` debug event，并确保插件 Chat/Web Chat/SSE 调试面板可接收同一事件语义：`backend/internal/transport/http/admin/agent/chat_handler.go`
- [X] T179 [US7] Agent Trace 增加 `response_planner/context_builder/final_response/history_persist` 节点快照字段：response mode、context layers、target capability ids、model selection、error summary：`backend/internal/service/agent_trace/*`, `backend/internal/server/agent/*`
- [X] T180 [P] [US3] 单元测试：ResponsePlan schema、mode 选择、非法 JSON、missing fields、repeat intro meta 去重：`backend/internal/server/agent/runtime/*_test.go`
- [X] T181 [P] [US3] 集成测试：只绑定单个 Skill 的 Agent 询问“你能做什么”时，最终回答与 context package 只包含当前绑定能力，不包含全局 system/public 候选：`backend/tests/integration/skills/skill_agent_response_planning_test.go`
- [X] T182 [P] [US3] 集成测试：`capability_howto/clarify_params/skill_execution/error_explain` 四种模式可通过 Trace 和 message meta 验证：`backend/tests/integration/skills/skill_agent_response_planning_test.go`
- [X] T183 [US7] Web Admin Agent Trace 页面展示 response plan、context layers、message meta 摘要，并支持从 Chat 消息跳转到对应 Message Trace：`web-admin/app/pages/agent/traces/`, `web-admin/app/components/agent/trace/*`

---

## Phase 22: Agent Run State Protocol（多任务/多智能体执行状态 UI 协议）

- [X] T184 [Shared] 文档对齐：新增 Agent Run State Protocol 设计并挂接 Runtime、Response Planning、Skill 标准、024 spec/plan/tasks：`docs/plan/ai_engineering/agent/agent_run_state_protocol.md`, `docs/plan/ai_engineering/skills/*.md`, `specs/024-ai-engineering-skills/*.md`
- [X] T185 [Shared] 定义 `AgentRunState/AgentTaskState/AgentRunEvent` DTO 与 schema 校验，覆盖 `agent_run.*` 事件和 `pending|awaiting_params|running|completed|failed|skipped` 状态：`backend/internal/server/agent/runtime/*`, `backend/pkg/dto/*`
- [X] T186 [Shared] Runtime SSE/WS 输出 `agent_run.started/response_plan/intent_detected/plan_created/task_status/task_started/awaiting_params/task_completed/task_failed/final/ended` 标准事件：`backend/internal/server/agent/runtime/engine.go`, `backend/internal/transport/http/admin/agent/chat_handler.go`
- [X] T187 [US3] 实现 Pending Task 状态存储与跨轮 slot merge，按 Skill manifest `action_required_args/slot_mapping/pending_task_policy` 校验缺参：`backend/internal/server/agent/runtime/*`, `backend/internal/service/agent/*`
- [X] T188 [US7] Agent Trace/Report 保存 run state snapshot，并支持按 `session_id/message_id/task_id/node_id` 精确定位：`backend/internal/service/agent_trace/*`, `backend/internal/transport/http/admin/agenttrace/*`
- [X] T189 [US3] Web Admin Agent Chat、Team Task 与 Trace 页面渲染统一 Run State 面板：`web-admin/app/components/agent/*`, `web-admin/app/pages/agent/traces/`, `web-admin/app/pages/agent/team-tasks*`
- [X] T190 [US6] 与 PowerXPlugin Framework 对齐 AgentRunState typed events/reducer，确保插件调试 Chat 与 PowerX Web Chat 消费同一状态协议：`PowerXPlugin/framework/backend/go/runtime/powerx/agent/*`, `PowerXPlugin/skeleton/web-admin/*`
- [X] T191 [P] [US3] 单元测试：缺参任务进入 `awaiting_params`、补参后进入 `running/completed`、无真实 result 时禁止 success 文案：`backend/internal/server/agent/runtime/*_test.go`
- [X] T192 [P] [US5] 集成测试：Core-only A2A 多 Agent 任务映射为 run state task 列表，失败子任务可跳转 trace：`backend/tests/integration/skills/*agent_run_state*_test.go`
- [X] T193 [Shared] 将 Agent Run State Protocol 收敛为唯一对外运行状态合同，禁止 UI 消费旧 `intent/plan/node_start/node_end/final/end` 作为状态来源：`docs/plan/ai_engineering/agent/agent_run_state_protocol.md`, `backend/internal/server/agent/runtime/run_state_events.go`
- [X] T194 [Shared] 扩展 Run Summary / Task Graph 字段：`total_tasks/current_stage/depends_on/stage/parallel_group/parent_task_id/failure_policy`，覆盖串行、并行、多 Agent handoff：`backend/pkg/dto/stream_events.go`, `backend/internal/service/agent_trace/types.go`
- [X] T195 [US7] Trace snapshot 保存 `summary` 与计划阶段任务，页面刷新后仍能恢复总任务状态和任务拓扑：`backend/internal/service/agent_trace/local_sink.go`
- [X] T196 [US6] PowerXPlugin 调试页展示 Run 总览、阶段分组、并行/依赖信息，使用 `agent_run.plan_created` 预置 pending 任务并由后续 task 事件更新：`PowerXPlugin/skeleton/web-admin/nuxt/app/pages/_p/com.powerx.plugins.base/admin/agent-skill-bridge/index.vue`

---

## Phase 23: Skill / Tool / Runtime 分层与计算证据（FR-079～FR-086）

架构约束已确认；V4 及显式新 Revision 的 V5 内置链、受控历史和失败节点已落地，外部工具接线和真实验收仍有缺口，不将现有 V3 算术校验或单个模块通过视为以下实现的完成证据。按下列顺序交付，完整定义见 [分层开发规范](../../docs/guides/develop/agent-skill-tool-boundaries.md)。

- [X] T197 [Shared] 补充分层职责、工具扩展、依赖缺失、结果证据及实现状态规范，挂接开发指南、Skill 标准、Runtime、spec/plan/tasks。
- [X] T198 [Shared] 核查现有工具/Capability/executor 的真实能力与接入边界，列出可复用和待实现项；清查按 Agent/Team/Skill 标识分派业务代码的违规点。2026-10-13 源码及本地验证清单见 [tool-runtime-audit.md](./tool-runtime-audit.md)，整改与真实工具验收仍按 T199～T205 推进。
- [X] T199 [Shared] 定义版本化工具依赖及结果证据契约与失败用例；包含 UUID 引用、固定版本、权限、来源定位、报告值/计算值/冲突，确定正式 Schema 版本和旧数据迁移说明。2026-10-14 合同、Schema、结构/语义用例与验证入口见 [tool-evidence-contract.md](contracts/tool-evidence-contract.md)；生产实现仍按 T200/T202/T203 交付。
- [X] T200 [Shared] 实现发布、可运行绑定和执行前依赖检查；验证缺工具、版本不符、未授权、不支持 executor 均显式阻断，Draft 可保存且不可运行。2026-10-14 治理态 Definition 的生产接线、真实仓储/授权回归与未开放端口见 [dependency-preflight-implementation.md](dependency-preflight-implementation.md)；V2 pinning/回执/V5 及旧 transport 迁移仍属后续任务。
- [X] T201 [Shared] 复用或实现受限通用计算工具，支持明确精度/单位/舍入、资源限制与真实执行记录；禁止任意 eval 和模型填值冒充计算结果。
- [X] T202 [Shared] 实现操作数来源、租户权限、输入可信状态及工具执行结果核验；拒绝伪造引用，不把百分比改写为虚构客户人数。2026-10-14 可信基础层、typed 计算/ledger、本地回归及生产未开放端口见 [source-tool-evidence-implementation.md](source-tool-evidence-implementation.md)；V5 Runtime/受控历史落点仍归 T203，正式插件和端到端验收归 T204/T205。
- [X] T203 [Shared] 对齐 Runtime、响应 Schema/DTO、平台 locale 渲染、历史和 Trace；将业务缺参、冲突与系统执行失败区分，最终校验错误必须有失败节点。2026-10-14 V5 内置链、受控归档、失败码/阶段及本地验证见 [runtime-v5-implementation.md](runtime-v5-implementation.md)；迁移代码已交付但未执行，真实插件和浏览器验收仍归 T204/T205。
- [X] T204 [US3] 更新固有示例的 Skill Revision/依赖与公式口径；用客户自建非营销 Skill 接入插件工具，验证无需新增 Core 业务分支。2026-10-15 新 Revision/事务发布保护、本机 base.local 源码的真实隔离进程验证、旧入口升级拒绝及部署边界见 [plugin-tool-example-implementation.md](plugin-tool-example-implementation.md)；当前安装环境未操作，T205 继续业务/浏览器验收。
- [X] T205 [Shared] 运行变化数值、同口径/跨口径、百分比无计数、除零、缺依赖、伪造来源、工具超时和刷新回读测试，并记录真实工具调用、版本和报告证据。2026-10-15 本地真实模型/插件矩阵、原件及前端回归通过；本机 PostgreSQL 集中迁移、旧数据/Revision 保留和 V5 幂等发布完成。修复通用原文传递、任务结果原始字节摘要及 Planner 协议校验/参数约束；真实聊天得到 1.35/0.85，替换材料得到 3/0.5，实时展示、刷新后选择历史会话、Trace 200 及原件核验通过。测试 Agent/会话已删除，临时 Core/Chromium 及子进程退出、端口释放。日常 JWT 配置未改，仍须另行修复公开默认值；远程未执行，迁移与专用示例发布步骤见 [evidence-acceptance.md](evidence-acceptance.md)。

2026-09-08 实施检查点：V4 类型/导出 Schema、受限计算、内置依赖预检、来源词面校验、同次执行 ledger、原文/计算/冲突的 locale 渲染与定向测试已落地；`make seed` 成功。T199/T200/T202/T203/T204/T205 仍有外部工具生产接线或真实业务验收缺项，不因代码入口存在而勾选完成。详细状态见 `docs/guides/develop/agent-response-evidence-v4.md`。

同日补充：已落地 Skill calculation_policy 与 unit_tokens、平台原文 token 取证、模型字段映射、声明式公式执行和无数值说明投影。已发布营销汇总 Skill 经真实 Ollama 的原始数据与替换数据两组测试通过，验证结果分别为 1.35/0.85 和 2/0.5，原文冲突保持独立；不代表完整团队、历史 UI 或外部插件接线已验收。

2026-10-13 T198 审计：确认通用 Manifest dispatcher、内置计算与同次执行 ledger 可复用；发现 Runtime 的 `marketing.review_summarize` 业务分派、外部工具 checker 未生产装配、Workflow unavailable、旧 transport 未注入 executor，以及旧插件桥接集成夹具无法编译。相关 services/evidence/bootstrap 本地测试和 vet 通过，Skills 集成包仍构建失败。具体缺口、源码与后续归属见上述审计清单；不因此勾选 T199/T200/T202～T205。

2026-10-14 T199 完成：冻结 tools/v2、回执 v1、typed 计算 request/result v1（目标 evaluate@2.0.0）与响应 V5，明确现有 V4/旧工具合同不变、UUID 快照来源、精确版本/Schema/实现/权限、失败节点、旧 Registry/transport 及历史迁移。离线 Schema 自检和 62 个结构正反用例通过；41 个语义用例仅检查输入结构与声明完整性，仍待生产链执行。Markdown 链接、Schema 本地引用及 Python 语法校验通过。本轮无后端运行代码、数据库或服务变更，未修复 T198 的集成包编译问题。T201 的已有算术实现可复用，新 typed adapter 仍归 T202；下一任务为 T200 三阶段依赖检查的生产接线。

2026-10-14 T200 完成：DependencyService 已进入 Definition 发布、实际 Agent 绑定和 Manifest 执行，生产 factory 读取目录/同租户合同/最新 registration 并重新授权；发布提交核对被检查 Revision，阻断并发变更。缺依赖、版本/Schema 漂移、未授权、禁用协议/adapter、不可用 executor 均失败关闭；Draft 可保留，V4 内置计算保持兼容。相关 skills/agent/agent_authz/bootstrap/utils/evidence/seed 测试与静态检查通过，Core 构建通过。串联用例使用真实本地仓储和授权，pinning 与工具明确为替身；生产未装配 V2 pinning、typed 计算或 V5，不能声称真实插件调用完成。旧 Skills 集成包复核仍因两个已删除符号构建失败；无数据库迁移、seed、实际 grant 或用户服务变更。详情见实现记录；T201 已完成，下一任务为 T202。

2026-10-14 T202 完成可信基础层：新 V2 DTO/校验与发布预检共用，run input UUID/冻结快照、typed 对象授权端口、输入状态、来源词面及完整性核验、typed 计算和实际字节回执已实现；跨 run/主体/租户、伪造来源和回执、百分比造人数、错误公式/单位/口径及调用中漂移/撤权均有本地回归。生产仅开放真实内置实现摘要的预检，V4 使用输入隔离；V5、正式外部 adapter、service_actor 和业务对象 resolver 仍未启用，不把本地 HTTP/reader 替身当安装验收。快照目前为运行私有内存，受控历史存储、最终 DTO/locale/Trace 消费由 T203 接入。下一任务为 T203。

2026-10-14 T203 完成：新链直接从固定 Revision 编译策略 v3 的 scope/结果单位，经 typed 实际计算、来源/结果核验及同次 ledger 封存 V5。平台 locale、冻结 Revision 标签、实时和授权历史回读一致；归档按原用户/租户控制，清理/篡改/无权时明确不可用，不重算或导入历史。新增证据模型已进入集中 migration/升级清单，payload 使用 BYTEA 保存精确原件，未执行实际迁移。修正内置实现摘要为实际嵌入工具源包和 Go 版本，跨入口二进制回归通过；移除营销 Skill ID 任务特例。业务缺参与冲突为 needs_action，工具/最终校验/存储错误为 failed；实际 Trace 失败节点、持久化 Worker task_failed、实时和消息保留同一 code/stage。相关 Go/race/vet、Core 与 Nuxt 构建、前端 21 项测试通过；62 个结构用例与 22 个实际 Go DTO 符合冻结 Schema。没有 seed、实际授权或用户服务操作，现有固有 Revision 未升级，正式外部 adapter 和 service_actor 继续拒绝。下一任务为 T204。

---

## Phase 24: 持久化调度与共享容量（未实施）

`T186-T196` 仅覆盖当前 UI 状态协议和快照，不代表跨实例持久化调度已完成。目标需求、实施任务和验收证据见 [`031/tasks.md`](../031-agent-runtime-durable-scheduling/tasks.md)；目前仅完成调用链清点 `T001`，`T002-T012` 仍未完成。

## Dependencies & Execution Order

### Phase Dependencies

- Phase 1 无依赖，可立即开始。
- Phase 2 依赖 Phase 1，且阻塞全部用户故事。
- Phase 3-6 均依赖 Phase 2 完成。
- Phase 7 依赖至少一个用户故事完成，最终收敛前需全部故事完成。
- Phase 15 依赖 Phase 14，作为 A2A 体验与验收收口阶段，发布前必须完成。
- Phase 16 依赖 Phase 8-11 的 Agent Skill 执行链路与 Phase 5 的 Skill invoke 基线；同时依赖 `007-integration-gateway-and-mcp` 的 STS/delegated gateway 契约和 `009-install-plugin-pxp` 的插件生命周期钩子。
- Phase 17 依赖 Phase 8 的 Agent Runtime 闭环、Phase 12 的 Context 观测字段、Phase 14 的 A2A trace 字段与 Phase 16 的插件 Skill Bridge trace 字段；首版可先交付 Local Sink + Root Report，Loki Sink 可作为生产增强。
- Phase 18 依赖 Phase 8 的 Agent Stream 主入口、Phase 13 的 Planner 优化上下文与 Phase 17 的 trace metadata；首版模型策略只提供默认继承与节点级预留点。
- Phase 19 依赖 Phase 14 的 A2A 数据模型与执行器、Phase 17 的 Agent Trace 报告、Phase 18 的模型策略 metadata；Phase 19 是 PowerX Core-only 验收线，不依赖 Phase 16 的插件桥接。
- Phase 22 依赖 Phase 17 的 Agent Trace、Phase 19 的 A2A task 字段与 Phase 21 的 Response Planning；它是 UI/Runtime 共享状态协议，不改变插件业务事实源边界。

### User Story Dependencies

- US1 是 MVP，建议优先完成并先验收。
- US2 依赖 US1 的 registry 与审批能力。
- US3 依赖 US1 的发布/绑定结果与 US2 的导入资产。
- US4 贯穿全局，但可在 US1 完成后并行推进。
- US6 依赖 US1/US2 的 Skill Registry 与导入治理能力，依赖 US3 的 Agent/Skill 执行链路。
- US7 依赖 Agent 主入口与 Runtime 节点存在稳定 `session_id/message_id/trace_id`，并与 Skill/Tooling/A2A/Plugin Bridge 事件字段对齐。

### Within Each Story

- 先写并运行失败测试（契约/集成），再实现功能。
- 模型/仓储在前，服务在中，传输层与前端在后。
- 同一文件任务顺序执行，不标记 `[P]`。

---

## Parallel Execution Examples

### Phase 2 可并行

```bash
Task: "定义 SkillCapabilityBinding 与 SkillLifecycleAudit 模型（T006）"
Task: "定义 SkillExecutionTrace 模型（T007）"
Task: "实现 skill_registry_repository（T009）"
Task: "实现 skill_trace_repository（T010）"
```

### US1 测试可并行

```bash
Task: "HTTP 合同契约测试 admin 路由全集（T015）"
Task: "gRPC 合同契约测试 SkillAdminService（T016）"
Task: "生命周期与 latest 指针集成测试（T017）"
```

### US3 双路径测试可并行

```bash
Task: "直接调用路径集成测试（T032）"
Task: "统一入口路径集成测试（T033）"
Task: "默认版本解析集成测试（T034）"
```

---

## Implementation Strategy

### MVP First

1. 完成 Phase 1-2。
2. 完成 US1（Phase 3）并独立验收。
3. 若需快速交付，先发布 US1 管理闭环。

### Incremental Delivery

1. US1（管理闭环）  
2. US2（受控导入）  
3. US3（双路径调用一致）  
4. US4（审计与隔离）  
5. Phase 7 收敛

### Notes

- 每完成一个 Phase 或一个 US，建议单独提交并记录验证证据。
- 若合同变更，优先更新 `contracts/` 并同步契约测试再改实现。

2026-10-15 T204 完成：固有示例代码声明 V5/tools-v2/策略-v3，预检与事务保证升级失败不破坏旧发布。新增正式 plugin-tool-contract/v1、入口结构化来源快照与固定原生 HTTP/admin_user 工具装配，Core 不按客户 Skill/业务工具分派；base.local 领域计算由插件负责。两种自建 Skill、三种 HTTP base 共六次实际进程调用和 V5 归档回读通过；伪造输入/撤权零调用，停进程后授权历史仍可读。旧 Registry HTTP/gRPC 明确要求升级，真实 SyncWorker/manifest 导入通过。相关单测/race/vet、完整 Core/插件构建、能力/升级清单和冻结 Schema 检查通过。Skills 集成包全量仍有旧匹配/发现/Agent fixture 失败，已记录；本次没有操作用户数据库、现有 Revision/grant 或服务。下一任务为 T205。

2026-10-15 T205 本地验收：真实 Ollama 两组材料六次请求与四次实际 typed calculator 调用通过；原始结果 1.35/0.85，替换后 3/0.5，均经新 Service 原件回读。真实 native 插件三种 base/两种 Skill/三组数值共十八次成功调用，另验证一次真实 HTTP 超时、缺依赖/adapter 停用/版本漂移/来源伪造/撤权拒绝；原件交给前端 25 项刷新数据链测试，相关前端合计 46 项通过。修复 tokenizer 与 typed 来源核验对中文单位后缀的边界不一致，百分号/复合时长/ASCII 前缀反例继续拒绝。更新过时集成夹具，Skills 全量、相关单测/race/vet/Core 构建通过。core/catalog 升级载荷清单仍与并行改动不同步；当前配置库无 V5 证据表和已发布 V5，浏览器工具不可用，未迁移或重启用户服务，T205 不勾选。原件与剩余步骤见验收记录。

## Phase 25：单智能体与团队 Session 隔离修复（2026-10-15）

- [x] T206 Session 固定 `agent|team|legacy` 类型与 `team_id`；Singleton 和查询按工作区隔离；增量迁移接入既有 MigrateAgentModels，保守回填且不删除历史。
- [x] T207 创建校验团队租户和负责人；历史、发送、编辑／重试、非流式 invoke、审批恢复和 Run 续订验证 Session 归属；补真实 Handler → Service → Repository 回归。
- [x] T208 前端按用户／租户／环境／类型／团队拆分列表、选中会话、消息及 Run 续订缓存，防止异步串写；提供只读“待确认历史”；完成桌面和 390px 浏览器流程检查。
- [x] T209 更新数据模型、会话契约、页面测试指导与迁移载荷清单，记录源码测试和运行环境升级边界。

本轮“完成”指源码与隔离回归。当前用户 Core / Worker 未停启，实际数据库尚未执行这次 Session 增量迁移；安装环境验收待用户停止旧进程后继续。它不覆盖原 T205 的已完成验收，也不将 API fixture 浏览器结果记作真实模型执行证明。详见 [会话隔离验收](../../docs/contracts/agent-chat-sessions.md)。

<a id="business-routing"></a>

## Phase 26 — Agent 可扩展业务任务分发（2026-12-18，Core 已完成隔离验证）

对应 [US9、FR-087～096、SC-032～034](spec.md) 和 [v1 合同](contracts/business-routing-contract.md)。T210～T217 的勾选范围是 Core 源码和隔离验证。详见[验收记录、拒绝矩阵与未验证项](business-routing-acceptance.md)。T218 覆盖 Framework 021 合同、样例与跨仓隔离联测。T219 已在 Home 隔离租户验证两款专用插件的真实安装、跨插件查询、升级和回滚。未切换共享运行实例。

- [x] T210 建立离线 Schema 与语义校验用例。覆盖合同所有正反例、可扩展 ID、重复键、缺失布尔字段和非法引用。确定传输版本、兼容和授权矩阵。
- [x] T211 收窄插件托管 Agent 授权。核对按插件生成的 grants 与同插件默认放行路径，迁移前列出受影响绑定。验证同插件只读 Agent 不可调用写能力，跨租户候选不可见。
- [x] T212 统一同步、Worker、委派和恢复入口的执行前检查。拒绝缺失或过期审批、冒用主体及对象版本改变。用副作用计数证明拒绝生效。
- [x] T213 实现包注册、依赖预检、幂等发布、租户覆盖、原子激活和回滚。并发冲突、同版异内容与错误引用不得污染旧绑定。
- [x] T214 实现已注册动作和自然语言分流。用新插件派生分类完成第一条真实只读查询，验证消歧、缺参和旧 Agent 兼容。
- [x] T215 接入只读 Resolver 和版本化 RoutingDecision，验证未知选项、证据归属、超时及预算耗尽的阻断。
- [x] T216 将多目标决定接入 Planner、SkillState 与 031 调度。覆盖条件跳过、确认消费、任务幂等、结果未知对账及撤权。
- [x] T217 接入脱敏 Trace、实时事件、历史和回复规划。验证成功、部分完成、被拒绝及断线续订，无重复执行和后台周期轮询。
- [x] T218 交付 Framework 021 合同与样例，对齐注册主体、STS 和必要的 Host 授权声明。按[接入指南](../../docs/guides/develop/agent-business-routing.md)核对两种运行模式。
- [x] T219 在隔离租户完成跨插件、升级、停用、卸载和回滚验收。记录不可变版本、授权快照、请求及回执引用、执行次数和失败原因。单列真实运行与模拟结果。

**T210 隔离验收**　2026-12-17 在 `home-pc-ubuntu` 验证基于 `2e0d49435dddf0ba359e019cd0529809a4a5cafa` 的后端工作区快照，SHA-256 为 `e1c9547cc980653a0b1ca30cba0ed4b6d179117f3b23fef1f1e4eee144b864c3`。五个包的定向竞态回归通过，路由包语句覆盖率 97.2%。修正内存 SQLite 测试连接竞争后，断线和显式取消连续 10 轮通过。仓库级校验核对三份 Schema、三个文档示例及 Session OpenAPI。Go 格式、`go vet` 与隔离 `capability-check` 通过。见[复验步骤](quickstart.md#routing-offline)和[校验边界](contracts/business-routing-contract.md#6-离线校验顺序)。本项未接入线上路由、变更授权或部署服务。

**T211 隔离验收**　2026-12-17 在 `home-pc-ubuntu` 验证基于 `69f9b631` 的工作区。后端快照 `6261410115afe30412dbc7f08178c6a5bdd0516f2d4ea656b0b88cb95c95072a` 通过 Agent、授权和 Skill 依赖的定向竞态测试，管理端 HTTP 包通过编译检查，四个包通过 `go vet`。前端快照 `87128c7be0b14089cd3ccb646bc8f9d1ae3301a1e3c0476f05fbb9b0a745e542` 补入既有 V5 公开测试合同，Agent 单元测试通过 42 项，缺真实插件导出证据的 1 项按原条件跳过。权限弹窗在 1440 和 390 宽度的 Vue 挂载测试中覆盖加载、切换和保存。查看[迁移预检与差异样本](../../docs/guides/develop/agent_permission_governance.md)。未执行实际迁移或变更运行实例。

**T211 浏览器复验**　2026-12-18 在 Home 的前端工作区快照 `d3b84e08e8630cb8d1276dde1961973460cc4fd645178532e8c3daccab4caf07` 运行 [Chromium 用例](../../web-admin/tests/support/agent-grants-browser.mjs)。Chromium 143.0.7499.4 下的 1440×900、390×900 均通过。使用实际 Agent 页面、Nuxt UI、中文文案及授权客户端，Playwright 拦截请求并提供固定样本。核对默认页签、同插件越权排除、切换保留输入、键盘修改、差量保存、失败禁用及重开回读。没有连接用户的开发实例。

**T212 隔离验收**　2026-12-17 在 `home-pc-ubuntu` 验证基于 `8fc1f4db` 的后端快照 `116e76d8aa3e727369d86bfe77a64091398aa129f252706142238293d51dc112`。Manager、Runtime、Bootstrap、Agent Authz 通过竞态回归和 `go vet`，公共入口新增用例再连续运行 10 轮。[任务检查](../../backend/internal/server/agent/runtime/task_guard_test.go)覆盖物化参数、冒用身份、缺审批、过期、对象 UUID／版本变化及并发恢复。同步、Worker 单任务和委派入口各自拒绝时均为零次写入，4 次并发恢复各成功 1 次。调度器恢复用例通过真实审批库和进程内调度作业回读。未连接真实插件、业务库或执行生产迁移。

**T213 隔离验收**　2026-12-17 在 `home-pc-ubuntu` 核对基于 `9a101a50` 的后端快照 `fd123303cbf1233a0d0339f20c321001d9cb5204e02e76cdbf2e39049b978103`。两包竞态回归和五包静态检查通过，并发发布再连续通过 10 轮。进程内 SQLite 覆盖两个来源、冲突回滚、旧 Run 固定、停用再启用、同版幂等、租户覆盖和跨域拒绝。新增模型由 `pkg/corex/db/database/migration.go` 的 `MigrateCoreModels` 挂载。未在 PostgreSQL 或运行实例上执行迁移。注册仅开放给受信任的 Core 调用方。

**T214～T217 隔离验收**　2026-12-18 在 `home-pc-ubuntu` 复验提交 `43d7ce7b`。双入口命中同一样品，非法判断、失效分支和越权请求均被阻断。同步与 Worker 的五组拒绝场景各自受限业务读写为零。断线后查原回执，重复授权和重连未重复写入。成功、部分完成、阻断的实时回复与历史、Trace 一致。14 个包竞态回归、六包定向五轮复验、能力审计及前后端构建均通过。[复验步骤](quickstart.md#routing-runtime)和[独立验收记录](business-routing-acceptance.md)列出快照、测试替身及跳过项。未迁移、未切换运行实例。

**T218 跨仓隔离验收**　2026-12-18 使用 Core `5a9f427e` 与 PowerXPlugin `013bf70f`，Framework 021 的 T064～T068 已完成，指南与复验记录见 `c5ef51c9`。local 与 delegated 分别核对同插件、跨插件目标和两种执行路径，八组通过。注册由受信任的 Core 管理适配器执行，插件 STS 不能自行发布路由。详见[接入指南](../../docs/guides/develop/agent-business-routing.md#framework-routing)和[隔离回执](business-routing-acceptance.md#framework-021)。

**T219 专用插件隔离验收**　2026-12-18 在 `home-pc-ubuntu` 复验 Core `dd548bfd`。两款插件分别运行 1.0.0 和 2.0.0，覆盖停用再启用、升级、原包回滚与逻辑卸载。16 次读取各有独立回执和审计记录，重放新增读取 0 次，21 次拒绝未产生业务读取，业务写入 0 次。详见[实测记录和模拟边界](business-routing-acceptance.md#routing-live)与[复验命令](quickstart.md#routing-native)。

**Home 共享开发库**　2026-12-18 用 `2501fd24` 完成业务分发限定迁移。七张表、三个审批字段和相应索引均已提交，事务演练及独立回读通过。见[实库记录、恢复点和启用条件](business-routing-home.md)及[复验步骤](quickstart.md#routing-home-db)。

**Home 开发版前后端**　2026-12-18 在 [Home](https://powerx.home.test/settings/ai/agents) 验收后端 `dev-b25de7367c83-621c6b2f` 和管理端 `dev-0befb8449764-4a39c743`。三款托管插件的 API 和管理端均恢复。后端复编程序与运行版一致，54 项定向测试通过。前端 143 项通过，1 项因缺历史原件跳过。详见[来源、实测范围、回退与归档](business-routing-home-update.md)。

**阶段边界**　T210～T219 实现及隔离验收、Home 共享库增量和开发版更新已完成。该阶段未改授权、未绑定电商路由。

**2026-12-21 电商第 7.5 节**　[Home 执行与验收记录](ecommerce-spu-status-acceptance.md#home-result)。Core 已补入数据库绑定复用修复。原 Root 确认 Home 预置包后，电商升级到 `0.4.15`。一个 `PowerXECommerce` 托管智能体绑定首个 V5 Skill 和第 1 版路由。两次真实浏览器提问得到两张独立回执，刷新未增加读取。缺编码要求补充，撤销商品授权后新问被拒绝。临时授权已撤销，智能体已停用，保留原记录。

**下一项**　原请求重放和受信任动作仅有隔离验证。先核对 Home 是否支持恢复原受理记录，再按[真实会话验收表](../../docs/guides/features/024-ai-engineering-skills/usecase-ecommerce-product-status.md#engineer-check)验证同一消息和幂等键恢复原操作与回执，新增业务读取为零。受信任动作接入后另验同一商品的独立回执。真实复验需重新核准成员及商品范围，复用现有智能体。

<a id="business-reply"></a>

## Phase 27 · 业务回复与只读补参

衔接 T217，对应 [FR-097、SC-035](spec.md) 和[业务回复合同](contracts/business-routing-contract.md#business-reply)。操作步骤见[智能会话查不到结果时，怎样继续](../../docs/guides/features/024-ai-engineering-skills/usecase-business-replies.md)。

- [x] T220 核验只读空回执，按每项目标的状态和原因生成自然回复与下一步。校验同步、后台、历史和重连，保留失败诊断与受保护对象边界。
- [x] T221 在同一用户和会话中接续单字段只读追问。核对输入、任务摘要、期限、路由版本、权限和对象。验证撤权、重放与多目标隔离。
- [x] T222 管理端本地化展示，验证新旧消息、空结果、部分完成和故障。验收桌面及窄屏后更新 Home 开发版，核对站点历史和三款托管插件恢复。

**2026-12-22 验收**　`fad2ce54` 已在 Home 开发版生效。新业务回复及只读补参通过隔离回归。真实站点已回读原来的未执行记录，三款托管插件均恢复。详见[实测范围、版本和回退](business-reply-acceptance.md)。

**当时的下一项**　电商新查询仍需重新核准限时只读范围。先在真实会话补完整编码，核对首次读取一次和刷新不追加读取，再核对原受理请求能否复用同一回执。商品总数及最新十件需另行接入电商列表能力。

<a id="spu-list"></a>

## Phase 28 · 电商商品列表与同一智能体的两个 Skill

衔接 T220～T222，对应 [FR-098、SC-036](spec.md) 和[商品结果合同](contracts/business-routing-contract.md#spu-list)。

- [x] T223 锁定 0.4.15 与 0.4.16 安装包、单品与列表的六个操作、独立授权及两方交集委托。验证空范围、过期、撤权、越权和回执复用。
- [x] T224 按当前修订复用托管智能体和原路由，接入结构化摘要和自然回复。验证桌面、窄屏、刷新、复制、单品追问与错误恢复。
- [x] T225 更新 Home 开发前后端，升级电商 0.4.16，登记两组合同、Skill 和路由。用原成员、原智能体与原商品验收列表、总数、单品、补码和回读，撤回临时授权并复核原启停状态。

**2026-12-22 Home 临时验收（T225）**　电商 0.4.16 和 Core 开发前后端已生效。原 PowerXECommerce 保留单品和列表两个 Skill。修正分段字母编码的同会话补码后，四种问法及刷新回读均通过。只开放原成员和原智能体可见的一件商品。审批撤回后新问未读取商品，临时权限已收回，智能体恢复停用。详见[实测、版本与回退](ecommerce-spu-list-acceptance.md)。

**后续验收边界**　本次真实管理会话没有可重放的持久化受理记录。验证同一请求恢复前，先核对管理端受理入口，再在获准的成员与商品范围内，核实同一消息与幂等键复用原操作号和回执号，新增读取为零。本轮后续获准保留的日常设置见 [T226](#spu-defaults)。

<a id="spu-defaults"></a>
### PowerXECommerce 初次启用与日常查询

- [x] T226 在管理员启用时预设原成员、原智能体与明确批准的商品范围，保留独立只读授权。验证首次问答、重复启用、撤权、版本变化、失败回退和旧限时合同。在 Home 使用原成员直接从新会话查询，验收后保留本次核准的范围。[预设合同](contracts/business-routing-contract.md#spu-defaults)

**2026-12-22 Home 实测**　原 PowerXECommerce 已启用。原成员可直接查询获准的一件商品，访问没有一小时期限。4 个新会话、5 条消息、4 张读取回执，刷新回读未新增查询。旧版首次启用冲突已回退，修复后后端 `dev-18a417b68f0e-754dd019` 生效。详见[预设、实测与回退](ecommerce-spu-list-acceptance.md#spu-defaults)。

### 新会话欢迎页与引导话术

- [ ] T227 支持按智能体配置欢迎标题、简短介绍和常用问题。管理员在「智能体管理」里编辑、预览并保存。插件可提供默认文案，租户可调整本租户的内容。未配置时保留通用欢迎页。

**PowerXECommerce 示例**　「你好，我是电商助手。你可以问我有多少件商品，也可以用商品编码查状态。」下方提供「查看最近更新的商品」「商品一共有多少件？」「按编码查商品状态」三个入口。点击后把问题填入输入框，允许修改，由用户确认发送。已有草稿须保留。

**验收**　新会话先展示当前智能体的引导。切换智能体时同步更新，不串用其他租户的设置。只展示当前用户和智能体可用的查询，发送时仍校验实际权限。打开页面、预览和选择问题均不触发查询。首条消息发出后收起引导，历史对话保持原样。桌面和窄屏都要验证保存回读、缺省文案、长标题、草稿保留、撤权及按编码追问。
