# T009 · 商品查询声明与单次执行

**验证层级**　Core、Framework 和电商工作区隔离验收。现有 Home 实例与 0.4.16 安装包未切换。没有发布 SDK、重装插件、修改数据或变更授权。

## 业务验收

沿用同一个 PowerXECommerce 及其原 UUID，两个 Skill 各自使用 prepare、inspect、read 和原有的独立授权。以下输入在合成数据和选择器替身上复验。真实用户会话仍待 T013。

| 输入或条件 | 预期处理 |
| --- | --- |
| 目前我们最新的有多少个商品，给我前十个就行 | 返回获准范围内的总数和最多十件商品。按更新时间倒序，同一时间按内部 ID 升序 |
| 新会话输入「只要总数，不用列出前十件商品」 | 只投影总数。插件单次读取，重复交付不重查。紧接不支持的筛选追问时先澄清，不丢弃条件 |
| 查一下 SPU 编码 PX-DEMO-001 当前是什么状态 | 使用原单品 Skill。须在原文中精确出现完整编码，不能拿前缀代替 |
| 按销量列出前十件商品 | 拒绝用更新时间代替销量 |
| 按评分排序的商品 | 新声明拒绝旧路径可能接受的排序，零插件调用 |
| 列出最近 30 天更新的商品 | 识别为不支持的时间条件。即使旧解析器把 30 当成超限件数，也不执行 |
| 安装、执行文件、Skill、Prepare 或 Inspect 版本不一致 | 拒绝派发，不降级到其他版本。旧单品 0.4.15 仍保留独立合同 |

## 如何维护

1. 电商在两个相应的 `skills/spu-*-query/` 目录各放一份 `query-policy.v1.json`。对照 [列表声明](../../backend/internal/contract/spustatus/spu-list.query.json)与[单品声明](../../backend/internal/contract/spustatus/spu-status.query.json)。语义限于授权范围、查询方式、输入、排序、筛选、允许输出和限制。声明不能提供执行地址、授权结论或可执行表达式。
2. Framework 通过 `PluginSkillManifest.ReviewQueryPolicy` 校验含输入、输出 Schema 的完整清单。由审核方另行传入文件 SHA-256。SDK 校验清单、动作绑定和字段引用，保留原有登记载荷。旧版同步样本缺少输出时须读取目录中的输出 Schema。此函数是独立审核入口，不会自动安装或同步新规则。
3. Core [核对固定声明](../../backend/internal/contract/spustatus/query.go)与既有 Skill 文件、Schema 和配置。原 0.4.16 安装包没有附加文件，使用同版本内置副本。包内若提供声明，必须与审核副本逐字节一致。新内容须重新评审、更新版本与摘要。执行时不接受客户端传入任意声明。
4. [规划阶段](../../backend/internal/service/agent_routing/query_policy.go)在一份已授权候选和输入上运行两个纯判断，比较参数、缺参、仅总数和拒绝原因。相同则使用声明结果。新声明更严格时拒绝，两个拒绝原因不同的时间窗口按不支持处理。其余差异一律暂停。保留旧判断作为保护，未开启绕开它的独立执行路径。
5. 计划私有记录保存声明摘要和比较结论，沿用任务摘要。派发前再次核对安装、程序、Skill、检查能力和当前权限。只有一条真实业务执行路径，既有两次准备和检查分别发生在规划及派发前。公开结果不显示审核信息。旧版在途 0.4.16 计划缺少声明摘要时不能直接续跑，切换前须处理在途任务，避免重投。

本次只迁移查询条件和返回字段的适用性判断。口语数量、分页、时间范围及商品编码边界仍由 Core 解析。声明的排除词按字面匹配，未验证任意自然语言的完整识别。现有商品结果和权限检查继续生效。是否有回执证明某个条件实际参与了结果，交给 T010 验证。

## 隔离复验

