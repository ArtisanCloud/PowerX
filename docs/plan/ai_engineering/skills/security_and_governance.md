# Skills 安全与治理规范

本文定义 Skill 的安全基线、授权边界与治理流程。

## 1. 来源可信策略

1. 首版仅支持“托管仓库 + 元数据注册”。
2. 禁止直接执行未托管远程 URL 的脚本。
3. 所有发布版本必须携带 `checksum`。
4. `signature` 可按环境策略启用强校验。

## 2. 执行权限边界

1. 默认最小权限，不隐式继承高危命令权限。
2. 需要外部系统操作时，必须声明副作用与权限需求。
3. 敏感操作要求显式授权（ToolGrant/Role）。

## 3. 授权模型

1. Skill 可绑定 capability，再复用现有 ToolGrant 策略。
2. Tenant 调用时必须通过：
   - tenant 身份检查
   - capability 可见性检查
   - tool grant 检查
3. safe mode 开启时可阻断高风险 skill。

## 4. 多租户隔离

1. 执行上下文必须注入 `tenant_uuid`。
2. 数据与审计按租户隔离。
3. 禁止跨租户读取执行记录。

## 5. 审计规范

每次调用至少记录：

- `trace_id`
- `tenant_uuid`
- `skill_id`
- `version`
- `entrypoint`
- `status`
- `latency_ms`
- `error_summary`
- `source`

## 6. 风险分级（建议）

- `L1` 只读技能：文档总结、文本处理
- `L2` 外部读取：查询接口、数据检索
- `L3` 有副作用：写操作、工单、通知
- `L4` 高风险：生产变更、权限修改

不同等级应匹配不同审批与授权要求。

### 6.1 与业务分发策略的关系（拟议）

L1～L4 描述 Skill 操作性质，[路由策略](../../../../specs/024-ai-engineering-skills/contracts/business-routing-contract.md)分别声明副作用和风险。发布时必须校验真实能力性质及平台映射，不得按级别名称机械转换。缺少可信映射时拒绝。只读 Resolver 的授权独立于正式操作，不能把同插件归属当作该 Agent 的全量许可。

## 7. Agent Runtime 自主性边界

完整目标机制见 [`agent_runtime_loop_design.md`](../agent/agent_runtime_loop_design.md)。Agent 可以在已授权资源与能力中自主观察、组合、验证和修订 Plan；不得将这种自主性解释为全系统裸访问权或自动发布权。

1. Resource discovery、内容读取、Capability invocation 和高风险写操作必须分别授权，不能因可发现而隐式升级。
2. 业务数据、文件和 Artifact 必须通过 tenant、对象 ACL、字段分级、脱敏和来源策略；禁止 Runtime 直读任意数据库表、插件私有 URL、密钥或跨租户资源。
3. R1 只读可自动执行；R2 可逆低风险按策略执行；R3 有副作用需预览/策略确认；R4 发布、删除、付款、权限等必须人工审批并验证。
4. 生产 Run 可修订 Plan 或生成 Skill 草稿，但不得自行修改/发布 Skill Revision、公式、权限、数据分级或 Workflow。
5. 普通用户答复不得暴露 executor path、原始 error code、stack、prompt 或 Trace 原文；这些仅在授权诊断视图中可见。
