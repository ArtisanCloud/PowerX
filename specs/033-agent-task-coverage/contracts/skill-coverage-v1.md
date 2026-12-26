# T004 · 插件 Skill 定义往返 v1

**适用范围**　插件开发者声明「哪个参数由谁读取、影响哪个输出、需要什么证据」。Core 将声明保存在租户修订内。发布需要独立审核的单工具 V5 依赖。本合同没有新增 HTTP 路径、数据库表、权限或执行器。

## 1. 如何写一个目录包

打开[库存周转样例](../../../backend/internal/service/skills/testdata/skill_coverage_v1.json)。样例使用合成的商品库存，`stock` 为整数，单位为件，允许 0 到 100。`turnover` 是输出字段。下列示例中只替换文件内容，不需要启动服务。

1. 在 Skill 目录中把样例的 `input_schema` 和 `output_schema` 对象分别写入 `input.json`、`output.json`，文件内直接放对象。
2. 在同一目录创建 `SKILL.md`，填入以下内容。保留正文，路径相对当前目录。

```yaml
---
id: example.inventory
provider: com.example.inventory
version: 1.0.0
title: 库存
description: 库存周转
input_schema: input.json
output_schema: output.json
executor:
  type: coverage_capability_v1
  capability: com.example.inventory.turnover
  prepare_capability: com.example.inventory.turnover.prepare
  action_map:
    read: com.example.inventory.turnover
  coverage_sha256: sha256:9ca7bd672461d015944acd9263b1a6e4097943533a8c2d022824afcf8cd624ca
---
按已确认的库存参数查询周转结果。
```

3. 用 Framework 的 `LoadPackageAt` 读取目录。预期 SDK 校验通过，`Manifest.InputSchema` 保留 `x-powerx-coverage`。把单位改成 `kg` 后继续使用原摘要，加载必须失败。
4. 要更改定义时，先用 SDK 的 `runtime/skills/skillcontract.Fields` 将执行器和输入输出转为同一 JSON 形式，再用 `Digest` 计算新值。审查差异、更新 `coverage_sha256` 并提升 Skill 版本。加载和同步过程中禁止自动重签或重算来覆盖原值。

## 2. 当前支持的声明

`input_schema.x-powerx-coverage` 只有 `schema` 和 `terms` 两个字段。版本固定为 `powerx.skill-coverage/v1`，包含 1～256 项。每项对应一个业务语义，禁止附带授权结论、执行地址、脚本或实际业务数据。

| 字段 | 含义与限制 |
| --- | --- |
| `term`、`required`、`source` | 唯一语义键、显式布尔值和来源。来源限定为任务输入 `task_input`、确认表单 `confirmed_form` 或已审文档 `reviewed_document`。实际来源仍由 Core 核对 |
| `binding` | `kind=capability`，`ref` 与执行器和所有动作指向同一个能力，`version` 固定为三段数字。`input` 必须指向输入 Schema 的已声明属性 |
| `unit` 和值域 | 数值绑定使用单位、十进制字符串 `min/max` 和 `integer`。枚举绑定使用 `unit=enum` 和 `values`，与 Schema 的枚举逐项一致。字段位于 `binding` 内 |
| `output`、`evidence` | 输出 Schema 中的字段路径和 `applied_input` 证据要求。此处只声明预期，实际消费证据由 T010 核验 |
| `depends_on` | 可选。列出已在前面声明的语义键，不可重复、自引用或成环 |
| `when` | 可选。`term` 引用前序枚举，`equals` 必须是该枚举值之一。当前仅保存和校验，含此条件的修订留在草稿 |
| `references` | 可选。对象、规则、Workflow 使用 `kind=object/rule/workflow`、`ref`、`version`。缺少相应的可信解析器时阻止可运行发布 |

[共享校验代码](../../../backend/pkg/corex/agent/requirements/skillcontract/contract.go)以 Go JSON 对象形式序列化 `input_schema`、`output_schema`、`capability`、`prepare_capability` 和 `action_map`，计算带 `sha256:` 前缀的摘要。对象键顺序和缩进无关，数组顺序保留。新语义放在版本化声明内，未知字段和版本拒绝。摘要只核对内容一致性，包来源、制品完整性与授权独立检查。

## 3. Core 如何接收和发布

1. Framework 沿用 `POST /admin/skills/plugin-registry/:skillId/sync`。Core 校验声明并从保存记录回读 `skill_id`、`version` 和 `coverage_sha256`。客户端逐项核对。必需字段缺失返回 400，同版本变更或删除摘要返回 409。旧包仍使用 `executor.type=capability`，旧 SDK 和旧 Core 不支持新执行器标记时拒绝新版声明。
2. 注册表的 `published` 表示插件登记完成。旧的直接调用入口拒绝执行带新声明的 Skill。租户侧使用 [FreezePluginCoverage](../../../backend/internal/service/skills/skill_coverage.go) 核对登记版本、制品校验值和预期声明摘要。调用方提供已冻结的租户制品，沿用 `SkillPackageSource.StandardManifestJSON`。登记不会自动创建租户授权。
3. 外部包先以 `instruction_only` 存入草稿。审核后调用 `AppendReviewedCoverage`，显式提供租户的 V2 执行器与 `tool_dependencies`。将输入输出、`coverage_executor` 及整组依赖的 `dependency_sha256` 固定在 `DefinitionJSON`，不从声明推导权限。缺少可解析的必需引用只能留作草稿。
4. 发布前核对原始来源、工具版本、输入输出合同、授权及程序版本证明。`PublishCanonical` 将修订写入 `powerx/definition.json`。`PublishCurrentRevision` 仍校验当前修订，绑定和执行再次检查依赖。制品校验值、声明摘要、租户依赖摘要分别承担不同检查。
5. [只读预检](preflight-v1.md)继续只接收 Core 确认的授权快照。插件不能自行声明需求已满足、用户已批准或操作已执行。

当前只有内部服务接入与合同样本。业务插件迁移、真实对话、条件分支执行与发布管理界面分别按[任务清单](../tasks.md)推进。
