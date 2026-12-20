# 第 7.5 节验收记录 · PowerXECommerce 商品状态查询

**2026-12-20，Home Ubuntu 隔离联调通过，真实用户会话待验。** 下一步由电商提供可复现的 `0.4.15` 完整包。验包、升级和角色分工见[操作单](../../docs/guides/develop/ecommerce-spu-status-core.md)。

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

**下一项**　先核对电商提交与两份独立摘要并验包。获准切换开发后端、升级插件、配置对象范围与授权后，按[接入操作单](../../docs/guides/develop/ecommerce-spu-status-core.md)回读已安装修订、程序摘要、三项能力、用户权限、Agent 授权和路由代次，再验收登录用户的两次提问、受信任动作、重放与拒绝。真实记录另附，保留本表的合成标识。
