# T001～T003 · 只读预检验收记录

**2026-12-26 · 通过范围**　Core 内部[预检 v1](contracts/preflight-v1.md)。本次测试以归一化的合成需求和模拟授权快照为输入，未接入模型、浏览器、真实插件、业务数据库或运行实例。以下结论只覆盖预检。

## 验收结果

[四个版本化样本及受控快照](../../backend/pkg/corex/agent/requirements/testdata)由[同一个测试入口](../../backend/pkg/corex/agent/requirements/preflight_test.go)执行。预检包没有业务执行器，不能调用商品读取、通知或仿真。测试检查逐字来源、主状态、等级、依赖阻断、唯一计数和报告往返。

| 样本 | 必要条件是否齐备 | 预检结论 |
| --- | --- | --- |
| [E1 按最近更新](../../backend/pkg/corex/agent/requirements/testdata/e1_latest.json) | 是 | 范围、更新时间排序、数量均匹配。3 项就绪 |
| [E1 按近 30 天销量](../../backend/pkg/corex/agent/requirements/testdata/e1_sales.json) | 否 | 使用相同商品快照。可见范围就绪，时间窗口缺读取方，销量排序不支持，截取前十依赖排名。1 项就绪、2 项待扩展、1 项受阻 |
| [S1 客户跟进](../../backend/pkg/corex/agent/requirements/testdata/s1_followup.json) | 否 | VIP 和天数条件就绪，缺合同数据与缺损失预测能力分开，通知同时依赖两者。2 项就绪、1 项待扩展、2 项受阻 |
| [A1 航班推演](../../backend/pkg/corex/agent/requirements/testdata/a1_delay.json) | 否 | 航班量可绑定，侧风系数有值但无读取方，延误统计和对照受阻。1 项就绪、1 项待扩展、2 项受阻 |

另覆盖未知版本、伪造引用、重复键、来源错配、歧义引文、缺少读取方、依赖环、倒序依赖、审批、权限、单位、精度和输入边界。结果核验合同只检查结构及证据引用的必要性，实际证据真实性由 T010 交付。

## 执行记录

Mac 在 `024-ai-engineering-skills` 分支编辑，基线 `2667416eb6a9591ba621c0b0890360809e0b052d`。通过 `powerx-home test` 将工作区后端快照交给 Home Ubuntu 的 XDocker 调度。快照包含其他开发差异，仅测试本包。复现命令见[预检合同](contracts/preflight-v1.md)。

| 轮次 | 调度编号与工具任务号 | 结果 |
| --- | --- | --- |
| 初测 | `02942bb627f84d1dbc174b6d4af2f850` · `job.2s7e070l` | 通过，语句覆盖率 95.2% |
| 新增统计、数值和条件反例后复测 | `93bd8431f386448db73a781a85df4334` · `job.t_sgtlpi` | 8 组测试通过，含 `-vet=all -race`，语句覆盖率 96.4% |

复测后端快照 SHA-256 为 `f7432367b459bebbf5bd1c31c8a27b6481fb6f011ec76a574526e9e96b3211e5`。两次调度均正常退出，已确认 `/data/runtime/home-build-1000/` 下两个对应作业目录和调度作用域均已回收。未创建独立服务、端口、容器或数据库，无发布制品。

## 后续进展

[T004 隔离验收](skill-coverage-acceptance.md)覆盖插件目录、加载器、SDK、Core 归一化与租户修订。[T005](workflow-skill-acceptance.md) 已复现 W1 并核对双入口执行。T007 负责从自然语言接入需求记录，T010 负责实际回执核验。
