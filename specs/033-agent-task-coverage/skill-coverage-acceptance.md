# T004 · 从插件目录包到租户修订

**2026-12-26 · 隔离验收**　范围为[定义合同 v1](contracts/skill-coverage-v1.md)。两仓使用同一份[合成库存样例](../../backend/internal/service/skills/testdata/skill_coverage_v1.json)，各自测试传输边界，未通过真实网络串联运行实例。无业务数据、真实模型或浏览器参与。

## 如何判定通过

| 位置 | 验证内容 |
| --- | --- |
| Framework SDK 与 Skeleton | `TestSkillCoverageDirectorySync` 在测试目录写入 `SKILL.md` 和文件式输入 Schema，加载后通过真实同步客户端发给进程内 HTTP 替身。逐项比对输出，缺摘要确认、输入丢失、单位漂移均返回错误 |
| 模板与旧包 | 原有 `skills/template` 仍可加载，保留动作、Prepare 和状态合同。Skeleton 注册测试检查身份重写和 Prepare，CLI 渲染生成项目。脚手架与 CLI 内嵌模板的加载器、注册、同步三个文件逐一一致 |
| [同步请求和回读](../../backend/internal/transport/http/admin/skills/skill_coverage_test.go) | Gin 进程内请求进入现有同步处理器。登记和重复同步都确认同一摘要，缺字段返回 400，同版本伪装成旧包返回 409，原记录仍可读。回归现有电商 SPU 同步用例 |
| [租户修订与制品](../../backend/internal/service/skills/skill_coverage_test.go) | 真实服务与 SQLite 内存库核验精确登记版本、来源、说明草稿、审核后修订、打包、发布、回读及绑定。解压内存制品的 `powerx/definition.json` 与修订逐字段相同，三个阶段均拒绝依赖或摘要丢失 |
| 可运行边界 | 缺程序版本证明时拒绝发布。成功分支用测试替身核对实现摘要和注册版本，未安装真实库存工具。旧注册表执行入口拒绝绕过租户发布。规则等引用尚未解析时保留草稿 |
| [声明正反例](../../backend/pkg/corex/agent/requirements/skillcontract/contract_test.go) | 数值、枚举、前序依赖、适用条件、重复选项、倒置范围和旧包。两仓校验器和测试文件的 SHA-256 分别相同 |

## 执行位置与来源

- Core 在 Mac 的 `024-ai-engineering-skills` 工作区编辑，基线 `ecb395186b04f4529464dbe59dd172ddd8ce3183`。`powerx-home test` 在 Home Ubuntu 构建、执行，使用工作区快照。包含其他开发差异，未做发布打包。
- Framework 在 Home 的 `/data/workspace/X/PowerX/Core/Plugins/PowerXPlugin` 现有 `025-framework-business-regression` 工作区编辑，基线 `008197243a50bccbe0b1b65b10d74f852ae09101`。通过工作站 `build` 调度，在同一源码树使用测试进程、临时目录和模拟传输。Skeleton 沿用现有 `go.mod` 的本地 Framework 引用，未变更依赖锁。注册路由原有改动保留。
- 两份 `contract.go` 的 SHA-256 均为 `c697e8322eefac02ad964f37105f396db703f953a08e662614e43cdbc0612fcc`。两份 `contract_test.go` 均为 `bc361a6d8bc62db4a699d9d58783466b6d80bdda7a02815261a988b16968af1f`。

### 复验命令

在 Core 工作区使用项目入口。排除需要私有环境和真实模型的 Ollama 场景。

```sh
powerx-home test -- -count=1 -run 'Test(SPUStatusPluginRegistrySync|InvokeService_|ImportDraft|SkillCoverage|ValidatePluginRegistry|DefinitionService_|Dependency|PackagePublisher|ImportPluginPublished|Scenarios|UntrustedReferences|RejectInvalidContracts|ClosedJudgments|BoundsAndOrder|OptionalAndConditional|DecimalAndInputLimits|VerificationShapeOnly)' ./pkg/corex/agent/requirements/... ./internal/service/skills ./internal/transport/http/admin/skills
```

在 Home 的 Framework 工作区复验，沿用一个工作站调度任务。

```sh
python3 -IB /data/workspace/X/XDocker/scripts/workstation-run.py --project PowerXPlugin --kind build --source ssh -- bash -eu -c '
echo "job=$XDOCKER_JOB_ID"
export GOCACHE=/data/runtime/home-build-1000/go-cache GOWORK=off
cd framework/backend/go
go test -count=1 -mod=readonly ./runtime/skills/...
cd ../../../skeleton/backend/go-gin
go test -mod=readonly -count=1 -run "TestLocalRegistration|TestValidateTemplateSkill|TestSkillCoverage|TestLoadTemplatePackageKeepsStateContract" ./internal/skills ./internal/integrations/gateway ./internal/transport/http/plugin/agent_registry
cd ../../../tools/cli
go test -mod=readonly -count=1 -run "^TestGeneratedNuxtUsesBridgeV2$" ./internal/templates
'
```

## 调度记录和收尾

| 项目 | 调度号 | 结果 |
| --- | --- | --- |
| Core 初次验证 | `d88825f2db24443db53729a816ffbb24` | 合成工具没有程序版本证明，按预期安全策略被拒。后续测试拆开拒绝与模拟成功两个分支 |
| Core 定向回归 | `5f382fac4d5b46039866d2c4bbae0f1c` | 通过，`job.s33aktuf` 已回收 |
| Framework 前两次验证 | `a54add44d4714c05ba0974ef41e4ac03`、`dd8c198c1ceb4658af0bb2a27be27ae8` | 目录和同步通过，第二轮增加注册和模板渲染 |
| Core 最终回归 | `935b7b04d4364293bf5342c066e4c0db` | 4 包通过，`job.t558522a` 已回收 |
| Framework 最终回归 | `4460d069427748b8bc19abafee593c39` | SDK 两包、Skeleton 三包与 CLI 模板共 6 包通过 |

Core 最终后端快照 SHA-256 为 `fa2af6717399149b410c63ff034e3ee8cc8276eb630d75e0d1322c6f29f32522`。Framework 直接使用 Home 工作区。按 SDK 清单、校验器、共享合同与测试、Skeleton 网关测试、三个组件各自的 Skeleton 和两份模板顺序计算 14 个文件的 `sha256sum` 清单，复验前后清单 SHA-256 为 `b0cc18424bf2e74d2b3e72424da8eebedda62895bead7f62ff084be871677de0`。全部调度作用域已退出。

首次失败现场由 XDocker 按失败保留期管理。绝对路径为 `/data/runtime/home-build-1000/job.3o0pd5gh`，属主 `michael`，占用约 39 MiB。已核对任务回执、控制组、打开文件、锁、服务引用与容器挂载。输出和临时目录为空。由 PowerX T004 维护者在 2026-12-27 11:10（上海时间）后通过「目录体检」按任务号复查，满足保留期且无占用时回收。未清理历史任务或共享缓存。

本轮没有新增常驻服务、监听端口、容器、数据库实例或部署制品。未发布 SDK，未改电商等业务插件和运行实例。后续 [T005](workflow-skill-acceptance.md) 已完成 W1 旧路径复现和双入口隔离验收。
