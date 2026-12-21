# 第 7.5 节验收记录 · PowerXECommerce 商品状态查询

**2026-12-21，Home 电商已升级到 0.4.15，真实文本查询通过。** [第 7 节](#home-result)列出两次查询、回执、撤权、后端版本和回退位置。验收专用授权已收回，智能体已停用。第 1～5 节为 12 月 20 日的隔离验证，第 6 节记录安装准备、首次失败和恢复。

## 1. 核对结论

- 16:42（北京时间）通过 `powerx-home dev status` 和开发库只读事务核对 [Home](https://powerx.home.test)。后端 `dev-b25de7367c83-621c6b2f`，前端 `dev-0befb8449764-4a39c743`，电商 `0.4.14`。旧商品配置查询只有 REST。电商托管 Agent、三项专用能力和业务路由绑定均为 0。未切换组件、运行迁移或修改真实授权与数据。
- `462bd1d52793f30d287669789b4fc3fd349ed3d4` 的 37 个变更与电商工作区逐文件一致。该提交自身缺少基线商品服务，`plugin.yaml` 的 `runtime` 没有 `pin_executable: true`。已检查的交付位置未找到可核准的完整包。电商原始清单 SHA-256 为 `3253702fa9a50e94ca1d18c4cbe7508bd4c3225749474072adc9d333829ab3d5`。
- 通用智能体 `powerx-ecommerce` 从电商草稿创建，绑定 `com.powerx.plugins.ecommerce.spu-status-query` 时只生成 `.read` 目标授权，`.prepare` 和 `.inspect` 另外授权。分别授予测试成员访问、用户权限和精确商品范围，启用后同一租户与 Key 只有一个 Agent。V5 固定 `.read`，禁止其他 Skill 借用、绕开路由直接执行或改写传输地址。
- 调用使用电商实际 Gin 路由、服务实现和委托中间件。Core 取真实授权服务计算出的测试权限，冻结资源后走 `RunPlanInvoke`。外部模型选择和插件进程固定由测试替身提供。两个进程经私有管道通信，使用内存 SQLite、合成租户和短期测试凭据。未启动 HTTP 服务。**未覆盖**正式安装包、主管进程实际固定、浏览器入口、外部模型、真实账号、PostgreSQL 业务数据或即时在线吊销。该结果不能替代实机验收。

## 2. 版本与任务

执行主机 `home-pc-ubuntu`，Go 1.26.7，Linux amd64，测试经 XDocker 单次调度。核心分支 `024-ai-engineering-skills`，起点 `bfd2af1010361c4511494556f6b50f28717d3dc2`。本次后端验证提交 `a32e3b826e3d5683bf4b2c5961f5de10ea236bd4`，3975 个后端文件，快照 SHA-256 为 `202cfc5e87523255696b9ee3b6e729327d6e6e09a8adf253f05f85cc46c6143c`。

| XDocker 任务 | 验证内容与结果 |
| --- | --- |
| `c5f8e7fc609f485899b4c702e0a3fb90` | `powerx-home test`，12 个 Go 包，`-race -vet=all -count=1`，103 个顶层用例通过，0 跳过。含授权、路由、Skill、注册、冲突、拒绝和历史回读 |
| `763210bb0112455580e763fe637021c1` | `powerx-home build`，静态 Linux amd64 程序和 `powerx.build.json` 均校验通过。验证构建未导出正式发布包 |
| `61b95788c4334119b94bb22f442a3640` | `make capability-check` 通过，声明 1255，引用 92，REST 路由 1198，候选 1356。未改平台 Host 权限合同，未运行会写共享数据的 seed |
| `794c5f3217164eecb28988f0c8770cf0` | 新增 GET/PUT 的 [OpenAPI 3.0.3 合同](contracts/http-openapi.yaml)解析及引用核对通过，3 个引用、19 个审核字段 |
| `10a67dde8502470295bd43629755bdc7` | 电商完整目录与 RBAC 合成安装测试。241 项能力，239 条生效 IAM，11 项显式 API Key。重复同步后数量不变，普通租户角色无新增授权。两个租户各自首次登记 3 项 |
| `d76c038ecba54ff59d6c96b3b68ba82d` | 电商 `internal/router` 和 `internal/services/commerce` 定向竞态测试通过，编译隔离通信测试程序 |
| `8fc628a64bff4b6b99f1136e75728f1a` | 通过已归档的源文件清单复原现有后端。重新构建 SHA-256 与在用文件一致，均为 `f5235433a8e89d5d1b7e968e7377e9f6f6248b04e3d2a157b3e68f9045e4e9d7` |
| `a4df22259b214d6dbde73ddb41185140` | 保留在用模型改动后，103 个回归用例和 1 个跨仓库联调用例通过，0 跳过。CGO 关闭的组合预览程序 SHA-256 为 `d96c7e163fc7451006cf66390a50ab3cb2f75bf79a8ab2b3fa6627b4b7735f83` |
| `5091d6b74c954fa6842e32b24b0d6ea3` | 提交 `8f61fa8ba3287f9b39f56e9db80740c6e19201fe` 的只读验包脚本通过 8 个合成包测试。单独核对原始电商能力索引和 RBAC 摘要匹配，所检查的原始清单字段仅缺进程固定开关。未验真实包 |

电商后端为 `working@54c2634b928b981c5ec3b8a2311344c46ebfd329` 的已审工作区快照，1465 个文件，SHA-256 为 `77579fe98cd1084ba748c4bb59f8a000516043bcd87f29064840e58061a7eb55`。补入 6 份契约 Schema、编译所需的非敏感翻译资源和测试覆盖文件。Framework Go 按现有锁 `v0.0.30` 核对，无本地替换。没有修改电商仓库、依赖或服务。

组合验证使用现有 `working@175cd402e0ac531a805d94a511d2f743c3a95e09` 的归档文件清单，来源 `/data/backups/migrations/PowerX/20261218-082251-agent-routing-dev/`。3956 个文件复原后仅叠加本次 66 个后端文件和两个已有的领域智能体回归测试。组合快照 4000 个文件，按排序后的文件名、执行位、长度及内容摘要计算 SHA-256 为 `fa767b4981f58dfe1198056d41a410d918fe0545bbafbfa464f64dda6edfec3d`。早期任务 `4255207bc0d247a3b31d71309ee98fb5` 收尾触发 12 GiB 缓存限额，以标准入口处理空闲缓存后的完整重跑结果为准。

## 3. 脱敏的合成回执

以下 4 行为组合任务的会话引擎记录。每轮 `prepare → inspect → prepare → inspect → read`，全部 HTTP 200，目标读取 1 次。同一轮重放新增读取 0 次。新提问有独立操作号和回执。另有 3 次路由层直测，计数分开。

| 测试场景 | 状态 | 运行号 | 目标操作号 | 回执 |
| --- | --- | --- | --- | --- |
| A，文本，PX-DEMO-001 | 草稿 | `8cf292a2-bab6-40f0-8f89-7fe9c7ccb717` | `058ea2f7-6594-4430-98ac-cc9afd2668f9` | `91fd3c4e-8e38-491f-ab65-b3b43218d680` |
| A，动作，PX-DEMO-001 | 草稿 | `4123634b-e15f-484f-afe6-67bfcb609b5b` | `bbb96d3c-e614-42f8-aa1a-2b37f6d21713` | `b4aae316-5b8b-44ae-89f1-628643ab437f` |
| A，动作，PX-DEMO-0010 | 已发布 | `b05e6401-8d59-4b11-afd1-4c4a090c1c52` | `26821ec8-aa43-4884-9af7-a0e010b8194b` | `06fa97ac-b77b-450f-b776-2ec55539d4ae` |
| B，文本，PX-DEMO-001 | 审核中 | `70cf4219-536e-434c-9b58-d09236f32d53` | `eb0d8c7a-4d82-4cea-915a-0badbe694257` | `0b4361e3-0209-4676-a980-eb22bfe0303e` |

B 请求只存在于 A 的 `PX-DEMO-0010` 时，`prepare` 返回 200，`inspect` 返回 403，`read` 次数为 0。独立回归还验证模型给出的编码必须出现在原问句中，缺项、撤权、过期、委托正文不一致、响应越界和安装变化会拒绝。拒绝后不能切换到旧的模糊查询。

## 4. 复验入口

在 Mac 的 Core 仓库中，先核对已登记的 Home 主机和源码范围。下面是覆盖核心链路的定向子集，跨仓库和组合任务另按下文执行。

```sh
ref=a32e3b826e3d5683bf4b2c5961f5de10ea236bd4
powerx-home --list test --ref "$ref" -- -race -run '^TestSPUStatus' ./internal/server/agent/bootstrap
powerx-home test --ref "$ref" -- -race -vet=all -trimpath -p 2 -timeout 180s -v \
  -run '^TestSPUStatus' ./internal/contract/capability ./internal/contract/spustatus \
  ./internal/service/agent_routing/spustatus ./internal/service/capability_registry \
  ./internal/service/skills ./internal/server/agent/bootstrap ./internal/server/agent/runtime \
  ./internal/transport/http/admin/skills
```

跨仓库覆盖文件放在 [Core 的 testdata/spu](../../backend/internal/server/agent/bootstrap/testdata/spu/)，常规 Go 测试不会自己启动插件。只在经调度的 Home 私有任务中用 `-overlay` 映射，禁止写回另一仓库或服务目录。移除真实数据库、配置和授权环境变量，禁止传入线上凭据。

1. 电商任务核对已审工作区、6 份 Schema、编译所需翻译资源和依赖锁。把 `ecommerce/router_test.go` 作为 `backend/internal/router/core_spu_wire_test.go` 覆盖文件。正常运行路由和商品服务定向竞态测试后，用 `go test -mod=readonly -race -c -overlay="$TMPDIR/overlay.json" -o "$XDOCKER_BUILD_OUT/spu-router.test" ./internal/router` 生成仅供该次隔离联调用的测试程序。验收数据用 `TestCoreSPUWire`，不得用作插件安装文件。
2. Core 任务核实上述产物、归属和独立 SHA-256，复制到本任务 `$TMPDIR/spu-router.test`，模式 `0500`。`POWERX_FIXTURE_DIGEST` 使用本次产物的 64 位摘要。将 `integration/core_test.go` 映射到 `backend/internal/server/agent/bootstrap/spu_wire_test.go`。从后端目录执行 `go test -mod=readonly -trimpath -overlay="$TMPDIR/overlay.json" -count=1 -timeout 120s -v -run '^TestSPUStatusRealRouter$' ./internal/server/agent/bootstrap`。覆盖文件用 Go 的 `Replace` 对象，键是包内空闲的测试文件绝对路径，值是此次覆盖源码的绝对路径。
3. 全目录验证时把 `catalog/catalog_test.go` 映射到 `backend/internal/bootstrap/whole_catalog_test.go`。`POWERX_TEST_CATALOG` 指向本次已审的隔离清单根目录，包括插件标识、完整能力目录、描述文件、输入输出 Schema 和 `plugin.d/rbac.yaml`。同样使用 `-overlay` 执行 `TestSPUStatusFullCandidateCatalog`。不连接共享库。验包工具单测在 Home 任务中从 Core 根目录运行 `python3 -IB scripts/dev/test_check_ecommerce_spu.py -v`。

## 5. 收尾和真实验收条件

16:45（北京时间）核对 56 个任务目录已回收。临时产物均在 `/data/runtime/home-build-1000/`，只在核实归属、任务结束、摘要、锁、打开文件、挂载、容器、服务和回退依赖后移除其文件、回执和空目录。`lsof` 对其他容器的 overlay 与 nsfs 有可见性提示，两个目标位于 `/data` 的 ext4，另核对了 `fuser`、进程映射、全部容器挂载与 systemd 引用。

| 已移除任务产物 | 文件字节数 | 文件 SHA-256 |
| --- | ---: | --- |
| `artifacts-d76c038ecba54ff59d6c96b3b68ba82d/spu-router.test` | 102157160 | `aad2917d51d0ed4920bb644b1638756d8d9626930b32b9223b322ef75551aa09` |
| `artifacts-dc1a349eff8346b3863d2508de2829de/catalog-fixture.json` | 939575 | `39b75833660376c1415446670861cf4335cb7b2aafd73e507fd50dcf54eb1225` |

复查进程、任务作用域、相关监听端口、锁、容器、挂载、临时卷和回退依赖均为 0。调度回执中最大内存峰值 1909063680 字节。清理后 `/data` 可用 478593232896 字节，根分区可用 111460851712 字节，保留项目工具管理的编译缓存。未创建新工作树、永久服务、新容器、数据库或发布制品。

**12 月 20 日的后续安排**　先核对电商提交与两份独立摘要并验包。获准切换开发后端、升级插件、配置对象范围与授权后，按[接入操作单](../../docs/guides/develop/ecommerce-spu-status-core.md)回读已安装修订、程序摘要、三项能力、用户权限、Agent 授权和路由代次，再验收登录用户的两次提问、受信任动作、重放与拒绝。真实记录另附，保留本表的合成标识。

<a id="home-acceptance"></a>

## 6. 2026-12-21 Home 实机记录

### 版本与恢复点

- Mac 在已登记的临时工作树中以 `8df57f12dfe9f1de0292a1e50fb50d86adcd9921` 为基线，复原 Home 的模型协议相关源码。相对运行中的 3,956 个文件，只叠加本次 68 个后端路径，合计 4,000 个文件。逐文件清单摘要 `fa767b4981f58dfe1198056d41a410d918fe0545bbafbfa464f64dda6edfec3d`，XDocker 传输摘要 `29690757be29fbaf06d77c01e2687315e671a7d6d659d9ebe3ed6f88d5e20439`。未混入主工作区的媒体改动。
- `home-pc-ubuntu` 使用 `powerx-home dev update backend` 切换到 `dev-29690757be29-8dbd16c5`，任务 `714ca96e6152424487a17e0517445222`。后端程序 SHA-256 为 `a7520922b47bf29b51cc6c09fa88dfc3587cea5c0e1e2e9bfa33c8dfe12d9d1d`。上一可用版本为 `dev-b25de7367c83-621c6b2f`。管理端仍为 `dev-0befb8449764-4a39c743`。三款托管插件随同重启，各自的 API 和管理端均返回 200。未操作 200 服务器。
- 受限材料位于 `/data/backups/migrations/PowerX/20261221-023910-ecommerce-0.4.15/`。切换回执位于 `/data/backups/migrations/PowerX/20261221-025802-dev-63a2b555ccd14bde995574adac7dd4dd/switch.json`。恢复点任务 `ed9f5bfc26d045cf9bc6852880f02424` 只归档电商 schema、相关 Core 记录和必要的私有配置。已校验导出清单，完整读取归档并比对备份前后状态。未对共享库执行恢复写入。
- 未找到旧版原始压缩包。以现有安装文件和已验证的原始示例模板重建回退包，私有配置单独归档。任务 `b10ad74973684f7ebbc4f8e3f557c4c4`。归档中 `rollback-0.4.14/package.tar.gz` 的 SHA-256 为 `6420c1f37deb369d87e5ab9a347cfc83f9679515362acc021e6392d10a77a473`。重建后的压缩摘要与历史发布包不同。Core 读取的 1,169 个文件共 121,947,638 字节，源摘要 `8aceadb48216a208a088de4385c0d34142a64d74312f0dacca3eadd80109972c` 和旧程序摘要 `f8aff91cc1c1dc56c56893da5d0930eadb31e51cc86e83039cb9f9de6091f96b` 均与原安装一致。

### 电商交付与核验

| 核对内容 | 结果 |
| --- | --- |
| 电商版本与来源 | `0.4.15`，`aa371fdba593b265e3413ba99858bfafd69f01ed`，Linux amd64 |
| 交付位置 | `/data/runtime/home-build-1000/artifacts-8HzPyKRu/package.tar.gz`，54,475,742 字节 |
| 压缩包 SHA-256 | `88e1d6e9d12afcb4a1370be82a4e3473783fe222c7bca213999faf3c29ba3460` |
| 程序 SHA-256 | `ef4c1de064d10eb304a4672104d193b4049cc28201562e8717bbc968f23fd332` |
| 安装器计算的源摘要 | `c729f25d05e7add1f6ae74cc8ffef17e9c968fedae2363250dca3564ea47c987`，121,886,417 字节 |
| 清单和合同 | `558320a64cc64f50b062b9ed447b5516` 与 `57f5f25d13634e7fb019987eefaf7279`。逐个核对 1,184 个文件，固定程序摘要与交付记录一致 |
| 组合快照定向竞态检查 | `0ba87e47c6974bf8a10f11c6f3482329`。10 个包命中用例。另两个安装器包只编译，其专项用例在下项执行 |
| 组合快照和两份实包 | `5a9e2549e22643baa06ae06f6e815833`。20 个顶层用例通过，含 `0.4.14 → 0.4.15 → 0.4.14`。使用临时注册表，不启动插件，不执行迁移。未创建 PostgreSQL 或 Redis 测试实例 |
| 迁移预检 | 电商未改迁移代码。按 delegated 模式核对 199 个业务模型与 199 张现有表。实际迁移结果见第 7.1 节 |

### 浏览器和实际服务

Chrome 通过站点管理客户端核实 Root、租户和唯一成员。核对站点构建标识、安装来源、旧修订、文件大小和摘要。仅暂停该租户电商实例。北京时间 11:12～11:14，`PUT /api/v1/admin/plugins/installations/{task_id}/package` 返回 413。XDocker 站点网关记录请求体 54,475,936 字节超限，实例网关未收到此请求。任务仍在 `awaiting_upload`，已收到的源字节数为 0。

已通过正式入口重新启用旧实例。复查 6 个服务入口、6 条定时计划、236 项有效权限、11 项 API Key 声明、766 条角色权限关联、商品及表结构，未发现范围外变化。未执行电商迁移，未登记新技能或授予真实商品访问权。随后改由 Root 在同一任务中确认 Home 上的预置包，保留 XDocker 网关原配置。

### 预置包确认和首次回退

- 用户选择只更新 PowerX。未改变网关和上传限制，未向任何仓库推送。XDocker 的只读备份位于 Home `/data/backups/migrations/XDocker/20261221-033017-powerx-home-upload/`，备份任务 `0ea29a34486744eab295288d11b4e739`。本次不需要应用或回放该备份。
- Core 新增可选的[预置包确认](../../docs/contracts/plugin-install-request-recovery.md#staged-package)。Home 原始增量基线加 7 项预置包变更，后端输入 `b944b825d081173778cf6882c012e20f06737fdc62b9c447d8d06f6d52e6142c`。竞态回归 `560a7a164a3347268ea55330bd0cee34`，两包演练和静态检查 `de0f06a322bc458db3e84930fe614fac` 通过。开发后端任务 `be1050e146fd471e966c7c7120af2d72`，恢复记录 `/data/backups/migrations/PowerX/20261221-041440-dev-0dbb3d6b74384b00b55b23075d4ae3ba/`。
- 北京时间 12:16，原 Root 在浏览器核对整包后用两个文本字段确认同一任务。预置任务 `a2bb7aec13a64689a5b4571869fedeee`。Core 收到完整来源，解包摘要 `c729f25d05e7add1f6ae74cc8ffef17e9c968fedae2363250dca3564ea47c987`，121,886,417 字节。终态 `failed`，最后记录阶段 `migrating`。执行日志显示插件启动连接数据库报 `28P01`。
- 排查发现 Home 开发基线缺少 `1ed0fb80c1b5a3922e82e41173418f677c1fc500`。旧安装器替换时重新生成了数据库登录，旧版配置随文件回退，数据库登录未同步恢复。首轮模拟始终返回同一配置，未捕获重新生成动作。核对授权恢复点、角色归属、199 张表及原绑定后，仅恢复本插件原有数据库登录。由 Root 按原版本和修订启用。12:22 回读原租户、旧程序摘要、6 个服务入口、6 条定时任务、商品、表结构、原角色权限及 API Key 均与原记录一致。临时启动文件、首轮预置副本和目录已移除。

<a id="home-result"></a>

## 7. Home 真实会话与收尾

以下均为 2026-12-21 北京时间。在 [Home 开发实例](https://powerx.home.test) 验证了**文本查询**。本轮没有更新管理端、XDocker 或 200，没有推送或发布。

### 7.1 修复安装器并成功升级

- 在原开发快照中补入已提交的数据库绑定复用修复 `1ed0fb80c1b5a3922e82e41173418f677c1fc500`，保留 Home 已有的模型改动。双包验收改为发现重新生成登录就失败，另核对升级和回退时的连接配置与磁盘绑定。Home 任务 `aff94eb106dd43c38d3002736f6bf8d9` 通过 24 个顶层用例及静态检查，竞态任务 `728061576d444ffca6f7b20034b34265` 通过。
- 本地预置包功能提交 `60793c9ce40a79e884a91b186ed43a38b40d0a3b`。对该提交运行的 Home 任务 `455a2b6650d949a5a45b15111a8591af` 通过 27 个定向用例。Home 实际部署的是下表中的组合快照。

| 开发后端 | 实际回读 |
| --- | --- |
| 已登记的 Mac 工作树基线 | `8df57f12dfe9f1de0292a1e50fb50d86adcd9921`，切换脚本取自 `501fc51c857019a57ec02077c7fc3ee9d841c403` |
| 4,003 个后端文件 | 清单 SHA-256 `031be47f36336d0121614292a7655cc3199c8fbdad44fa65459a7f6d6268a850`，传输 SHA-256 `6a1fbe167edfe3d169c78ed1d863d1906a708fb8b24ecdbf3c87b939ebe5fa81` |
| 标准开发更新 | `powerx-home dev update backend`，任务 `f7fb34258094468e92ffee6dafcc10b3`，当前 `dev-6a1fbe167edf-e6fdbc1e` |
| 构建与执行文件 | 构建摘要 `61a41fa73d907a6fae1f92841c9928ccfc03c6b1976b462d8bba0016ca9485b7`，实际进程 SHA-256 `33d89a3815da689891fc4fe676e093cbdd1044cc7bf68d3ab10997a4b6619d34` |
| 影响范围 | 管理端仍为 `dev-0befb8449764-4a39c743`。后端切换重启 3 款托管插件。升级完成后，基础插件 0.1.8、AI Craft 0.1.82、电商 0.4.15 的 API 和管理页共 6 个入口均返回 200 |

原安装任务已失败终止。12:40 经正式入口创建新的本地安装任务，原 Root 核对旧修订和第 6 节同一交付包，以摘要及字节数确认预置文件，预置任务 `6448fba5127c4b71992bdff485775fe9`。连接中断后回读同一任务，没有重复提交。12:44 安装修订 `0574a120-f8da-41f8-9c47-d0806a079008` 终态 `succeeded / completed`，回执修订号 11。固定执行文件与交付摘要一致，幂等迁移成功。原数据库绑定和服务凭据未变，199 张表、2,746 列、商品内容和 6 项定时任务均复核一致。12:49 完成 Home 版本登记并复核 `powerx-home dev status`。

### 7.2 托管智能体与权限

- 同步 `com.powerx.plugins.ecommerce.spu-status-query`，预览校验安装修订、程序摘要、租户、Skill 校验值和三项权限。分步登记 `prepare`、`inspect`、`read`，发布只绑定 `.read` 的 V5 定义。租户电商能力由 11 项变为 14 项，原有能力全部保留。
- 电商有效权限由 236 项增至 239 项。新增三条为独立只读权限，均无默认角色或 API Key 声明。内置系统 Root 权限目录自动增加 3 条，直接绑定数为 0。旧有 766 条角色权限关联、11 项 API Key 声明的记录摘要一致。
- 只创建一条租户托管记录 `PowerXECommerce`，Key 为 `powerx-ecommerce`。仅一个获准成员具有本轮访问权。首次绑定自动得到的 `.read` 与手动授予的另外两项均核对通过。只批准同一租户的一件商品，审批文件到期时间为 13:48:15，已提前移除。其余 11 项电商能力均未授给智能体。
- 路由首次发布后两次回读均为 `active`，代次 1，修订 1，摘要 `sha256:53197c4e52a61bcfdb0a7068f4cbd63d3fce39c285e656d811285024daa172e6`。停用后绑定和修订仍保留，登记预览停在 `agent_binding`。

### 7.3 Chrome 与真实商品的交叉核对

使用同一名已登录成员。在会话页手动确认选中 **PowerXECommerce**，每次提问均新建会话，问题不含正确答案。先从数据库只读核对唯一获准商品，再在电商后台“SPU 管理”按完整编码应用过滤，精确命中一行。两条成功答复均与该行和数据库状态相符。表中短标识是运行号、操作号和回执号的摘要前 8 位，不能用于调用接口。

| 时间 | 操作 | 浏览器与服务端结果 | 累计电商读取回执 |
| --- | --- | --- | --- |
| 12:53:14 | 第一种问法 | 运行 `0e7429e6`，操作 `5f0cf799`，回执 `c5db39c1` | 1 |
| 12:53:45 | 换一种说法，另开会话 | 运行 `aa0e3e8d`，操作 `5a7ee4cf`，回执 `03810628` | 2 |
| 12:54 | 刷新并点回第一轮 | 原答复一致，两次运行、操作和回执摘要均不变 | 2 |
| 12:58:56 | 不提供商品编码 | 运行 `e1f581a8`，提示提供完整 SPU 编码，`routing.spu_code_required` | 2 |
| 12:59:21 | 移除商品审批 | Home 与运行实例均确认文件已不存在，保留成员与智能体访问以验证拒绝 | 2 |
| 12:59:33 | 用原账号与原编码新问 | 运行 `67ea5942`，`routing.object_denied`，未显示状态。Root 打开本轮追踪，报告返回 200 | 2 |

四个会话各有一条问题和一条答复。两次成功均为 `routing.receipt_verified`，逐条关联聊天消息、计划、任务、操作和插件幂等记录，核对操作号、租户、商品 ID、状态和回执一致。没有修改商品。当前模型用于选择文本路由，验收依据为业务回执，不据此计算用量或费用。

### 7.4 撤权、验收边界和下一项

13:00 撤销唯一成员访问、停用三项 Agent 权限及智能体，解绑本次临时角色，撤销三项权限后删除临时角色。全部在一小时授权窗口内完成。三项有效权限回读均为否，临时角色、成员绑定和新增租户角色权限均为 0。保留会话、业务回执、能力、Skill 和路由。**撤权会阻止新的商品读取。原账号仍可查看先前保存的聊天正文。** 这与业务路由取回结果时重新核权分开记录。

| 范围 | 结果 |
| --- | --- |
| Home 实机 | 两次文本查询、精确商品匹配、刷新旧会话、缺编码澄清、撤销对象授权后的拒绝均通过 |
| 同一源码的隔离回归 | `d38c6dd54ef747aeaf22c4946bdbdf3b`，Home 4 个 Go 包、11 个顶层用例，`-race -vet=all -count=1`，0 跳过。覆盖静态动作与文本命中同一业务行、重复执行、并发、委托校验及撤权后拒绝执行、当前结果和路由历史 |
| 仍缺实机证明 | Session v1 没有本业务的受信任动作入口。前两轮没有可恢复的持久化受理记录，不能用刷新或重发替代同一原请求重放。未使用第二个真实账号、其他租户或其他商品。已签发的短期委托没有在线即时吊销能力 |

**下一项**　如需验收原请求重放，先确认 Home 管理会话已有可恢复受理入口，能用同一身份、消息和幂等键恢复原运行。对新授权的专用样本，核对恢复前后操作号、回执号相同且新增 `read` 为 0。受信任动作需由已注册的 Core 动作入口触发，另核对同一商品与独立回执。正式开通前按[复用步骤](../../docs/guides/develop/ecommerce-spu-status-core.md#reuse)审核成员和商品范围。

### 7.5 归档与回退

- Home 主归档为 `/data/backups/migrations/PowerX/20261221-023910-ecommerce-0.4.15/`，58,591,682 字节。受限验收文件 `acceptance.json` 的 SHA-256 为 `22bcba88d91fe61d45044ba57321312b589fe6eeafd177658aab67d2a12ac70e`。记录了构建、调度、安装、回读、撤权、回退位置及保留原因。最后一次后端切换回执为 `/data/backups/migrations/PowerX/20261221-043920-dev-03b12f91699d473fa724e59a3125477f/switch.json`。
- 实际管理端未变。后端上一版本 `dev-b944b825d081-953eea05` 缺少复用数据库登录的修复，**不能用它执行换包**。若需回退，先核对数据兼容性、原绑定和修订，通过已修复的安装器使用第 6 节核验过的 `rollback-0.4.14/package.tar.gz`。不要卸载现用插件或直接覆盖共享库。
- 两轮安装预置副本、空目录、临时启动配置、浏览器临时文件和对象审批均清理。关闭本次专用的 3 个标签页。核对工作树中的 143 个差异、文件摘要、未推送提交和进程引用后，已移除本次登记的 Mac 临时工作树。18 个构建和测试工作目录、任务进程、挂载及临时卷均无遗留。移除本次临时版本保护后通过 `powerx-home dev sync backend` 复核引用，未删除版本目录。
- 原始交付目录 `/data/runtime/home-build-1000/artifacts-8HzPyKRu/` 占 55,777,221 字节，保留供电商方交接和复核。XDocker 预防性备份占 307,086 字节，位置见第 6 节。旧开发版本位置和大小见主归档 `temporary-pins.json`。按本次交接记录，建议由 Home 维护者 Michael 在下次集成时或 2026-12-28 前复核交付与回退依赖，未启用自动删除。
