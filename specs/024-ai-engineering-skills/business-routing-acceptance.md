# 业务任务分发 · Core 与 Framework 隔离验收

2026-12-18 在 `home-pc-ubuntu` 完成 [Phase 26 的 T210～T219](tasks.md#business-routing) 隔离验收。下文分别记录 Core 实现与构建、[Framework 021 双模式联测](#framework-021)和[两款原生插件的生命周期](#routing-live)。未切换共享运行实例。后续共享开发库的变更另见 [Home 限定迁移记录](business-routing-home.md)。

## 可复核的源码与范围

在 `024-ai-engineering-skills` 上从 `2e0d49435dddf0ba359e019cd0529809a4a5cafa` 继续开发。T210～T217 的后端代码为 `43d7ce7b985bd57ddc272fedd50ef9a9a0bbe768`。下表的 SHA-256 由 Home 隔离工具记录，均为源码快照标识。未生成或保留发布包。

| 验证对象 | 来源 | 快照 SHA-256 |
| --- | --- | --- |
| 后端测试及 Linux 构建 | `43d7ce7b`，3,923 个文件 | `2252218907b639afbf2c9c177c7d5be7d6756b88f9cb3d3705d2e1e6f325033f` |
| 前端单测 | `483102a2f719c1241bb78f93a10ee2524b28fb90` | `618b39ef0c29aa9d703a8e2c1fbc4646c1b0edc6a10c570e4d6738761856d840` |
| 前端浏览器与构建 | `37d487f393fa6204f721d0521c66b77c2a18ca64`，758 个文件 | `618b39ef0c29aa9d703a8e2c1fbc4646c1b0edc6a10c570e4d6738761856d840` |

前端目录从 `37d487f3` 到 `43d7ce7b` 无差异。验证时用 `home-build --ref` 提取已提交源码，排除工作区内其他改动。后端仓库级验证从同一提交额外提取[合同原文](contracts/business-routing-contract.md)、三份路由 JSON Schema、[会话 OpenAPI](../007-integration-gateway-and-mcp/contracts/agent-session.http-openapi.yaml)、`make_files/dev.mk` 和 `make_files/capability.mk`，按相对路径排序后对 `sha256sum` 清单再求 SHA-256，结果为 `e36d4caef60f36d7d70ab15a31fe550f9396094036a6b0e23d19a01b8a1544f9`。前端单测从对应提交额外提取[公开的 V5 固定样本](contracts/tool-evidence-cases.json)。

## 路由和回执

- **T210～T213** 的 Schema 正反例、授权差异、任务级审批、幂等发布、并发冲突和回滚已纳入复验。各阶段快照见[任务记录](tasks.md#business-routing)。授权差异使用隔离样本，运行租户的预检结果见 [Home 记录](business-routing-home.md)。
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

## T210～T217 的 Home 运行边界与交接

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

<a id="framework-021"></a>

## T218 · Framework 021 合同与隔离联测

2026-12-18 在 `home-pc-ubuntu` 复验。Core 使用 `5a9f427e71ad3390deacfc933b5920149f1d948c`，后端快照与上表 `43d7ce7b` 相同。PowerXPlugin 的 `025-framework-business-regression` 分支使用 SDK 提交 `013bf70ffb257c6bb866802e61ab9b156b742585`，SDK 文件清单 SHA-256 为 `f35b266557b6a95bb4a16823c88a7f5e6158a0c14d9202edfe35bca45bb1c8b5`。该仓库的 `c5ef51c9a72bd9a75ff1a8b43ed2fb7e5722e9c4` 只补文档，`tests/acceptance/agent-routing/README.md` 逐组列出合成调用号、Trace 和回执引用。

复验时在 Home 的 Core 工作树运行 `powerx-build doctor`，用下列 `--list` 命令核对快照再提交任务。脚本在 Home 独立目录读取固定 SDK 与夹具，通过 XDocker 工作站调度一次，不使用两个仓库的未提交改动。

```sh
core_ref=5a9f427e71ad3390deacfc933b5920149f1d948c
framework_ref=013bf70ffb257c6bb866802e61ab9b156b742585
xdocker-build run --project PowerX --kind build --dir backend --ref "$core_ref" --list
xdocker-build run --project PowerX --kind build --dir backend --ref "$core_ref" -- bash --noprofile --norc -euc '
  set -o pipefail
  repo=/data/workspace/X/PowerX/Core/Plugins/PowerXPlugin
  git -C "$repo" show "$1:tests/acceptance/agent-routing/run-core-024.sh" > "$TMPDIR/run-core-024.sh"
  bash "$TMPDIR/run-core-024.sh" "$repo" "$1"
' t218 "$framework_ref"
```

| 核对项 | 结果 |
| --- | --- |
| 定义及注册主体 | 三份 Schema 与 Core 原件一致。宿主核准安装、Agent 和摘要后注入管理适配器。服务主体直接发布遭拒。重复同步仅由适配器发布一次 |
| 会话与 STS | 经 Core 的 STS 交换与 JWT 中间件执行会话请求。撤销调用权限后仍能回读及取消已完成的调用，新调用返回 403。停用凭据后读取返回 403 |
| 两个入口 | local 与 delegated 各自验证同插件和供应商目标，分别走原会话执行和 031 持久化调度，共 8 组通过。每组同一轮文本重放只有 1 个调用，按钮另读 1 次，合计 2 次业务查询和 2 张不同的有效回执 |
| 执行前复核 | 每组分别模拟租户注册停用、授权归属错误、能力版本漂移、卸载、租户覆盖停用再恢复、绑定停用再恢复及 Agent 授权撤销。七次均为 `routing.revoked`，新增读取 0 次 |
| 修订与恢复 | 管理调用将路由修订从 1 升至 2 再回到 1，原修订 UUID 恢复，绑定代次 5，租户覆盖代次 2。四个持久化组合各收到 10 个事件，裁剪后按原调用快照恢复，结构化报告与历史一致 |
| SDK 复核 | 七个包竞态检查和 `go vet` 通过，281 个测试及子测试成功，无跳过。45 秒模糊测试执行 1,262,224 次，无失败输入 |

联测调度号 `aa656b1f2a6848e5847ae09d4059a778`，路径 `/data/runtime/home-build-1000/job.FZqgZdjq`。测试程序 `bootstrap.test` 在临时 Core 的 `backend/internal/server/agent/bootstrap` 运行，PID 3073254，内存 Redis 替身使用回环端口 46001、39561、44351、42149。连同开发期间有回执的 18 个隔离目录、3 个已记录的模拟进程和 12 个端口均已核对，目录已回收，进程已退出，监听已释放。没有相关锁、可见文件引用、服务、容器挂载或临时卷。核对时 `/data` 可用 459 GiB。

**隔离边界**　单测中的 local 使用本地适配器，delegated 使用进程 STS。跨仓两种模式均注入同一个经过鉴权的进程内 Core。测试使用 SQLite、内存 Redis、固定模型输出和受控的样品执行器。没有对外暴露插件路由发布、按钮传输或授予管理权。未更改 Skeleton 页面代理、运行数据库、插件安装和租户授权。标准 Home 前后端仍为 `image-c748e80ae3f8`，均无上一开发版本。

<a id="routing-live"></a>

## T219 · 两款专用原生插件的隔离验收

2026-12-18，`home-pc-ubuntu`，执行用户 `michael`（UID 1000）。本轮获准的范围是两款验收插件、同时最多两个进程及两个回环端口，使用合成租户和内存 SQLite。标准 Home 的三个托管插件没有参与。可按[隔离复验步骤](quickstart.md#routing-native)重跑。

### 版本和实测边界

Core 及两款验收插件都从 `dd548bfdd803f7b0d850bf3bca288a1a2a1e26ca` 构建。Home 的 3,929 个后端文件清单 SHA-256 为 `a97e3da7bf821d6653150f2cfc59fe685f160331daaa47d1ffb2e8751bbedc1e`。另取同一提交的合同原文和三份 JSON Schema，按路径排序的 `sha256sum` 清单摘要为 `de48d2dfe4ef8e172bb5f40ca15438ebfa3630d924b24a98e80af3df71102e6c`。调度号 `6570f8b9339f4b4ab4db1dddb2d67c76`，工作目录 `/data/runtime/home-build-1000/job.jc27Bgx7/src/backend`。运行时间为 06:35:10 至 06:39:07 UTC。

| 插件 | 版本 | 压缩包字节数 | tar.gz SHA-256 |
| --- | --- | ---: | --- |
| `com.example.craft` | 1.0.0 | 3383716 | `0466b32df39b6806802df94eef152890dbbcef52815922a65387d1b61761ce68` |
| `com.example.craft` | 2.0.0 | 3383715 | `e3e425d69eae68f6ff1a23e214ee3e3694593693da4d3878c2017abf4a805202` |
| `com.example.supplier` | 1.0.0 | 3383723 | `1e3b81d6ca90dd941f58abaebad8f7884a8f5dba8e8b9637d3c58eabfc80b05f` |
| `com.example.supplier` | 2.0.0 | 3383729 | `4c324fe4d0d4f091f25f68b421fb832224a133f5781649bfddff0d82beb928ba` |

两个发布者为 `publisher-craft` 和 `publisher-supplier`。两款插件使用同一份[原生插件代码](../../backend/internal/infra/plugin/manager/testdata/business_routing/main.go)按插件身份和版本分别编译。工作区定向复验与固定提交复验逐一比对，四个包及其可执行文件的摘要均与各自上轮结果一致。Core 校验包的 SHA-256 并解压后，用例通过插件管理器调用 `InstallFromFile`、`Disable`、`Enable`、`Upgrade` 和 `Uninstall`。逐次核对安装目录、`/proc/<pid>/exe` 和宿主固定的执行文件摘要。以同一批不可变 v1 压缩包回滚，产生新安装修订。卸载为逻辑卸载，随后回收整个隔离目录。

- **实际执行**　[插件生命周期用例](../../backend/internal/infra/plugin/manager/business_routing_lifecycle_test.go)使用真实插件管理器、监督进程和回环 HTTP。两个插件在监听前将样品库设为只读，用数据库变更计数检查业务写入，另行写入回执。Core 实际执行 STS 交换与签名校验、租户启停及活跃实例检查、内部注册、决策、精确授权、能力分发、回执校验与审计。每笔读取按原请求、计划和操作号交叉核对插件回执、任务、操作及 Trace。
- **测试提供**　[隔离宿主](../../backend/internal/infra/plugin/manager/routing_host_acceptance_test.go)准备租户、Agent、授权和注册样本。管理器完成安装后，将成功记录写入内存库。卸载回调在内存库停用授权和注册。确定性选择器替代外部模型，内部动作通过 `DecodeAction`，四个固定的类型化能力只映射到已校验的测试进程。没有开放通用 HTTP 转发或新的插件管理接口。
- **范围外**　未测试真实市场下载和签名、生产安装队列、真实卸载权限同步、PostgreSQL 迁移、外部模型、线上插件或公开按钮传输。031 与 Framework 的测试使用此前的隔离夹具，和本节原生插件结果分别计数。

### 回执和拒绝

| 阶段 | 绑定代次 | 样品结果 | 同源读取 | 跨插件读取 | 重放新增读取 | 业务写入 |
| --- | ---: | --- | ---: | ---: | ---: | ---: |
| 初装 1.0.0 | 1 | `pending` | 2 | 2 | 0 | 0 |
| 原安装停用后重新启用 | 1 | `pending` | 2 | 2 | 0 | 0 |
| 升级 2.0.0 | 3 | `ready` | 2 | 2 | 0 | 0 |
| 原包回滚 1.0.0 | 5 | `pending` | 2 | 2 | 0 | 0 |

每个目标各运行一次文本查询和一次动作，逐次重放。共核对 16 个独立操作、16 张回执、52 次对象检查和 68 条完成的能力审计记录。升级和回滚时先替换供应商，核对仅目标变化就能阻止旧调用。来源换版后，原绑定停用，管理员按[安装交接](../../docs/guides/develop/agent-business-routing.md#routing-rebind)显式重新绑定。受管 Agent、四条 Agent 授权的 UUID、调用方 STS 的四项权限及租户覆盖 UUID 均未改变，覆盖代次始终为 1。

| 拒绝条件 | 次数 | 原因 | 新增业务读取 |
| --- | ---: | --- | ---: |
| 目标租户实例停用、停用后再启用 | 2 | `routing.revoked` | 0 |
| 同插件未获授权的 Agent | 1 | `routing.unavailable` | 0 |
| 其他租户的测试样品 | 1 | `routing.object_denied` | 0 |
| 错误或空发布者、撤销读取或检查权限、停用租户注册 | 5 | `routing.revoked` | 0 |
| 来源和目标分别停用、重新启用 | 4 | `routing.revoked` | 0 |
| 升级和回滚时分别更换目标、更换来源、交接绑定 | 6 | `routing.revoked` | 0 |
| 卸载目标、卸载来源 | 2 | `routing.revoked` | 0 |

此外，错误归档摘要、错误发布者和错误执行文件摘要均遭拒。四次替换、两次卸载先验证活跃租户阻止操作并保留原进程，再在测试租户完成停用。服务主体不能直接发布或交接绑定。正常卸载后两款插件均从注册表移除，测试回调分别停用两条授权和两条注册。

### 回归与构建

修复前，进程重新启用及仅租户实例停用均曾让旧请求返回 `routing.receipt_verified`。同版本下安装修订不符也曾通过来源检查。修复后，来源、目标及辅助能力在规划和执行时均按当前安装与启用身份复核。即使变化只涉及判断器未选中的分支，旧任务也不能使用原审批或继续对账。更新租户凭据记录也会使旧任务失效。

- Go 1.26.7，固定提交的 7 个包通过 `-race -vet=all -count=1`。合同及路由 31 个顶层用例、148 个子用例，插件管理与启动装配 15 个顶层用例、10 个子用例，能力和同步／Worker 14 个顶层用例、26 个子用例。另有 1 个显式启用的原生生命周期用例。合计 61 个顶层用例和 184 个子用例通过，无跳过。18 个 Go 文件的 `gofmt` 及相关包的 `go vet` 通过。
- Core 同一后端快照与 Framework `c5ef51c9a72bd9a75ff1a8b43ed2fb7e5722e9c4` 重新联测。SDK 的七包竞态和静态检查通过，双模式八组通过，四组持久化场景从快照恢复。调度号 `7088081b5fea49aaa24eb4df2cc1df95`，目录 `/data/runtime/home-build-1000/job.sTao4UIj/`。两个仓库的未提交改动均未进入联测。
- `powerx-home build dd548bfdd803f7b0d850bf3bca288a1a2a1e26ca` 在 `/data/runtime/home-build-1000/job.xbwkdsqK/` 使用同一提交完成 Linux amd64 静态构建。ELF Build ID 为 `a27296411d813ec410de4116bd8c2d01add458a0`。`powerx` 的 SHA-256 为 `9fe62a2db1d9430a61e6328ba6fd78332e3800ebbdf6bd2b0a9d2383349f0104`，`powerx.build.json` 为 `2a2e857d6a2290012081278a85c31c47f9c059ecbec996864a68c1eff9fd64d7`。两项清单核验均通过。该构建入口尚未接入 XDocker，已在联测结束后单独运行。

### 归档与收尾

Home 受限归档目录为 `/data/backups/migrations/PowerX/20261218-065010-T219-routing/`，备份调度号 `262be78f4fd84928a426d520684e5bde`。`business-routing-t219.json` 保存 74 条脱敏事件及核验记录，SHA-256 为 `3fc04740d7e583ebf1d667164ded828b6360efba762dcb64bb4c4ce6db22db12`。在该目录回读并执行 `sha256sum -c SHA256SUMS` 已通过。归档中的租户、授权和调用标识只对应本次隔离样本。

共核对 12 个隔离目录、28 次原生插件启动和 1 个跨仓联测进程、32 个回环端口（插件 28 个、联测 4 个）。目录均已回收，进程已退出，各端口已释放。未发现相关锁、可见文件引用、容器挂载、临时卷或 systemd 引用。插件验收未连续测量磁盘峰值。单独构建 Core 时临时目录曾占用 2.4 GiB，构建后已回收。保留工具管理的共享缓存，收尾时 `/data` 可用 438 GiB。

T219 隔离验收结束时，`powerx-home dev status` 显示标准 Home 前后端为 `image-c748e80ae3f8`，均无上一开发版本。原有三个托管插件的 PID 未变。T219 隔离验收阶段没有写入运行数据库、调整共享授权、切换实例、制作正式发布包或部署到 200。后续的[共享库结构增量](business-routing-home.md)和[开发版前后端更新](business-routing-home-update.md)单独记录。
