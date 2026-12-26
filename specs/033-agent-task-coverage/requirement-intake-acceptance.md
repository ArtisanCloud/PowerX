# T007 · 选择候选前记录需求及跨轮修订

2026-12-26，Core 工作区隔离验收。适用于已接入业务路由的单智能体会话及已登记动作。用户不需要为每次改条件新建会话。实际部署前仍需核对版本、数据兼容性及运行环境。

## 一次会话怎样保留要求

[会话引擎](../../backend/internal/server/agent/runtime/business_routing.go)从已认证的受理上下文取得身份、会话、消息、Run 和计划修订。核对是否启用业务路由后，[路由服务](../../backend/internal/service/agent_routing/planner.go)先提交需求记录，再构造候选、调用选择器和执行依赖检查。无候选、未命中和拒绝路径也保留来源。未绑定业务路由的旧智能体维持原入口。

| 同一会话依次发送 | 核对内容 |
| --- | --- |
| 帮我查询最近十个商品 | 建立一个任务，记录首条消息和数量位置 |
| 只要已发布的 | 修订 2 增加筛选要求 |
| 改成按销量排序 | 修订 3 增加排序要求。是否支持销量计算由后续覆盖判定处理 |
| 算了，取消销量排序 | 修订 4 只撤回排序，保留修订 2 的有效要求及其原始标识 |
| 不要发通知 | 修订 5 保留否定条件，不派发通知 |

另一个例子中，用户先提出「按近 30 天销量列出我能查看的前 10 件商品」。Core 分别定位「我能查看的」「近 30 天」「销量」「前 10 件」。用户改为「可以，改按最近更新时间，先给我看一件」后保留可见范围，替换排序和数量，停用原排序附带的时间窗口。再说「撤回上一条」，以新修订恢复最初四项。历史版本始终可追溯，旧确认和审批不会随之生效。

## 内部合同与边界

- [来源索引](../../backend/pkg/corex/agent/requirements/intake.go)使用 `powerx.requirement-intake/v1`。任务、当前计划、前一计划、消息和需求项均有标识。文本按 UTF-8 字节半开区间回查，表单使用转义后的字段路径。保留来源摘要、必要性、否定、未解析片段和替代、撤回、恢复、重复的依据。重复片段只计一项。新记录不另存原文或表单值。
- 每条消息最多 64 KiB、64 个分句，最多 64 个有效片段。超限整体拒绝。当前用有限的中文语句规则提取片段。没有自动识别任意行业语义、附件页码、跨团队或跨插件任务，也没有把未解析片段归为 L5。来源索引不能直接当作[已归一的预检合同](contracts/preflight-v1.md)。
- [延续检查](../../backend/internal/service/agent_routing/intake.go)只检查同租户、环境、会话、主体的紧邻上一轮，核对成员、智能体、有效期及任务摘要。新的独立提问另开目标。表单不继承聊天条件。单字段补值继续通过[原只读追问校验](../../backend/internal/service/agent_routing/clarification.go)核对路由、权限、字段和版本。
- 单独更改条件时暂不调用工具，提示用户说明完整请求。待执行、待确认、待审批的旧步骤在修订时停止。已经提交或结果未知的操作保留原对账入口。撤回条件不会撤销已发生的业务动作。
- 重送相同 Run 和计划修订只读回原计划。请求内容不一致或会话用另一个 Run 重投同一消息会被拒绝。新消息可以重复相同文字。规划中断时保留不可执行的记录，沿用原有冲突处理，不能据此重新调用外部工具。未新增后台重试或调度器。

## 存储与兼容

复用 `agent_routing_plans.goals`，由原路由计划负责租户隔离、保留和归档。规划中暂存来源索引，完成后与步骤同事务提交，首目标保留索引，各目标携带摘要并纳入已有任务和确认校验。短事务锁定当前智能体的路由绑定，选择器和业务调用均在锁外。无新增列、表、迁移、公开接口或权限。仅允许内部按原受理身份和计划标识读取，公开事件和回复不返回来源索引。