- Core 在 Mac 原工作区发起下列命令。Home 使用模拟插件传输、进程内测试存储与合成数据。覆盖[声明漂移](../../backend/internal/contract/spustatus/query_test.go)、[双判断](../../backend/internal/service/agent_routing/query_policy_test.go)和[原智能体升级、补码与重放](../../backend/internal/server/agent/bootstrap/spu_list_test.go)。
- 电商在 Mac 现有 `release/ecommerce-0.4.16` 工作树发起 Home 快照任务。保持原有 Framework v0.0.30 锁定，无本地替换。未做依赖升级或最新版本认定。该工作树缺少 `docs/ops/powerx-home.md`，按照 Core 原文执行，Home 上电商主仓和 Framework 的相应文件与 Home Core 相同。
- Framework 在 Home 现有 `025-framework-business-regression` 目录使用 XDocker 工作站调度。两仓校验文件摘要相同，SDK 通过合成清单验证。各入口分开测试，尚未用新 SDK 打包真实电商插件。

```sh
# Core
powerx-home test -- -count=1 -run '^(TestT009.*|TestQueryPolicy.*|TestT008.*|TestT007.*|TestBusiness.*|TestSPU.*|TestResolver.*|TestStaticActionAndTextReadSameBusinessRow|TestConditionsConfirmationUnknownAndReplay|TestConcurrentPlanningAndExecutionDoNotReplay|TestInputAmbiguityAndForgedSelections|TestQueuedTaskRevalidatesLiveAuthority|TestPublicationPreservesPreviousBindingAndPins|TestConcurrentPublicationCASAndOwnership|TestRebindPluginInstallationRequiresExplicitDisabledSource|TestPluginAgentMultipleRoutesFilterUnavailableTarget|TestScenarios|TestUntrustedReferences|TestRejectInvalidContracts|TestClosedJudgments|TestBoundsAndOrder|TestOptionalAndConditional|TestDecimalAndInputLimits|TestVerificationShapeOnly)$' ./pkg/corex/agent/requirements/... ./internal/contract/spustatus ./internal/service/agent_routing ./internal/service/agent_routing/spustatus ./internal/server/agent/runtime ./internal/server/agent/bootstrap

# 电商
xdocker-build run --project com.powerx.plugin.ecommerce --kind test -- bash -ec 'f=backend/internal/services/admin/payments/locales/credentials.json
src=/data/workspace/X/PowerX/Core/Plugins/com.powerx.plugin.ecommerce/$f
test "$(realpath -e "$src")" = "$src"
test ! -e "$f"
test ! -L "$f"
install -Dm400 "$src" "$f"
echo "60dd6feaf86a9aa869df5ddf572b3239ca038f0b77b89e5121fe1d26fb913af7  $f" | sha256sum -c -
cd backend; export GOWORK=off; go list -mod=readonly -m -f "{{.Version}} {{if .Replace}}replaced{{end}}" github.com/ArtisanCloud/PowerXPlugin/framework/backend/go; go test -count=1 -mod=readonly -run "^TestSPU" ./internal/transport/http/plugin/skills ./internal/router'

# Framework
python3 -IB /data/workspace/X/XDocker/scripts/workstation-run.py --project PowerXPlugin --kind build --source ssh -- bash -eu -c '
echo "job=$XDOCKER_JOB_ID"
export GOCACHE=/data/runtime/home-build-1000/go-cache GOWORK=off
cd framework/backend/go
go test -count=1 -mod=readonly ./runtime/skills/...
'
```

## 版本与结果

2026-12-26，在 Home Ubuntu 隔离执行。未提交或推送。Core 与 Framework 含其他开发差异，不能直接作为发布产物。

| 项目 | 工作区基线 | 核对结果 |
| --- | --- | --- |
| Core · 024-ai-engineering-skills | `ecb395186b04f4529464dbe59dd172ddd8ce3183` | 最终快照 `9c63632a3ee93023fd60353618d4587bfb1edbb50468625ec4da5fc59fb0a478` |
| 电商 · release/ecommerce-0.4.16 | `0f1d70b971666d0c79af14d2d5dd83695f8dd643` | 工作区快照 `3d5b85257f64cf0fa21c14dd427e60cdee4ded61136b6742cabd9f05a756717b` |
| Framework · 025-framework-business-regression | `008197243a50bccbe0b1b65b10d74f852ae09101` | 校验器 `713530ead40172a2f7d1d9024e58e8445d566857b601a00cdeda1c46cb0fe126` |

