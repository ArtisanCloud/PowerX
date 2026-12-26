# 为新型号配置 AI 能力和调用协议

## 1. 功能背景与目标

同一型号在不同网关上的用途、参数和编辑编码可能不同。管理员可在 PowerX 的「模型能力与协议」中为每条连接分别选择模板、限制和默认参数。已支持协议的新型号保存后即可调用。新增编码、接口路径或鉴权机制仍需底座适配。

## 2. 角色与适用范围

| 使用场景 | 适用角色 | 完成标准 |
|---|---|---|
| [配置连接、模型和试跑](usecase-configure.md) | 租户管理员、QA | 从当前网关读取完整 ID，检查参数并保存。每次付费试跑都单独确认 |
| [插件选型与结果恢复](usecase-consume.md) | Framework、MediaXStudio 集成方 | 能区分同名型号，按声明提交，重复请求只产生一个任务，成功后可读资产 |
| [迁移、请求大小与运行验收](usecase-release.md) | 数据库、Core、网关和发布负责人 | 更新结构和程序，逐层确认入口容量，核对实际授权，保存真实验收记录 |

可配置供应商为 `openai`、`openai_compatible`。同一连接可在图像生成、文本对话、视觉理解和语音合成之间共享。其他供应商按原有驱动运行。租户、运行环境、连接、供应商、应用、用途和完整型号共同确定一次绑定。

## 3. 整体架构与模块关系

```mermaid
flowchart LR
  A["AI 设置"] --> B["租户连接与加密凭据"]
  B --> C["按连接指纹保存的目录"]
  A --> D["版本化模型绑定"]
  T["底座受控协议模板"] --> E["解析实际能力与参数"]
  B --> E
  C --> E
  D --> E
  E --> F["Framework 业务目录"]
  E --> G["统一校验和执行"]
  F --> H["插件按键选型"]
  H --> G
  G --> I["供应商适配器"]
  I --> J["官方 API 或兼容网关"]
```

协议模板定义相对路径及报文格式。连接提供 API 根地址、组织、鉴权、超时、预算和边界。模型配置选择允许的操作。可用性还要检查调用主体的授权。插件没有获取密钥、修改模板或代管管理员权限的入口。

## 4. 核心流程

```mermaid
flowchart TD
  I["模型键、提示词、参考图和幂等键"] --> A{"授权且已登记相同请求？"}
  A -->|已登记| S["返回原任务，按 revision 恢复"]
  A -->|已授权的新请求| B{"连接、绑定和预算有效？"}
  A -->|无权限| X["返回错误"]
  B -->|否| X
  B -->|是| C{"是否带图？"}
  C -->|是| D["查编辑模板和输入限制"]
  C -->|否| E["查文字生图模板"]
  D --> F{"模板、图片和参数合法？"}
  E --> F
  F -->|否| X
  X --> R["管理员修复配置，重新读取目录"]
  F -->|是| Q["记录有效配置与协议版本，投递 TaskBus"]
  Q --> W["复核连接和预算，执行选定的协议"]
  W -->|成功| O["保存资产并推送任务结果"]
  W -->|上游结果不明| U["保留任务并核对上游记录"]
```

## 5. 跨角色协作流程

```mermaid
flowchart LR
  subgraph Admin["租户管理员"]
    A["连接测试和目录读取"]
    B["保存模型配置"]
    C["确认费用后试跑"]
    D["核对独立验证结果"]
  end
  subgraph Core["PowerX Core"]
    E["凭据解封与目录同步"]
    F["解析模板，检查默认值"]
    G["授权、幂等、排队和转存"]
    H["SSE 与最新验证状态"]
  end
  subgraph Upstream["供应商网关"]
    I["返回模型清单"]
    J["按已选协议执行"]
  end
  subgraph Plugin["插件"]
    K["读取业务目录和限制"]
    L["提交任务并读取资产"]
  end
  A --> E --> I --> B
  B --> F --> C
  C --> G --> J --> H --> D
  F --> K --> L --> G
  H --> L
```

