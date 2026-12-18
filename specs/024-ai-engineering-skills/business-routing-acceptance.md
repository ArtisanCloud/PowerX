# 业务任务分发 · Core 隔离验收

2026-12-18 在 `home-pc-ubuntu` 验证 [Phase 26 的 T210～T217](tasks.md#business-routing)。本次覆盖 Core 实现、隔离数据与构建。Framework 021 接入、真实插件联调和租户生命周期验收分别由 T218、T219 跟进。

## 可复核的源码与范围

在 `024-ai-engineering-skills` 上从 `2e0d49435dddf0ba359e019cd0529809a4a5cafa` 继续开发。最终后端代码为 `43d7ce7b985bd57ddc272fedd50ef9a9a0bbe768`。下表的 SHA-256 由 Home 隔离工具记录，均为源码快照标识。未生成或保留发布包。

| 验证对象 | 来源 | 快照 SHA-256 |
| --- | --- | --- |
| 后端测试及 Linux 构建 | `43d7ce7b`，3,923 个文件 | `2252218907b639afbf2c9c177c7d5be7d6756b88f9cb3d3705d2e1e6f325033f` |
| 前端单测 | `483102a2f719c1241bb78f93a10ee2524b28fb90` | `618b39ef0c29aa9d703a8e2c1fbc4646c1b0edc6a10c570e4d6738761856d840` |
| 前端浏览器与构建 | `37d487f393fa6204f721d0521c66b77c2a18ca64`，758 个文件 | `618b39ef0c29aa9d703a8e2c1fbc4646c1b0edc6a10c570e4d6738761856d840` |

前端目录从 `37d487f3` 到 `43d7ce7b` 无差异。验证时用 `home-build --ref` 提取已提交源码，排除工作区内其他改动。后端仓库级验证从同一提交额外提取[合同原文](contracts/business-routing-contract.md)、三份路由 JSON Schema、[会话 OpenAPI](../007-integration-gateway-and-mcp/contracts/agent-session.http-openapi.yaml)、`make_files/dev.mk` 和 `make_files/capability.mk`，按相对路径排序后对 `sha256sum` 清单再求 SHA-256，结果为 `e36d4caef60f36d7d70ab15a31fe550f9396094036a6b0e23d19a01b8a1544f9`。前端单测从对应提交额外提取[公开的 V5 固定样本](contracts/tool-evidence-cases.json)。

## 路由和回执

- **T210～T213** 的 Schema 正反例、授权差异、任务级审批、幂等发布、并发冲突和回滚已纳入复验。各阶段快照见[任务记录](tasks.md#business-routing)。授权差异使用隔离样本，运行租户还需单独预检。
- **T214**　[双入口查询](../../backend/internal/service/agent_routing/router_test.go)在同一测试进程注册 `com.example.craft`、`org.example.service` 和派生分类。动作与自然语言分别读取同一条 SQLite 样品记录，均为“样品已完成”。重放后累计业务查询 2 次、写入 0 次。未绑定的旧 Agent 保持原链路。缺参及歧义需要澄清，未注册动作、伪造主体或目标均被阻断。[宿主调用测试](../../backend/internal/server/agent/bootstrap/routing_host_test.go)另行通过能力注册、租户授权和实际调用服务核对类型化查询。模型输出、插件运行状态和叶子能力使用测试替身。
- **T215**　[判断与证据用例](../../backend/internal/service/agent_routing/execute_test.go)覆盖未知选项、跨租户、调用或对象不符、证据失效、超时、超限和预算耗尽。同一计划重读不会再次判断。排队后撤销未选分支的用例在修复前复现，`43d7ce7b` 后返回 `routing.revoked`，保留原审批，业务读写均为 0。
- **T216**　[执行与恢复](../../backend/internal/service/agent_routing/execute_test.go)验证前置等待、真假条件、确认和独立审批。写入后模拟断线，状态进入 `unknown`。即使换计划修订并重新确认和批准，也只返回 `routing.operation_exists`。原操作只读对账 1 次，写调用 1 次，提交表 1 行。撤权后禁止对账。5 个并发规划和 5 个并发执行请求分别只触发 1 次判断、1 次写入。
- **T217**　[Admin 订阅](../../backend/internal/server/agent/runtime/business_subscription_test.go)经过受理、031 队列、Worker、SkillState、消息及 Trace。成功、部分完成和阻断均从首个事件断开后续订，并验证终点重连。业务结果分别为 `completed`、`partial`、`blocked`，仅第一组报告成功。每组只选路一次。另核对[阻塞读](../../backend/internal/service/agent_run/wait_events_test.go)与[旧版会话通知](../../backend/internal/service/agent_session/invocation_signals_test.go)，等待期间无周期性状态查询。

## 同步与 Worker 拒绝矩阵

[同组用例](../../backend/internal/server/agent/runtime/business_routing_test.go)在两个入口分别记录受限业务调用次数。计数不含授权、对象元数据和判断证据核验。缺审批的请求停在等待状态。

| 场景 | 两个入口的原因码 | 同步读／写 | 031 Worker 读／写 |
| --- | --- | --- | --- |
| 同插件其他 Agent | `routing.unavailable` | 0／0 | 0／0 |
| 跨租户对象 | `routing.object_denied` | 0／0 | 0／0 |
| 缺少审批 | `routing.approval_required` | 0／0 | 0／0 |
| 规划完成后撤权 | `routing.revoked` | 0／0 | 0／0 |
| 伪造判断证据 | `routing.resolver_invalid` | 0／0 | 0／0 |

服务主体缺乏用户凭证时返回 `routing.user_required`。该用例没有生成审批或触发写入。

## 测试、构建与限制

按[离线步骤](quickstart.md#routing-offline)及[运行时步骤](quickstart.md#routing-runtime)验证。后端使用进程内 SQLite、Redis 模拟器与固定测试身份。真实数据库、外部模型与生产插件未参与。

| 检查 | 结果 |
| --- | --- |
| Go 1.26.7，`-race -vet=all -count=1` | 14 个包通过，491 个顶层用例通过、10 个按原条件跳过。另有 443 个子用例通过 |
| 稳定性回归，`-race -vet=all -count=5` | 六个包通过，含并发发布、同步与 Worker 撤权、排队后失效、断线及重复提交 |
| 格式及静态分析 | 本轮变更的 83 个 Go 文件 `gofmt -d` 无差异。14 个包连同启动、迁移、模型和仓储四个包通过 `go vet` |
| `make capability-check` | 审计通过，声明 1,255 项、引用 92 项、REST 路由 1,198 条 |
| 前端 | 重构自检和 Agent 单测通过，42 个用例通过、1 个跳过。Chromium 143.0.7499.4 在 1440×900、390×900 通过[授权弹窗用例](../../web-admin/tests/support/agent-grants-browser.mjs)。实际 Vue 页面和授权客户端搭配模拟接口，覆盖默认页签、切换保留、键盘、差量保存、失败和重开回读 |
| 后端构建 | `powerx-home build` 的 Linux amd64 静态二进制与 `powerx.build.json` 均通过 SHA-256 清单核验。ELF Build ID 为 `5f4a790272fe3a492917057eaad6425551cfaace` |
| 前端构建 | `powerx-home web-build` 的 `/` 和 `/console/` 指纹检查通过。`build_id` 为 `09a99cc37f0f5881e33a40370157f356e9c67cb3474747da13b823d71d72d16f` |

后端 14 包覆盖 `pkg/corex/agent/routing`、`tests/contract/routing`、`internal/server/agent` 及其 `bootstrap` 和 `runtime`、`internal/service` 下的 `agent`、`agent_authz`、`agent_routing`、`agent_run`、`agent_session`、`capability_registry`、`skills`，以及 `internal/transport/http` 下的 `admin/agent` 和 `openapi/agent_session`。五轮复验覆盖其中的 `agent_routing`、`bootstrap`、`runtime`、`agent_session`、`openapi/agent_session`、`capability_registry`，仅挑选有关用例。

跳过项单列。后端为真实发布证据 1 项、Redis 实例及 AOF 演练 3 项、仅供子进程运行的辅助用例 1 项、真实 Ollama 3 项、PostgreSQL 迁移与并发 1 项、外部插件描述符 1 项。前端的 `actual-evidence-refresh.spec.ts` 需要真实插件导出证据。以上均未计为通过。

## Home 运行边界与交接

`home-build` 和 `powerx-home` 此次沿用各自的项目入口，工具回执有完整路径、版本和源码摘要，两者均未接入 XDocker 工作站调度。末轮任务开始后收到新的调度约定，未再次排队。下列回执均归属 PowerX Core T210～T217，Home 执行用户为 `michael`（UID 1000）。部分回执未提供创建时刻，用途和版本以本页上表为准。

| 用途 | 隔离目录 | 2026-12-18 UTC |
| --- | --- | --- |
| 14 包、静态分析及能力审计 | `/data/runtime/home-build-1000/job.EQnoXtjh/` | 创建于 03:43:25 |
| 五轮复验 | `/data/runtime/home-build-1000/job.9w6ccBNJ/` | 创建于 03:43:26 |
| 后端构建 | `/data/runtime/home-build-1000/job.DhtCHA0K/` | 03:43 发起 |
| 前端单测 | `/data/runtime/home-build-1000/job.CjbPPXer/` | 03:37 运行 |
| Chromium 验证 | `/data/runtime/home-build-1000/job.I3Fw9Y22/` | 当日完成 |
| 前端构建 | `/data/runtime/home-build-1000/job.tgwuxnYx/` | 03:39 发起 |

前端构建的指纹检查在该目录 `src/web-admin/` 运行 `node scripts/check-deployment-fingerprint-output.mjs .output`（模拟上游 PID 2344599，端口 44309），依次启动 `node .output/server/index.mjs`（PID 2344608、2344737，端口 34947、40477）。脚本退出后已核实三个进程和监听均消失。收尾核对 21 条隔离目录回执，目录均已回收，无相关锁、可见文件句柄、服务、容器挂载或临时卷引用。检查时 `/data` 可用 464 GiB。未清理无关工作树和历史资料。

`powerx-home dev status` 前后均显示 [标准 Home](https://powerx.home.test) 的前后端为 `image-c748e80ae3f8`，两个组件的 `previous` 均为空。没有切换、重启、写入运行数据库、重建授权或部署到 200。公开 Session v1 合同保持原样，受信任的结构化动作目前只在 Core 内部消费。任务凭证最长 15 分钟，受原始截止时间约束。启用前须完成[数据模型](data-model.md#routing-execution)兼容性、托管 Agent 授权预检和回退准备。

下一项为 [T218](../../docs/guides/develop/agent-business-routing.md#core-routing)。在获准的 Framework 021 范围内对齐路由注册权限、STS 和类型化 Host 调用，用同一打样样例分别在 local 与 delegated 模式验证动作和自然语言查询回执。T219 再以获准的隔离租户记录真实插件的跨插件、升级、停用、卸载及回滚结果。
