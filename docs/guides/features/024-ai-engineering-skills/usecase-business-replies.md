# 智能会话查不到结果时，怎样继续

**看回复的第一句，就能决定接下来做什么。** “没有找到符合条件的记录”表示查询已完成。“这次请求没有执行”表示还没有结果。需要补编码时，留在当前会话发送完整编码。看到“结果还无法确认”时，先查原操作记录，避免重复提交。

## 1. 功能背景与目标

用户问“目前有多少个商品，给我最新的十个”，如果查询没有执行，就不能答“零件商品”，也不能推断用户缺少权限。Core 负责判断执行结果和下一步。插件只报告它实际核对过的业务事实。

## 2. 角色与适用范围

| 角色 | 可以做什么 |
| --- | --- |
| 会话用户 | 对已启用业务路由的智能体提问、补充信息、查看历史 |
| 有追踪权限的 Root | 核对同一次运行的原因码、目标状态和回执 |
| 插件开发者 | 按[接入约定](../../develop/agent-business-routing.md#business-replies)登记允许公开的结果值，验证业务权限 |
| Core 开发者和 QA | 验证回复、回放、补参与拒绝边界。未启用业务路由的智能体保持原流程 |

## 3. 整体架构与模块关系

```mermaid
flowchart LR
  A[智能会话] --> B[Core 业务路由和权限检查]
  B --> C[已授权 Skill]
  C --> D[插件核对业务事实]
  D --> E[Core 核验回执]
  B -->|没有执行| F[回复规划]
  E --> F
  F --> G[会话回复与历史]
  F --> H[脱敏运行追踪]
```

## 4. 核心流程

```mermaid
flowchart TD
  A[收到请求] --> B{可以执行吗}
  B -->|只读请求缺一个可补字段| C[追问并等待下一条消息]
  C -->|原会话及时补充| A
  B -->|阻断或无匹配| D[说明未执行或暂时无法处理]
  B -->|允许| E{核验结果}
  E -->|明确为空| F[说明没有匹配记录]
  E -->|结果明确| G[显示核验过的事实]
  E -->|回执不确定| H[提示核对原记录]
  H -->|只查原回执| E
  E -->|系统故障| I[保留故障提示和追踪]
```

## 5. 跨角色协作

```mermaid
flowchart LR
  subgraph U[会话用户]
    A[提问或补编码]
    Z[看到答复]
  end
  subgraph X[PowerX Core]
    B[核对会话与授权]
    C[校验结果并确定下一步]
    T[记录运行证据]
  end
  subgraph P[插件]
    D[核对对象与权限]
    E[读取并返回回执]
  end
  A --> B --> D --> E --> C --> Z
  D -->|无法核实| C
  B -->|拒绝或缺信息| C
  C --> T
```

## 6. 前置条件与依赖

- 使用具备对应只读权限的测试成员、已启用的智能体和获准数据。无需为每个问题新建智能体。没有相应授权时，仅查看已有会话或运行隔离用例。
- 电商 `0.4.15` 的首个 Skill 只按完整 SPU 编码查询状态。商品总数和最新十件商品需要单独的列表能力。见[电商验收前置条件](usecase-ecommerce-product-status.md#check-now)。
- 空结果用例需要已支持 `empty_result` 的只读查询。电商单品的查无记录和不可见保护仍然生效，不能用不存在的商品来证明“空列表”。
- 无需新增数据库、打开自动重试或调整 Agent 提示词。以[阶段记录](../../../../specs/024-ai-engineering-skills/tasks.md#business-reply)确认目标实例是否已更新。

## 7. 操作步骤

### 7.1 在浏览器里试

| 动作和入口 | 预期结果 | 没有出现时 |
| --- | --- | --- |
| 打开[智能体 → 智能会话](https://powerx.home.test/agent/sessions)，选择已启用的 PowerXECommerce，点“新建会话”，发送“帮我查一下这件商品的状态” | 缺少编码时只问完整的 SPU 编码，不展示失败进度 | 找不到智能体或提示未执行时，先核对启用及绑定情况，不能推断商品数量 |
| 在同一会话中直接发送本次获准的完整编码，如测试数据里的 `PX-DEMO-0010` | 对照电商列表，回复与该编码的实际状态相同 | 若已过期、切换了会话或上一轮有多个目标，重新发送带完整编码的查询。纯字母或特殊编码可用 `spu_code=完整编码` |
| 在支持空查询结果的智能体中，用必定无匹配的测试条件查询 | 明确说没有匹配记录，允许换条件 | 只能看到“无法核实”时，核对插件是否返回了明确且可验证的空回执 |
| 点“复制”，刷新后打开同一条最近会话 | 复制、刷新前后文案一致，刷新没有新增业务操作 | Root 用“追踪本轮”对照原运行 ID，避免再次发送操作 |
| 只读查看已知的“结果待核对”测试记录 | 提示先核对回执，回复旁没有通用重试按钮 | 保留运行 ID，在原业务系统核对，勿用新请求试探写入结果 |

### 7.2 检查管理端接口

使用浏览器开发者工具的网络面板，查看上述已授权页面请求。不要复制登录信息，也不要重发有副作用的请求。以下路径相对于当前实例的 API 基址，默认是 `/api/v1`。

1. 查看 `GET /agents/stream/sse` 或 `GET /agents/sessions/:id/stream/sse` 的 `final` 事件。新业务回复应有 `data.business_reply` 和 `data.response_envelope`，两者的 `source_digest` 一致。查询是否执行取决于各项结果，不能单看 `success`。
2. 刷新后查看 `GET /agents/sessions/:id/messages` 中同一助手消息的 `meta.business_reply`。核对 `outcome` 和每个 `items[].kind`。旧消息没有这个字段时使用兼容提示。
3. 如果缺少消息或内容不一致，用 Root 打开[运行追踪](https://powerx.home.test/agent/traces)，对照同一次运行的时间和目标原因码。找不到可核验证据时保留“尚未确认”。

### 7.3 在 Home 跑隔离回归

从 Mac 的 Core 仓库根目录调用项目入口。命令在 Home 执行，使用进程内数据和模拟调用。第一个命令检查路由、回复以及电商补参，第二个命令检查展示、复制与历史。若失败，查看第一处失败断言与任务回执，保留旧版。

```sh
powerx-home test -- -run '^(TestBusiness|TestSPUStatus)' ./pkg/corex/agent/routing ./internal/service/agent_routing ./internal/server/agent/bootstrap ./internal/server/agent/runtime
powerx-home web-test -- tests/unit/agent/business-reply.spec.ts tests/unit/agent/history-message-meta.spec.ts
```

## 8. 验收标准

混合请求逐项给出已完成的事实、缺少的信息和待核对的操作。真实执行错误仍能追踪。桌面和窄屏各验证一次发送、补充、刷新和复制。核对同一请求的回读次数，刷新不得触发新查询。普通聊天中的“同意”不能代替受信任的确认或审批。

## 9. 代码实现映射

| 环节 | 实现与验证 |
| --- | --- |
| 管理端入口 | [路由注册](../../../../backend/internal/transport/http/admin/agent/api.go)和[会话事件](../../../../web-admin/app/composables/agent/useDualChannelConnection.ts) |
| 补参和空结果 | [只读续问](../../../../backend/internal/service/agent_routing/clarification.go)、[核验回执](../../../../backend/internal/service/agent_routing/execute.go)和[电商测试](../../../../backend/internal/server/agent/bootstrap/spu_status_test.go) |
| 回复、存储与恢复 | [回复规划](../../../../backend/internal/server/agent/runtime/business_reply.go)、[后台任务恢复](../../../../backend/internal/server/agent/runtime/durable_final_output.go)和[场景测试](../../../../backend/internal/server/agent/runtime/business_reply_test.go) |
| 展示与兼容 | [回复格式校验](../../../../web-admin/app/utils/agent/businessReply.ts)、[消息组件](../../../../web-admin/app/components/agent/MessageItem.vue)和[展示测试](../../../../web-admin/tests/unit/agent/business-reply.spec.ts) |

## 10. 常见问题与排障

- **页面显示“已连接”，为什么没有结果？** 连接状态只表示消息通道可用。先核对本轮是否选中了业务、通过检查并拿到回执。
- **历史里没有明确的原因怎么办？** 旧消息只能展示已有证据支持的结论。若已知原因只有 `routing.unavailable`，无法据此判断是功能未启用还是授权不足。
- **审批过了，为什么还没成功？** 审批是执行条件。最终是否完成以核验后的业务回执为准。

## 11. 回退与风险控制

出现错误归因、重复调用或越权时停止验收，记录运行 ID 并保留追踪。由获准维护者按[Home 组件回退流程](../../../ops/home-development-and-release.md)恢复上一可用版本。保留历史和授权现状，旧消息不补造数据，不重放操作。

## 12. 变更记录

2026-12-22 · PowerX Core 维护者 · 业务回复 v1，覆盖只读补参、空结果、受保护记录、审批、部分完成和不确定结果。参见[Home 验收结果和版本记录](../../../../specs/024-ai-engineering-skills/business-reply-acceptance.md)。
