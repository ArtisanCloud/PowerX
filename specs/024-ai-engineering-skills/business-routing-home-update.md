# Home 业务分发开发版验收

2026-12-18 21:52（北京时间）在 `home-pc-ubuntu` 的 [标准 Home](https://powerx.home.test/settings/ai/agents) 复核。**Core 已运行含业务分发的代码，尚无可供真实会话调用的业务路由。** 三款托管插件均已恢复。沿用原租户、授权和数据库，未重装插件、更新镜像、制作正式包或部署到 200。

## 当前可见的结果

| 检查 | 实测结果 |
| --- | --- |
| Mac 经 VPN 直连 | 智能体设置、[模型设置](https://powerx.home.test/settings/ai?view=protocols&modality=image)和登录页的 HTTPS 请求均返回 200。未登录访问智能体、可授予能力、审批、会话、模型连接及绑定六个接口均返回 401 |
| Home 入口 | 产品、安装状态、前端指纹与登录页均返回 200。实际返回的脚本的 SHA-256 与发布目录一致。智能体授权页、模型协议页和四种语言的资源已核对 |
| 托管插件 | Base 0.1.8、AI Craft 0.1.82、电商 0.4.14 各自的 API 和管理端均返回 200。六个子进程在最后一次前端切换前后未变 |
| 数据库 | [迁移](business-routing-home.md)新增的七张表、28 个表索引和三个审批字段均在。核对 24 组数据库记录的数量与选定字段摘要、9 项活动及状态计数，切换前后一致，含账号、权限、插件安装、能力、审批和路由绑定 |
| 实际可用范围 | 5 个活跃智能体中没有插件托管的智能体，12 条有效 Skill 绑定。1,266 条已发布能力中有 0 条声明 `policy.business_routing`，Agent 能力授权和路由绑定均为 0。没有用真实用户数据发起推理、调用插件业务或修改授权 |

## 开发版本与回退

| 组件 | 验收时运行 | 登记的上一版 | 运行目录占用字节，当前／上一版 |
| --- | --- | --- | --- |
| 后端 | `dev-b25de7367c83-621c6b2f` | `dev-d37dd256c7d6-13aace89` | 84,217,856 ／ 84,197,376 |
| 管理端 | `dev-0befb8449764-4a39c743` | `dev-389bbed0826d-65b63401` | 20,758,528 ／ 20,758,528 |

1. 初始两端均为 `image-c748e80ae3f8`。Mac 和 Home 的 Git 库中缺少这个对象，改从既有受限归档 `/data/backups/migrations/PowerX/20261212-133119-model-protocols/build/source.tgz` 核对源码、原程序和静态资源。归档 SHA-256 为 `2a64a7bbefa3a36c6b322440c8854ca78fed8ebc4a518dbf01d8d7d4fac45e93`。保留运行环境中的模型提供方配置。
2. 从 `024-ai-engineering-skills` 的 `175cd402e0ac531a805d94a511d2f743c3a95e09` 提取相对 `2e0d49435dddf0ba359e019cd0529809a4a5cafa` 的业务分发改动。后端涉及 99 个路径，其中插件激活标识、模型迁移清单和升级摘要三处与原版合并。管理端涉及授权页和两项验收文件。未直接打包主工作区。
3. 用 `powerx-home dev update backend` 切换到 `dev-d37dd256c7d6-13aace89`。之后另一项 `powerx-models` 工作更新了两端。本次保留其在运行的后端。用 3,956 个文件重建程序，复编结果与运行程序逐字节相同。两份源码快照摘要不同，复编证明仅针对后端可执行文件。
4. 第一次管理端导出因 Nitro 生成的三个内部软链接被拒绝，未发生切换。提交 `7e0cc1094f32dd2e8bacec2ad1a10f14a61ac210` 通过[构建后脚本](../../web-admin/scripts/prepare-nitro-export.mjs)核对 XDocker 默认输出中的依赖包名、版本及路径后复制对应文件。保留 Vue 所需的 `entities` 4.5.0 和 parse5 所需的 6.0.1，未改导出工具的限制。合并当时已生效的 11 个模型设置和翻译文件后，通过 `powerx-home dev update web-admin` 切换。与上一管理端对照，统一资源文件名后 263 个脚本中 261 个内容相同，变化限于入口和智能体授权页。
5. 两次后端切换均涉及托管插件重启。首次补齐三个插件激活标识，后一次保留这些标识。启动时注册文件里的 `installed_at` 刷新，安装版本、修订和库内安装记录一致。PostgreSQL、Redis 与网关进程未变。

先用 `powerx-home dev status` 重新核对版本和自动恢复状态。若管理端仍为表中这版且需要回退，用 `powerx-home dev rollback web-admin` 回到表中上一版，复查入口、模型设置、授权页和三个插件。后端当前版本来自另一任务，回退会同时撤销其模型更新。须先核对影响和授权，不能按最初的版本关系一并回退。保留数据库增量，数据恢复另见[迁移记录](business-routing-home.md)。

## 验收证据

- Home 使用 Go 1.26.7、Linux amd64。首版后端 49 项通过。对当前程序的复编源码运行 13 个包的定向竞态测试，54 项通过、0 跳过，两轮有重叠。覆盖授权隔离、安装状态、分发与审批、幂等恢复、模型目录和协议绑定。
- 最终管理端工作区快照共 766 个文件。前端检查和生产模式构建通过，143 项测试通过，含 7 项[导出回归](../../web-admin/tests/unit/plugins/nitro-export.spec.ts)。缺少历史 T205 的 `POWERX_TEST_EVIDENCE_EXPORT` 原始导出，[刷新回读测试](../../web-admin/tests/unit/agent/actual-evidence-refresh.spec.ts)跳过 1 项。根路径与 `/console/` 的服务端渲染及指纹检查均通过。
- Home Chromium 143.0.7499.4 加载当前发布的页面与脚本。在 1440×900 和 390×900 下核对未登录跳转、登录表单、授权页签切换、键盘操作、草稿保留、仅提交变更、保存失败和重开。浏览器拦截网络并使用合成身份与响应，未用登录用户操作共享环境。原生插件生命周期的验证范围见 [T219 记录](business-routing-acceptance.md#routing-live)。

| 校验对象 | SHA-256 |
| --- | --- |
| 首次切换后端源码 | `d37dd256c7d6dd5b7346ffaa3baef2b74356e77d1378062ee4bcff05d98354b4` |
| 当前后端登记的有效源码 | `b25de7367c8313b5a496b79bf56d382c3ccead946111d78b9207d8a84d3d498a` |
| 后端复编源码 | `ccdb30cc78a1d665777f722baace3fb38ffb2ec35180412cb6a86b9f4cf5830e` |
| 当前后端程序 | `f5235433a8e89d5d1b7e968e7377e9f6f6248b04e3d2a157b3e68f9045e4e9d7` |
| 当前管理端源码 | `0befb844976414b1f3098c19869ebebb46bc67b86ee3bb004851f7fe99eb0f13` |
| 当前管理端产物清单 | `fff7b5166bbd74d09754335d51fb71ba627ad8422f542942f7c794ff8c6aed42` |

**受限归档**　`/data/backups/migrations/PowerX/20261218-082251-agent-routing-dev/`。以 `web-pre-recovery.md` 中后一次切换前的回退关系为准。`acceptance.json` 记录任务号、快照、失败重试、验收及清理范围。`sources-*.json` 与 `overlay-*.tar.gz` 仅保存复现清单和所需差异文件。归档 `SHA256SUMS` 的 SHA-256 为 `e06db7bf31fdfd646ddb5ef45becfd2c43ec85e65220fa220a5f9561ac0c9092`，38 项已复核。

**收尾**　Mac 已移除本次临时工作树。Home 的 22 个任务目录、3 个导出路径均已不存在。核对 18 条临时进程和端口记录，无对应进程、监听、临时容器、卷或服务引用。收尾时 `/data` 可用约 429 GiB。保留共享缓存、原有归档和 `/data/runtime/powerx-home/dev/` 下两端的当前及上一版本。由 Core 维护者在下一次开发更新前核对回退依赖和保留范围。

## 第一条真实查询的条件

建议先评估电商的 `com.powerx.plugins.ecommerce.product.configuration.read`。已核对它的发布记录和同租户安装证据。它目前没有业务路由声明。按[接入指南](../../docs/guides/develop/agent-business-routing.md)，在插件方提供声明、明确测试租户与专用测试对象并获准配置后，由受信任的 Core 注册路由，核对 Agent、Skill 和最小授权。文本与动作两个入口应读到同一测试对象，重放复用原回执，未授权请求不得读取业务数据。本次未执行这些变更。