## 6. 前置条件与依赖

- 发布前按[部署步骤](usecase-release.md)完成数据库迁移，确认密钥服务、TaskBus、媒体存储和所需授权可用。没有额外的协议中心功能开关。
- 管理员必须在相应租户和环境操作。服务主体通过固定的 `core_internal` 能力授权使用业务目录。API Key、STS 均不能管理绑定。
- 仅使用获准的上游地址和无敏感内容的验收图片。修改共享默认连接会影响其他用途，验证新网关时建议先建独立连接。
- 成本判断读取既有月度成本账本。关联供应商预算时同时校验租户和供应商范围。额度耗尽、禁用、限流或要求降级会阻止调用。此功能依赖账本已有的用量更新机制，不推算未提供的单价或预扣款。

## 7. 操作步骤

1. 打开 `/settings/ai?view=protocols&modality=image`，选环境和供应商。点击「测试连接」，确认结果后「保存连接」。连接测试失败时按[配置说明](usecase-configure.md)检查地址和鉴权。
2. 点击「读取模型目录」，选择完整型号与能力。点击「检查参数」，预期显示「参数检查通过，未调用生成接口。」修正限制后「保存模型配置」。
3. 使用[插件目录示例](usecase-consume.md)核对模型键、授权与有效限额。经管理员批准后按用途分别试跑，每次只确认一次。任务中断时先读取原任务。
4. 本地开发、迁移命令、边界测试与日志核对见[发布验收](usecase-release.md)。验收记录应区分隔离网关与真实上游。

## 8. 预期结果与验收标准

同一原始 ID 在两个网关上可展示不同的限制和模型键。编辑拒绝后不会换协议、换模型、忽略图片或自动重发。未开启的能力在提交前返回错误。配置或连接版本变化会使旧试跑结果显示需要重新验证。

## 9. 代码实现映射

| 环节 | 位置 |
|---|---|
| 页面与客户端 | `web-admin/app/pages/settings/ai/index.vue`、`app/components/settings/ai/ProtocolWorkspace.vue`、`app/composables/api/services/aiProtocolService.ts` |
| 管理权限与请求 | `backend/internal/transport/http/admin/agent/api.go` 和同目录 `protocol_handler.go` |
| 身份、绑定、预算 | `backend/internal/service/agent/protocol_connections.go`、`protocol_bindings.go`、`protocol_resolver.go`、`protocol_quota.go` |
| 协议与投影 | `backend/internal/server/ai/protocol/templates.go`、`backend/internal/server/agent/catalog/protocol_policy.go` |
| 调用与状态 | `backend/internal/service/ai/media_catalog.go`、`media_runtime.go`、`media_worker.go`、`media_verification.go`、`text_binding.go` |
| 协议执行 | `backend/internal/server/ai/drivers/openai/` 下的 `image*.go`、`template_*.go`、`tts.go` |
| 结构与测试 | `backend/pkg/corex/db/database/migration.go`、`backend/internal/service/ai/media_binding_test.go`、`web-admin/tests/e2e/ai/protocol-workspace.spec.ts` |

## 10. 常见问题与排障

上游返回目录仅证明可发现。插件不可用时核对同一环境、同一连接的 `reason_code` 和主体授权。收到 413 时逐层确认入口，先查是否有 Core 请求记录。上游返回 415 时检查所选编辑模板与网关要求。详见各场景排障。

## 11. 回滚与风险控制

暂停新请求，记录在途任务、历史参数和非敏感版本号。优先关闭受影响的绑定，保留旧任务和审计。按[回滚步骤](usecase-release.md)恢复上一个允许的配置并重新验证。回滚不会撤回已发往上游的请求。

## 12. 变更记录

| 日期 | 版本 | 维护角色 | 变更 |
|---|---|---|---|
| 2026-12-12 | 032 / 模板 v1 | PowerX Core 与 Web Admin 维护者 | 连接级模型绑定、六种协议、分项验证、任务快照、容量与授权检查 |
