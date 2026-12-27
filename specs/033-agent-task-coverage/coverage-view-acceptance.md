# T012 · 核对需求、实际结果与待处理项

本轮在 Home 隔离环境验证。下列操作供部署兼容版本后复验。样本用同一次业务对话，两次提问之间不新建会话。

## 业务人员怎样查看

1. 在「智能体 → 智能会话」中选择 PowerXECommerce，点「新建会话」。
2. 发送「按近 30 天销量列出我能查看的前 10 件商品」。回复应解释当前无法按销量排名，并询问是否改看最近更新。此时没有执行商品读取。
3. 点回复下方的「查看 4 项要求」。下面四行按各自含义核对，序号来自本次需求记录。

| 要求 | 是否有合适的处理方法 | 该轮实际使用情况 |
| --- | --- | --- |
| 可见范围 | 已匹配 | 本轮没有执行查询 |
| 时间范围 | 当前方式不支持 | 未参与执行 |
| 排序方式 | 当前方式不支持 | 未参与执行 |
| 返回数量 | 依赖排序结果 | 未参与执行 |

4. 继续发送「可以，改按最近更新时间，先给我看一件」。在有一件可见商品的样本里，应看到商品卡。展开这次回答下方的「查看 3 项要求」。可见范围来自前文，排序和数量以本轮为准。三项应都匹配。样本插件没有为每个字段分别出具使用证据，三项均待核实。商品卡能证明读到商品，不能单独证明所有要求已经满足。
5. 关闭详情，再次点开，或刷新后从「最近会话」进入。核对两次回复各自保留 4 项和 3 项，第一轮的排序限制仍在。不会重复发起商品查询。
6. 旧消息或没有可信评估的消息只保留原有回复。若消息本身无法核验，应先处理该异常，不能把缺失信息当成已满足或没有商品。

## 维护者怎样追踪

在当前租户用有追踪权限的 Root 查看本人发起的第 2 步，点击「追踪本轮」，展开「查看 … 项待处理要求」。也可从「Agent 运行追踪」进入同一轮的报告。这里只展示受阻要求在本轮的序号、分类、直接依赖与受影响的后续要求数。多个路径影响同一项只计一次。无法判断时保留待判定，不直接要求开发新能力。

普通会话没有维护者诊断字段。无权限时不展示追踪入口。切换账号、租户、消息或撤销 Root 时清除上一次的报告，旧请求迟到不能把原报告放回页面。复验请用预设的不同测试身份，不修改日常账号权限。

## 实现与边界

- [用户视图](../../backend/internal/service/agent_routing/coverage_view.go)复用 T010 的核验结果，经 [T011 回复](../../backend/internal/server/agent/runtime/business_reply.go)把顺序与分类纳入证据摘要，再随原消息与 SSE 终态投递。只用固定类别表示范围、时间、排序、数量或通用要求。原文、输入值、内部标识和证据引用不进入这份列表。
- [维护者视图](../../backend/internal/server/agent/runtime/admin_run_report.go)沿用受保护的单轮追踪报告。按原运行归属重查计划及任务摘要，生成[脱敏缺口](../../backend/pkg/corex/agent/requirements/gaps.go)。授权范围限定为本人发起且能读取原任务的 Root。历史计划已清理或无法核对时省略列表。未为插件管理员新增权限。
- [会话](../../web-admin/app/components/agent/RequirementDetails.vue)和[追踪](../../web-admin/app/components/agent/trace/RequirementGaps.vue)使用中文、英文、日文和韩文语言键，详情默认收起。继续使用原事件流与历史恢复，没有新增轮询、操作接口或数据表。
- 先更新可识别新字段的消费者，再由 Core 输出带评估的回复。旧版严格解码器不能读取新字段。切换或回退前要保留兼容读路径。没有修改已运行的服务、数据库、插件和授权。

## 工作区与复验

2026-12-26 22:37（上海时间）核对。Mac 使用 `024-ai-engineering-skills`，HEAD 为 `130c73c031c6fc65e95ad683dee412a74d127774`，相对本地上游领先 79、落后 3。未清理两个失效工作树登记。工作区含其他开发差异，快照只用于隔离测试，不作为发布来源。

Home 公共 Git 目录为 `/data/workspace/X/PowerX/Core/PowerX/.git`。本轮只读盘点时分支与路径已经符合预期，和 T011 时不同。未刷新远端，差异仅相对本地上游。两个工作树均未见 Git 锁，保留独有提交、工作区改动与 CRM 开发后端的只读合同挂载。

