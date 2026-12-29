# PowerX Agent Governance

## Core 源码与工作树

- 工作站名用于选择已获准的目标，不能决定项目 ID、身份模式、部署方式或目录。通用工具按[工作站配置](docs/ops/powerx-build.md)读取节点、路径和调度信息，禁止写死私人主机。当前团队只授权 Home Ubuntu（`home-pc-ubuntu`）开发。该站主仓 `/data/workspace/X/PowerX/Core/PowerX` 固定在 `develop`。功能开发使用获准的 `/data/worktrees/PowerX/<任务>`。先读 Home 的全局和项目规则，核对主机、Git 公共目录、`git worktree list --porcelain`、分支、完整 HEAD 及未提交内容。
- Mac 只保留 [SSH 会话入口](scripts/dev/mac-entry/README.md)。公共约定中从 Mac 进入 Core 仓库，指通过 `./remote.sh shell` 进入 Home。先执行 `./remote.sh status`。每次选择任务树时用 `./remote.sh --tree 任务名 status` 确认，再用同一选择执行 `cmd`、`shell` 或 `build`。不要在 Mac 检出、编辑或提交 Core，不从 Mac 发送源码快照。
- 在 Home 实际工作树编辑、审查、提交和合并。使用 [项目构建入口](docs/ops/powerx-build.md) 在 Home 调度测试、构建和打包。连接或目标核对失败时停止。切换分支、建树、推送和部署分别遵守授权范围。

## 开发目标、插件联调和发布

先核对实际工具版本、节点名和主机。`powerx-build dev --target <节点> status` 核对 Core 实例。插件在对应工作站使用已支持该命令的 Framework `px-plugin dev runtime --target <目标> status`，读取 `deploy/<目标>.yaml`。两套目标分别登记，不能互相推断。下方 v3 约定保留 Home 兼容入口，仅适用于对应现场。不得为换名称迁移实例、改登记或绕过调度。

<!-- powerx-home:begin -->
**PowerX Home 联调**　先读[轻量开发与发布约定 v3](docs/ops/powerx-home.md)，核对用户入口、实例归属、挂载和回退。优先复用现有开发服务，只更新获准组件。保留身份和数据，默认不重建镜像、不做全量备份、不升级共享底座。`local` / `delegated` 不决定部署方式。`px-plugin home` 仅用于版本已核验、项目已登记的独立开发入口。未登记时先查原入口，首次接入和新建容器须明确授权，禁止自动追加 `--create`。

**Framework 依赖**　默认核实并锁定各组件最新正式版。仅在 Framework 正在开发且本次插件联调需要未发布改动时，按组件临时引用源码，Go 使用构建期 `replace`。联调结束切回版本锁。核验实际解析和产物，正式交付禁止本地覆盖。
<!-- powerx-home:end -->

处理相关任务前先读 [PowerX 与插件开发及发布规范](docs/ops/home-development-and-release.md)。本节同样适用于通过 `AGENT.md` 进入的任务。

- “更新 Home 的一个功能”默认走开发流程。先查实例用途、归属、版本、挂载和启动副作用。仅在已授权的开发实例切换变更组件的只读产物目录或原生版本路径。不得自动重建镜像、备份整个实例、重装插件、重启无关服务、升级共享底座或部署到 200。
- Home 的标准 Core 仅保留 `powerx-home`，日常开发与联调共用 https://powerx.home.test 。它已登记只读开发挂载，沿用现有账号、租户、插件和 XDocker 网关。禁止为日常更新另建长驻实例或域名。在选定的 Home 工作树中先用 `powerx-home dev status` 核对目标，确认预览范围和数据兼容后用 `powerx-home dev update backend` 或 `powerx-home dev update web-admin`。后端更新会重启托管插件，须确认每个插件的 API 和管理端恢复。检查失败先排查，禁止绕过保护。
- 处理 Core 开发切换前按[托管插件保护](docs/ops/powerx-home-switch.md)核对启用授权、登记及前后端状态。正常新增插件自动参加本次保护，禁止抄录现场值覆盖 `plugins.json` 或 `files.lock`。
- 旧版在线完成隔离构建、峰值空间检查、兼容验证和回退准备。无开发入口、需要首次改挂载、数据风险未排除或缺少可用旧版时，保留现状并报告缺口。不得临时编写全实例切换脚本代替开发入口。涉及迁移、自动删除等必须另按数据变更流程处理。
- 插件 local 身份与部署方式分开。Core 维护制品和安装型插件生命周期，插件联调不得连带更新底座。XDocker 仅管理其运行环境，Core 构建不依赖 XDocker。正式验收撤掉开发挂载，核验固定制品。200 Core 继续使用原生包和 systemd。
- 沿用下文的进程授权规则。切换后核验实际版本、入口、功能回读和未涉及组件。失败按数据兼容性选择恢复方式，报告回退结果。构建通过不得描述为已部署。