列表声明 SHA-256 为 `e020bb4baa9400e6bf3fa1582189a96898f71f22c2c9b93a5a46d8bd52d267e9`。状态声明为 `296b93fe603ab44cdce22a84f3d81b6209c5bfae5b4c0f69b31b8a49a65d61ef`。两份 Skill 的原说明与四份 Schema 均和 Core 的 0.4.16 样本一致。

| XDocker 任务号 | 工具目录 | 内容 |
| --- | --- | --- |
| `3a2ffda816fc462c8c1fc76c94ae934f` | `job.nd2xnosl` | 电商原始清单和声明测试通过 |
| `e84bad0d03e0499c86da6e18cec3eca0` | 复用 Framework 仓库 | SDK 与声明校验测试通过 |
| `af15408da574485a91c1b152fa05379f` | `job.254z_yud` | Core 七包既有回归通过 |
| `a3352c21bb7344dc9b2e324ea97c9391` | `job.or25fxp1` | 新增用例发现 30 天误读为件数，两种拒绝原因冲突，已修正 |
| `1b4dd974cc8e43eba4ac6268f9fd9dea` | `job.nzp0etpe` | 30 天用例通过。发现接着旧筛选问总数先进入澄清，补充分会话与连续追问两种断言 |
| `cdc7bf2a5f414082916e486baf66d2dc` | `job.u9a_stuc` | 最终七包定向回归通过，包含 T007～T009、SPU、执行与撤权测试 |
| `c7b34227d84f4846aeedd3b4f9fce017` | `job.eoro6uwg` | 电商 Skill 通过。快照按文件名过滤了内嵌翻译，路由包未编译 |
| `3b108f2f0c1847ef84d8364e32a05ac7` | `job.50rnwd4d` | 补齐已核对的同版翻译后，电商 Skill 和本地、委托两种模式的路由测试通过 |

电商路由测试的额外输入为支付模块的四条中英文提示。Mac 工作树已跟踪的 `backend/internal/services/admin/payments/locales/credentials.json` 与 Home 同项目文件的 SHA-256 都为 `60dd6feaf86a9aa869df5ddf572b3239ca038f0b77b89e5121fe1d26fb913af7`。文件仅在本次 Home 隔离目录内补入，未改快照过滤配置。命令中的额外校验避免混用其他翻译文件。

14:09（上海时间）只读核对 Home，Core 工作树路径、分支、HEAD、上游引用及改动数与 [T007 盘点](requirement-intake-acceptance.md#工作区与结果)相同，主仓与任务树角色仍互换。未修改这两棵树或 CRM 的只读 gRPC 挂载。Framework 主仓 `/data/workspace/X/PowerX/Core/Plugins/PowerXPlugin` 开始时相对本地 origin/025-framework-business-regression 领先 6、落后 0，暂存 0、未暂存 447、未跟踪 325。本轮仅新增四个 Go 文件。其 Python SDK 工作树 `/data/worktrees/PowerXPlugin/python-plugin-sdk-20261216` 保持 `feat/python-plugin-sdk-20261216` 的 `1f9bd38a55b18b25fa067159aa650d5d91a4e0b5`，无上游和未提交改动。未刷新远端。使用 Mac 已登记的电商工作树 `/Users/michaelhu/.codex/worktrees/com.powerx.plugin.ecommerce/spu-list-0.4.16`，无上游，本轮从干净状态仅新增两份声明和一份测试。

14:22 核对八个任务控制组均已退出，四处成功快照目录已回收，未见本轮测试进程、监听端口、容器挂载或临时卷。数据盘剩余 413 GiB。三处失败快照按 XDocker 保留规则暂留，属主均为 `michael`，未见打开文件、锁或服务引用，临时和输出目录为空。

| 路径 | 占用 | 用途 |
| --- | --- | --- |
| `/data/runtime/home-build-1000/job.or25fxp1` | 40 MiB | 保留时间窗口对照失败记录 |
| `/data/runtime/home-build-1000/job.nzp0etpe` | 40 MiB | 保留连续追问断言失败记录 |
| `/data/runtime/home-build-1000/job.eoro6uwg` | 25 MiB | 保留缺嵌入文件的编译记录 |

PowerX T009 维护者于 2026-12-27 14:45（上海时间）后在「目录体检」按任务号复核保留期、引用和占用，到期且无保留需要后回收。