| 预期与实际路径 | 分支与同名 origin 上游 | HEAD | 领先 / 落后 | 暂存 / 未暂存 / 未跟踪 / 忽略组 |
| --- | --- | --- | --- | --- |
| /data/workspace/X/PowerX/Core/PowerX | develop | 6619cd6e132f1be629a0cbba051c7e9d74092979 | 76 / 0 | 0 / 0 / 0 / 5 |
| /data/worktrees/PowerX/024-ai-engineering-skills | 024-ai-engineering-skills | d708a1c55079404f351d7b28dd7912476dae8fc3 | 2 / 40 | 0 / 23 / 11 / 0 |

在 Home 的 Core 工作树根目录使用 `powerx-home` 预览范围并执行。复验命令覆盖专项和相关消息链路，浏览器依赖 Home 已安装的 Chromium。

```sh
powerx-home --list test -- -count=1 -run '^Test(T012|T008RankingRebind|T010PrivateUsageAndReplay)' ./internal/service/agent_routing ./internal/server/agent/runtime ./internal/server/agent/bootstrap
powerx-home test -- -count=1 -run '^Test(T012|T008RankingRebind|T010PrivateUsageAndReplay)' ./internal/service/agent_routing ./internal/server/agent/runtime ./internal/server/agent/bootstrap
powerx-home --list web-test -- tests/unit/agent/coverage-browser.spec.ts tests/unit/agent/business-reply.spec.ts tests/unit/agent/durable-refresh-connection.spec.ts tests/unit/agent/durableSseReader.spec.ts tests/unit/agent/history-message-meta.spec.ts tests/unit/agent/trace-timeline.spec.ts tests/unit/agent/session-scope-connection.spec.ts tests/unit/agent/requirement-gaps.spec.ts
powerx-home web-test -- tests/unit/agent/coverage-browser.spec.ts tests/unit/agent/business-reply.spec.ts tests/unit/agent/durable-refresh-connection.spec.ts tests/unit/agent/durableSseReader.spec.ts tests/unit/agent/history-message-meta.spec.ts tests/unit/agent/trace-timeline.spec.ts tests/unit/agent/session-scope-connection.spec.ts tests/unit/agent/requirement-gaps.spec.ts
```

| XDocker 任务 | 目录 | 结果 |
| --- | --- | --- |
| `dbb4cc613cc94954a6cd62a502f00088` | `job.07ny8xsi` | 9 个 Go 包定向回归通过 |
| `5c0020fc146448b2a1cf5ac3f7bd4773` | `job.ldldlxs4` | 首轮管理端 55 项通过，浏览器用例被条件跳过，不计为验收 |
| `ae9a378a52454aefb4e4e525882dfd32` | `job.iknhxm7a` | 移除跳过条件后 58 项通过，包含离线 Chromium 组件检查 |
| `9f2fdbe9443e43bfbf0c3b6ba2fb6e00` | `job.clbo92n5` | 补充电商修订与后台任务报告测试，最终 9 包定向回归通过 |
| `4d266d75011c446aa7e0016553f735ad` | `job.e6xfggxf` | 管理端重构检查通过 |
| `8f2da50b80734f29a75865d0c3700d81` | `job.k_sukdyd` | 最终管理端 8 个文件 58 项全部通过，含消息与追踪弹窗联动 |
| `9df52bb90ab447499b976910286068dc` | `job.q1e2asnl` | 最终快照重构检查通过 |

最终快照 SHA-256

- 后端 `1079d5151bd9a4df1dadfa98d21abdc859bd0597771b727a1d81b9a9aa790d1a`
- 管理端 `cf2682c04de6d46a555df63615a19af9b6e43743e3a8b1a00477bb938fe6d4ea`

后端使用进程内数据和模拟插件，检查 E1 改口前后的 4 项与 3 项、有效与缺失的使用证据、撤权、其他租户和其他消息、摘要遭篡改、后台任务与 Root 和普通身份的报告差异。管理端模拟 SSE 断线恢复，确认只恢复一次原运行且没有重发提问。检查四种语言键一致性。浏览器以中文在 1440 × 812 和 375 × 812 两种视口运行真实 MessageItem 和追踪弹窗组件，模拟用户、报告服务及 Nuxt UI 外壳。两种宽度下正文至摘要间距均为 12 像素，无横向溢出，键盘展开、点击收起、撤权隐藏及证据恢复通过。

22:52（上海时间）已核对全部 7 个工作目录和任务控制组退出并回收。未发现本轮残留的测试进程、监听端口、容器挂载或临时卷，数据盘剩余 437 GiB。前序任务按原约定保留的快照未动。

本轮没有全仓回归、发布包、部署或真机验收。完整站点外层导航、追踪独立页、真实插件和浏览器登录态下的联调尚未验证。下一项 T013 先确认各试点可用版本、身份、数据和回退条件，再分场景记录 E1/E2、S1/S2、A1 前三步与对照样本及 W1 的实际结果，区分真实调用和替身。
