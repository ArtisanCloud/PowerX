# 024 · 业务回复与只读补参验收

2026-12-22，[T220～T222](tasks.md#business-reply) 在 `home-pc-ubuntu` 完成指定范围的开发版更新和验收。维护者在 Mac 的 `024-ai-engineering-skills` 分支提交 `fad2ce5400edb8ee0bfa5fd32eae9d399a41c695`。未推送、未制作正式发布包、未更新 200。

## 用户能看到的变化

在 [Home 智能会话](https://powerx.home.test/agent/sessions) 选择 PowerXECommerce 的原记录。对“目前我们最新的有多少个商品，给我前十个就行”，当时只有未执行的证据。原页面推测管理员或权限问题。更新后重新打开同一条消息，显示以下回复。

> 这次请求没有执行，我还无法确认结果。你可以先到对应的业务页面查看。

真实 Chrome 桌面窗口为 1767 × 818。先切管理端并检查旧消息，再切后端，刷新、重选同一条最近会话。新回复可见且只出现一次，文字无溢出，未展示旧提示、失败进度或重试按钮。刷新并重选后观察到一次历史消息请求，带问题的 SSE 请求为零。仅操作站内验收标签页，结束时已关闭，保留原标签页。未改写历史记录。

**验证边界**　这次真实站点验证覆盖版本、插件恢复和旧消息回读。补编码后的新查询、查空、多目标和不确定回执使用合成数据。电商仍为 `0.4.15`，上次验收的临时授权没有恢复。未接入商品列表或统计，未用真实成员、商品和模型再发起业务查询。没有新增表、容器、数据库、插件、权限或后台轮询。

## 分层验收

| 范围 | 最终结果 | 工作站任务 |
| --- | --- | --- |
| 后端六包竞态和 vet 检查 | 433 项通过，含子测试。外部依赖 2 项跳过 | `8321d494cc9a444990165070f134dda4` |
| 合同与格式 | 四份内置 Schema 和规格副本一致，三个路由示例校验通过，改动的 Go 文件格式通过 | `d63a5f3d421e41668a9371ddc9edb01e` |
| 管理端定向 | 业务回复和历史元数据 22 项通过，包含在下行 | `baa3e63b14f84462a817fe224ee6b594` |
| 管理端相关回归 | 178 项通过，1 项跳过。中、英、日、韩语言键齐全 | `349199925cb74b888df6f1cd8e245a5a` |
| Home Chromium | 1440 × 1000 及 390 × 844 两组交互通过，模拟接口与剪贴板 | `50613597fa5c42129191663b3b7899a0` |

- 后端覆盖授权和对象核验、拒绝与空回执、条件分支、同一操作重复读取、断线续订、后台落库及内容一致性。电商适配器在同一测试会话接收下一轮完整编码，两次执行同一任务只有一次 `read`。改变会话、主体、版本或授权后不能沿用旧输入。测试业务能力使用替身。
- 浏览器从智能会话入口检查分区、搜索、草稿、返回、旧版只读会话、空结果、混合结果、未执行、追问和直接补编码。刷新后复制得到可见结果，三次输入共发出三次模拟请求。普通聊天保留重试，业务回复没有通用重试。窄屏为 Chromium 视口，未测实体手机。
- 跳过项为 `TestPublishedEvidenceLive`、`TestPostgresMigrationAndConcurrentIdempotency` 和缺少 T205 历史原件的 `actual-evidence-refresh.spec.ts`。没有为这些测试创建额外环境。
- 初次管理端测试快照缺少既有 V5 夹具，扩大回归时传入已核对摘要的原件。初次格式检查发现对齐问题，修正后通过。扩展浏览器流程时，首次断言包含普通聊天的重试按钮。改为同时检查普通消息保留重试、每条业务回复均无重试，两种宽度复验通过。

## 运行版本及回退

| 组件 | Home 当前开发版 | 此次更新前的回退版 | 工作站构建任务 |
| --- | --- | --- | --- |
| 后端 | `dev-bc772bf19fc0-c639da50` | `dev-6a1fbe167edf-e6fdbc1e` | `2c3f52c9de33483084fc7009dc454d7b` |
| 管理端 | `dev-a9a55ef2aca3-ebefc975` | `dev-6a5566451f9d-8fc18f33` | `7dc4ba1fa57b49c4b4cf72432476b61b` |

先逐文件重建当时在线的源码快照，再叠加本次提交。后端 4003 个文件与在线基线一致，叠加 22 项之后共 4007 个文件。管理端 771 个文件与在线基线一致，叠加 11 项，四份翻译仅替换 `agent.chat.businessReply`。未将当前工作区其他修改带入。原有切换工具对应 `501fc51c857019a57ec02077c7fc3ee9d841c403`。Home 通过 `powerx-home dev update` 按组件切换。核对 HTTPS 站点返回的两个构建 ID 与运行目录一致。

### 后端

- 基线提交 `8df57f12dfe9f1de0292a1e50fb50d86adcd9921`，切换前快照 `6a1fbe167edfe3d169c78ed1d863d1906a708fb8b24ecdbf3c87b939ebe5fa81`。
- 候选源码 SHA-256 为 `bc772bf19fc0bdc6a824b62dccaf79b89eded29fc7fb3514853cba567ee0da4d`。由工作站接收的快照与实测版本一致。
- 版本目录 `/data/runtime/powerx-home/dev/backend/releases/dev-bc772bf19fc0-c639da50`，包含 3 个清单条目，目录表观大小 84494454 字节。上一版保留在 `/data/runtime/powerx-home/dev/backend/releases/dev-6a1fbe167edf-e6fdbc1e`。
- 构建 ID 为 `dad7696f3dd9002a4287e206add4a21692a7430575d9920b83994ff8d7c5e11d`。文件清单 SHA-256 为 `9fa6b5ac8106872c2ce0294b243bab0d7abacf1777b445807dcd38f572cd0a28`。程序 SHA-256 为 `8010510e6b73ada21638589f139de98e71f7d2732efd2f721107d3b47cbe8b87`。
- 切换回执 `/data/backups/migrations/PowerX/20261222-033523-dev-fe920ca2241e48ae9af03dcb59c7e7c6/switch.json`，SHA-256 为 `90abf107bede7086268eaa60e4eb71f461ea8d99f8810321d4bdefb8402cc050`。

### 管理端

- 基线提交 `ea9efde6d8591320f6c1296a5fc40a021eeaf560`，切换前快照 `6a5566451f9de586386967528e6e74996b28e9b33c83122f72fef2f7579fc8e9`。
- 候选源码 SHA-256 为 `a9a55ef2aca3254c41f5f414f6d8072d83144539c5e52abba7aeb45081f24c74`。由工作站接收的快照与实测版本一致。
- 版本目录 `/data/runtime/powerx-home/dev/web-admin/releases/dev-a9a55ef2aca3-ebefc975`，包含 1137 个清单条目，目录表观大小 16414200 字节。上一版保留在 `/data/runtime/powerx-home/dev/web-admin/releases/dev-6a5566451f9d-8fc18f33`。
- 构建 ID 为 `c79feb3cd5dd021cc150030052dc82c2e5efafe33e901bebd5852a544d06ca0d`。文件清单 SHA-256 为 `d6a94fa7282a790e21c37c0f0782d3613fca66699c218c7d2bab5f83fb315a8c`。
- 切换回执 `/data/backups/migrations/PowerX/20261222-033208-dev-ba2c2d04cab748f880faf98b7591e5eb/switch.json`，SHA-256 为 `bd3042f750ff7254bbc069e45a58a106877f6bb6870e107063fa725814e6f33a`。

## 接管与清理

- 仅重启管理端和后端，原容器 ID 和只读挂载保持一致。网关、PostgreSQL、Redis 启动时间未变。后端带动三款托管插件恢复。Base `0.1.8`、AI Craft `0.1.82` 和电商 `0.4.15` 的 API 与管理端分别回读，六次均为 HTTP 200。插件登记摘要未变。
- 需要回退时先用 `powerx-home dev status` 核对当前和上一版本与表中两列一致，按[组件回退规范](../../docs/ops/home-development-and-release.md)执行 `powerx-home dev rollback backend` 或 `powerx-home dev rollback web-admin`。回读版本、插件和历史。若版本已变，先重新评估回退目标。本次未触发回退。
- 脱敏验收归档为 `/data/backups/migrations/PowerX/20261222-031307-agent-business-recovery/`。记录含基线、候选来源、调度号、工具任务号、测试结果、模拟截图、站点核对和清理检查。清单 `SHA256SUMS` 的 SHA-256 为 `0f47a3025fb3d2ce90514e72615f695d496bbcff4a3f94c3cdb695976acb1607`，45 个文件逐项校验通过。
- 21 个工作站任务目录均已回收，两个构建输出已由标准入口接管。已复核三个浏览器验收进程以及构建自检的模拟上游和两个先后运行的前端进程，六个 PID 和六个本机端口均已释放。未发现临时挂载、容器卷或服务引用。两个获准 Mac 临时工作树已移除，保留运行与回退版本、共享缓存、受限归档和既有工作区。

## 下一项

[电商真实验收](ecommerce-spu-status-acceptance.md#home-result)另有原受理请求重放的验证任务。重新核准成员和商品的只读范围后，先用同一会话完成缺编码追问、补码和状态核对。再按[工程验收表](../../docs/guides/features/024-ai-engineering-skills/usecase-ecommerce-product-status.md#engineer-check)核对同一消息和幂等键是否恢复原回执，新增读取应为零。商品总数及最新十件属于另一项只读 Skill，仍需电商侧提供列表查询及可核验回执。
