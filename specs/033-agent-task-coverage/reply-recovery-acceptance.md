# T011 · 业务回复、历史回读与通知对账

本轮在 Home 隔离验证 Core 和管理端消息处理，使用合成商品、两份测试合同、进程内存储和测试接收器。没有向真实客户发送通知。下列步骤描述联调时如何复验，涉及授权和故障的条件由测试夹具准备，聊天用户无需改配置。

## E2 · 同一句商品查询

每轮使用独立样本，在「智能体 → 智能会话」选定 PowerXECommerce，点击「新建会话」，输入「请列出最近更新的十件商品」。等待回复后重新打开会话，核对回复含义和商品数据是否保持一致。三轮只改变查询的执行条件。

| 条件 | 用户应该看到什么 | 验收依据 |
| --- | --- | --- |
| 授权可用，成功回执明确为零 | 当前可查看的商品有 0 件 | 列表读取一次，返回总数零和空列表。没有可以用于后续操作的目标 |
| 计划生成后撤回读取权限 | 当前无法通过授权检查，请确认仍可使用这项功能 | 受保护读取为零，不揭示商品是否存在 |
| 读取超时，恢复后仍无可信回执 | 暂时无法核实商品查询结果，建议稍后再查 | 原有商品只读协议在委托有效期内可恢复一次。两次传输使用同一操作号，不能把超时解释为 0 件商品。回读不产生新的读取 |

[电商适配测试](../../backend/internal/server/agent/bootstrap/business_recovery_test.go)覆盖候选选择、授权、插件传输替身与事件回读。[回复测试](../../backend/internal/server/agent/runtime/business_recovery_test.go)单独把上述状态经过回复规划、序列化、报告校验和历史重建。两段测试均使用合成输入，未做真实浏览器到电商的全链路验收。

## S2 · 核对合同与发送通知

1. 在同一优先级上分别配置 10 天和 14 天的有效周期。输入「再核对丙是否需要提醒」。系统说明规则冲突，暂停相关步骤。换成缺少合同数据时，提示补齐记录。两种情况均不能发送通知。
2. 在独立样本中输入「仅提醒甲」。确认审批记录的任务摘要与原任务一致，由另一位测试管理员通过 Core 审批服务批准。执行前撤权、对象名单变化或审批过期时，接收器收到零次。
3. 在有效审批场景，接收器记录一次目标和内容后模拟响应丢失。通过原操作号查到有效回执时，显示已核验结果。缺回执或回执属于其他租户时，显示还无法确认并提示勿重复提交。
4. 用新路由实例加载原计划，重放任务和历史，再让旧操作的回执恢复可查。只有恢复执行节点可以再次对账，历史展示不发起业务调用。测试确认仍只送达一次，旧审批不能再次使用。

S2 的合同判断由测试夹具提供，真实插件需接入受信任的规则和数据来源才能给出相同结论。测试使用受控写入模拟外发，接收对象以测试对象标识表示，内容以固定输入表示。未连接真实 SCRM 或通知服务。

## 维护边界

- [需求记录](../../backend/pkg/corex/agent/requirements/intake.go)将明确的「再核对…是否…」问句独立记录。选择器只收到无需审批和确认的直接查询候选，上一条待确认操作保持原状。该识别规则仅覆盖限定句式。
- [路由层](../../backend/internal/service/agent_routing/reply.go)根据当前步骤及其依赖解释已确认的缺失和冲突。执行写入或外发后状态未知，或已过执行期仍未落账，按原操作号限时查询回执。仍在执行期内的调用不抢占。原操作已提交时不重发参数，不重新选择目标。
- [回复规划](../../backend/internal/server/agent/runtime/business_reply.go)沿用 [024 回复合同](../024-ai-engineering-skills/contracts/business-routing-contract.md)。新增的 dataConflict、missingData 和 readUnverified 都只携带展示建议。普通读失败可以稍后再查，写入结果未明时不可引导重试。旧回执的文案和摘要规则保持不变。
- 031 继续保存任务结果和归档。归档还原核对正文、报告摘要、类型、顺序及结论。回看旧消息不会改写当时的事实。当前权限检查仍适用。没有新增调度器、轮询、HTTP 接口、表或授权。
- [管理端](../../web-admin/app/utils/agent/businessReply.ts)使用同一组语言键呈现即时消息与历史记录。涉及新类别的部署需先让管理端识别新合同。T012 另行验收用户摘要、逐项详情和桌面及窄屏交互。

## 复验命令

在 Mac 的 Core 仓库根目录预览测试快照，再由 Home 执行。下列命令只覆盖本任务专项。