## 系列任务进度与阶段交付

- 当用户委托的一系列任务尚未全部完成时，每完成一个任务或交付一个阶段，最终回复必须明确说明：本轮完成了什么、整体还未完成什么，以及接下来优先执行哪一项任务。不得等用户追问后才说明下一步。
- 下一项任务必须具体、可执行，并说明完成标准及必要前置条件；需要用户重启服务、提供配置或完成其他操作时，明确写出所需动作。不得仅列出全部剩余事项，或以“可以继续”“后续完善”等模糊表述代替下一项任务。
- 必须区分源码实现、隔离测试、实际部署、资源接管和运行验收的完成状态；单项完成不得表述为整套任务完成。已有正式任务清单时，阶段进度与下一项任务必须与该清单保持一致。

## Git 分支管理

- 默认在用户当前所在的 Git 分支上进行修改。
- 创建、拆分或切换 Git 分支前，必须先获得用户的明确允许；不得擅自执行。
- 创建独立 worktree、checkout 或使用 detached HEAD 进行开发，同样必须先获得用户的明确允许，不得以隔离任务为由绕过上述规则。

## 调试服务进程管理

- Agent 可以为开发、联调和验收临时启动服务，启动时必须记录进程 PID、启动命令、工作目录及监听端口，明确进程归属。
- 调试结束后、向用户交付前，必须关闭 Agent 自己启动的服务及其子进程，并确认进程已经退出、相关监听端口已经释放。只有用户明确要求保留运行时，才可以继续运行。
- 日常服务由用户自行启动。需要重新编译或重启时，告知用户具体操作，不得在调试结束后遗留临时服务进程。
- 不得擅自关闭或重启用户启动的进程；清理前必须核实 PID 和进程归属。

## Framework delegated Host capability rule

When a Core capability is intentionally consumed by PowerX Framework through a
local Host simulation or a delegated Core binding, it MUST declare both
authorization planes in the same formal platform capability contract:

- An Admin plane, when an admin surface exists: `admin_user` + user JWT + RBAC.
- A service plane: a fixed typed `core_internal` binding with `service_actor`.
- When local Host simulation supports `PX_GATEWAY_API_KEY`, the service binding
  MUST include explicit `api_key` metadata. Core MUST materialize it into an
  `allow_api_key=true`, `api_key_explicit=true` IAM permission and evaluate it
  through published capability + tenant registration + live API-key grant.

Do not use an Admin REST permission as the service grant. Do not grant a broad
`admin_manage` capability merely for a Framework selector; define a
least-privilege `service_read` capability. A `core_internal` capability MUST
use a stable `core://` endpoint, method `INVOKE`, and a typed operation DTO;
it MUST reject arbitrary HTTP method, endpoint, headers, or raw proxy payloads.

Changing this contract is a breaking change: callers using an old free-form
payload must fail explicitly and be migrated to the typed binding. After a
capability change, run `make capability-check`, `make capability-seed`, the
affected API-key/grant tests, and verify `grant-status` for the development
Host API key.

## Plugin-owned API Key permission rule