旧格式没有索引时维持原摘要，不能从历史计划推断跨轮修订。旧版程序无法验证带新摘要的在途任务。切换或回退前应盘点并处理在途操作，保留能读取新格式的版本核对回执，不在旧版重投写操作。未在共享库演练切换。

## 复验

从 Mac 的 Core 根目录发起，使用 Home 的工作站调度和隔离测试目录。

```sh
powerx-home test -- -count=1 -run '^TestT007' ./pkg/corex/agent/requirements ./internal/service/agent_routing ./internal/server/agent/runtime
```

[来源测试](../../backend/pkg/corex/agent/requirements/intake_test.go)比对引文、撤回、可选条件和边界。[路由测试](../../backend/internal/service/agent_routing/intake_test.go)在选择器内读取已提交记录，验证无匹配、重建路由器、重复投递、篡改、跨会话、不同主体与成员、过期、表单和旧确认。[会话引擎测试](../../backend/internal/server/agent/runtime/business_routing_test.go)连续运行四轮，首轮选择一次，后续修订不触发工具。使用合成数据、内存 SQLite、进程内模拟组件和选择器替身，未调用真实模型或商店。

## 工作区与结果

2026-12-26，Mac 的 `024-ai-engineering-skills` 分支，基线 `ecb395186b04f4529464dbe59dd172ddd8ce3183`。最终后端工作区快照 SHA-256 为 `4cc704df104fec40ef0374353fff9300afbf28c6771118012b376f7d88f32b41`，含其他开发差异，仅作隔离验证。

| Home XDocker 任务 | 工具目录 | 结论 |
| --- | --- | --- |
| `73eb005c6a6d401ca04cd44255bf8d2c` | `job.4no9whyh` | 原有业务路由、确认、Worker 与会话定向测试通过 |
| `a865cda458744de0af325e76a6e26989` | `job.6voru1gj` | 发现修改排序时将「最近」多算一项。收紧时间窗口匹配并核对引文 |
| `b967c3d64d3d4b59a2687da57f63aabb` | `job.7pa6wvv6` | 修正后的五包定向回归通过 |
| `1d6c1a9e11d641d1ae818fc738fa01b9` | `job.md4xfq6b` | 加入撤回更正后重跑通过，覆盖 requirements、agent_routing、spustatus、Agent Runtime 和 bootstrap。包含原 SPU 列表、单品、补码、撤权及写操作对账 |

13:41（上海时间）核对，四个任务控制组已退出，三处成功目录已回收，未见遗留测试进程、监听端口、容器挂载或临时卷。按 XDocker 失败保留规则，`/data/runtime/home-build-1000/job.6voru1gj` 暂留 39 MiB，属主 `michael`，临时与输出子目录为空。未发现打开文件、锁或服务引用。由 PowerX T007 维护者于 2026-12-27 14:00（上海时间）后在「目录体检」按任务号复查，确认到期、无占用和保留需求后回收。

13:30（上海时间）只读复核 Home 源码树，Git 公共目录为 `/data/workspace/X/PowerX/Core/PowerX/.git`。与 [T006 目录盘点](workflow-plan-acceptance.md#home-源码目录核对)相同。以下为本地上游引用的差异，未刷新远端。

| 应在位置和分支 | 实际位置和分支 | HEAD | 上游及领先 / 落后 | 暂存 / 未暂存 / 未跟踪 |
| --- | --- | --- | --- | --- |
| `/data/workspace/X/PowerX/Core/PowerX` · develop | 同路径 · 024-ai-engineering-skills | `d708a1c55079404f351d7b28dd7912476dae8fc3` | origin/024-ai-engineering-skills · 3 / 0 | 0 / 23 / 11 |
| `/data/worktrees/PowerX/024-ai-engineering-skills` · 024-ai-engineering-skills | `/data/worktrees/PowerX/develop` · develop | `8df61ec4a8240f843a39d9213a07da5e97ed6262` | origin/develop · 2 / 33 | 0 / 0 / 0 |

两树角色仍然互换，CRM 开发后端仍只读引用主仓的 gRPC 合同目录。保留现场和既有回退路径。此次未操作 Home 源码、运行实例、业务数据或权限，未正式打包或部署。尚未验证 PostgreSQL 并发、真实浏览器断网重连与生产模型。