```sh
powerx-home --list test -- -count=1 -run '^TestT011' ./internal/service/agent_routing ./internal/server/agent/runtime ./internal/server/agent/bootstrap
powerx-home test -- -count=1 -run '^TestT011' ./internal/service/agent_routing ./internal/server/agent/runtime ./internal/server/agent/bootstrap
powerx-home --list web-test -- tests/unit/agent/business-reply.spec.ts
powerx-home web-test -- tests/unit/agent/business-reply.spec.ts
```

## 工作区与验收记录

2026-12-26 21:46（上海时间）核对。Mac 沿用 024-ai-engineering-skills 分支，HEAD 为 `130c73c031c6fc65e95ad683dee412a74d127774`，相对本地上游领先 79、落后 3。开始时暂存 0、未暂存 220、未跟踪 165。两个旧临时工作树登记的路径已缺失，未清理。工作区快照含其他开发差异，不用于发布。

Home 的 Git 公共目录为 `/data/workspace/X/PowerX/Core/PowerX/.git`。本次只读盘点更新了上游差异。未刷新远端，下表仅与本地上游引用比较。

| 预期路径和分支 | 实际路径和分支 | HEAD | 上游与领先 / 落后 | 暂存 / 未暂存 / 未跟踪 |
| --- | --- | --- | --- | --- |
| /data/workspace/X/PowerX/Core/PowerX · develop | 同路径 · 024-ai-engineering-skills | d708a1c55079404f351d7b28dd7912476dae8fc3 | origin/024-ai-engineering-skills · 2 / 40 | 0 / 23 / 11 |
| /data/worktrees/PowerX/024-ai-engineering-skills · 024-ai-engineering-skills | /data/worktrees/PowerX/develop · develop | 8df61ec4a8240f843a39d9213a07da5e97ed6262 | origin/develop · 2 / 37 | 0 / 0 / 0 |

Home 主仓与任务树分支仍放错位置。两树各有独有提交，主仓另有未提交文件和 5 组忽略记录。未见 Git 锁，CRM 开发后端只读挂载主仓 gRPC 合同。两树及挂载保留原状，未处理跨项目整改。T010 的中断快照仍在原保留期，未动。

本轮通过 powerx-home 在 Home 提交隔离快照，由 XDocker 工作站调度。管理端快照 SHA-256 为 `dd6ffeb2e9a83523bfb649e31976cda2f131b3abe1b9f9974030db21e924f977`。后端选取需求、Skill 合同、路由合同、商品合同、路由服务、商品适配、运行时和启动集成 8 个包中的关联测试，包含 031 归档恢复回归。

| XDocker 任务 | 工具目录 | 结果 |
| --- | --- | --- |
| `9c9a34ecd8074d5fa8c274e39d99c2d1` | `job.s6el_0z4` | 管理端业务回复 36 项通过 |
| `572ab43c496c4e49b7936f7d74638ce7` | `job.wy6dln7t` | 通过 xdocker-build 补跑管理端 check-refactor.sh，通过 |
| `1efda436b64443f69724c8ab9740cebd` | `job.r39fz5mk` | 首轮发现核对问句被当成修订，超时用例漏计原协议内的一次恢复 |
| `6a5fcf2d44994b8ebaec66f96f662824` | `job.4cblgnbk` | 修正问句分类和超时断言后，8 包定向回归通过 |
| `8e0556d6965342de986a5354382e45ff` | `job.36jcy8ol` | 将对账提前至记录步骤结果之前，最终 8 包定向回归通过 |

最终后端快照 SHA-256 为 `0112c5dc2bab3611f19aa8edf599bb216e4edc8f20546d1ee06d0b1f95bece0e`。仓库规格与后端内嵌的业务回复 Schema 相同。未做全仓回归、正式打包、部署或浏览器验收。未更改运行中的插件、租户或授权。

22:04（上海时间）核实五个任务控制组均已退出，四个成功目录已回收。未发现本轮残留测试进程、监听端口、容器挂载或临时卷，数据盘可用 445 GiB。首次失败的 `/data/runtime/home-build-1000/job.r39fz5mk` 归 michael 所有，大小 41 MiB，临时目录和输出目录为空，未见打开文件、锁或服务引用。按 XDocker 目录体检规则保留失败现场，自任务结束和最后修改两者较晚者起至少 24 小时。PowerX T011 维护者于 2026-12-27 23:30（上海时间）后在「目录体检」复核任务号、使用情况及保留期后再决定回收。

下一项 T012 复用会话与事件推送，默认显示用户可见的结论与下一步，按需查看逐项依据。仅授权维护者可见脱敏缺口。桌面与窄屏要验证权限、断线恢复和历史一致性。