- Plugin API Key permissions require an explicit, independent service API declaration with a capability ID owned by the publishing plugin. A boolean `allow_api_key` cannot opt an Admin or inferred permission into service access.
- Runtime grants for plugin capabilities MUST match the exact `plugin_id` as well as scope, action, resource type and resource pattern. An empty owner is not a plugin wildcard. Core capability grants keep their existing resource-owner checks.
- Inferred permissions MUST NOT overwrite explicit declarations across capabilities or change their default role grants. Incompatible explicit API Key declarations sharing one permission triple MUST fail before publication; installation/startup sync must enforce the same ownership protection.
- The current plugin API Key declaration contract supports `service_actor` with `resource_scope: tenant`. This is a scoped plugin contract, not a universal requirement for Core capabilities; the same capability may keep a separate Admin permission/binding.
- See `docs/contracts/plugin-api-key-permissions.md` for validation, migration and acceptance boundaries.

## 页面设计与产品体验

- 默认禁止将独立功能区、说明、表单和列表以瀑布式长页连续堆叠。多个独立主题默认采用“左侧纵向 TabView 导航 + 右侧当前内容”；已有顶部分类 Tab 时，各分类内部同样必须按任务分区，不能以顶部 Tab 替代内部信息层次。
- 一次只展示当前分区；切换时保留必要上下文、表单和进行中的任务。列表／表格／时间线等同类内容可以自然滚动，但不能借此堆叠不同任务。文章或用户明确要求连续阅读的页面除外。
- 页面设计必须具备产品思维：先明确目标用户、主要任务和查看／操作流程，再组织功能与信息；不得以“所有功能和元素都已放到页面上”作为完成标准。
- 信息呈现必须有层次。优先展示核心信息、关键状态和主要操作，辅助说明、低频操作及详细数据按需展开，避免同等突出地堆叠所有内容。
- 按照用户的查看逻辑组织“概览 → 分块 → 详情”。可以通过明确的按钮打开弹层、抽屉或详情页，让用户逐层查看，并保留当前操作上下文。
- 对具有独立主题的信息或不同任务阶段，可以使用 TabView 分块呈现；标签名称和默认选中项必须符合用户理解与使用频率，核心信息和主要操作应易于发现，避免为完成同一个任务频繁切换 Tab。
- 使用标题、分组、间距和视觉权重表达主次关系。弹层、Tab 和折叠应服务于阅读与操作效率，避免不必要的嵌套和跳转，也不得隐藏完成当前任务所必需的信息。
- 页面验收必须沿实际用户流程检查：能否快速理解当前状态、找到主要操作、按逻辑查看详情并完成任务；同时保证加载、空数据、失败与成功状态有清晰反馈。

## 异步任务状态与事件推送

- 备份、恢复、导入、导出等异步任务的页面状态必须使用 WebSocket／SSE 推送；轮询仅限临时诊断，不作为常驻方案。不得用 `setInterval` 或递归 `setTimeout` 周期查询任务状态替代推送接入。
- 初次载入、用户手动刷新、收到变更事件和断线重连后的状态同步可以读取接口。连接保活与有上限退避的断线重连不能夹带周期性状态查询；连接异常必须明确反馈，并保留当前任务与表单。
- 恢复涉及 Core 重启或维护切换时，进度必须由独立于业务数据库、插件及业务 worker 的维护执行器通过只读、单任务、限时票据推送。默认复用同一个 PowerX 程序和原端口，通过维护启动模式完成恢复；不得要求用户另外管理常驻协调器、第二实例或另一套端口。不得依赖已停止的业务路由，也不得把票据写入 URL 或浏览器持久存储。
- 后台统一 TaskBus 的阻塞式消费、业务定时调度及任务重试与页面状态轮询分别评审；消费者必须遵守正式 TaskBus 合同，不得自行新增私有轮询队列。
- 验收应检查实际请求记录：无状态变更时不周期请求详情／列表，事件到达能更新，分区切换保留上下文，离开页面或切换登录身份后释放旧连接，维护期间独立进度仍可见。
