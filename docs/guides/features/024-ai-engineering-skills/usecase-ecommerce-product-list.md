# 用 PowerXECommerce 查商品数量和最近更新的商品

**第一次试用？** 先看[六个会话分别问什么、应该怎么答](ecommerce-home-steps.html#chat-list)或[文字清单](checklist-ecommerce-home.md)。只想先查到一张商品卡，按[四步图解](ecommerce-home-steps.html#list)即可。

## 1. 功能背景与目标

在[智能会话](https://powerx.home.test/agent/sessions)选 **PowerXECommerce**，新建会话，输入「目前我们最新的有多少个商品，给我前十个就行」。回复会先说你能查看多少件，再列出最近更新的商品。只想看数量可问「目前我们有多少个商品？」。

## 2. 角色与适用范围

运营人员使用获准的商品范围。Root 核对安装与成员权限，Core 维护者核对委托，电商维护者核对商品及查询回执。统计只覆盖你能查看的商品，不能据此推断全店商品数。

**日常使用只需选智能体、发消息。** 首次启用时，管理员已经把获准成员和可查商品配置好。换会话、刷新页面或第二天再查都不需要重新开通。若管理员撤权或更换了插件安装版本，原设置会停止生效。[Home 已为原成员保留一件商品的只读查询](../../../../specs/024-ai-engineering-skills/ecommerce-spu-list-acceptance.md#spu-defaults)。一小时限制仅适用于[之前的临时验收](../../../../specs/024-ai-engineering-skills/ecommerce-spu-list-acceptance.md#temporary-acceptance)。

## 3. 整体架构与模块关系

```mermaid
flowchart LR
  A[智能会话] --> P[PowerXECommerce]
  P --> S[按编码查状态]
  P --> L[统计与列表]
  S --> C[Core 校验身份与范围]
  L --> C
  C --> E[电商 0.4.16]
  E --> R[核验回执后展示]
```

复用 `powerx-ecommerce`。同一智能体可持有多个 Skill。两条路由的参数、能力、对象审批和回执分别核对。新增一个 Skill 不会使成员自动获得对应权限。

## 4. 核心流程

```mermaid
flowchart TD
  Q[用户提问] --> I{问题是否支持}
  I -->|查询最近更新或总数| A{成员、智能体与审批是否有效}
  I -->|件数超限或其他排序| F[说明可用范围]
  F --> Q
  A -->|否| D[说明本次无法核实范围]
  D -->|管理员核对后重新提问| Q
  A -->|是| T[签发短期委托并读取]
  T --> V{回执是否可核验}
  V -->|否| B[说明暂时无法确认结果]
  V -->|是| Y[展示总数及所需明细，无匹配时显示 0 件]
```

## 5. 跨角色协作流程

```mermaid
flowchart LR
  subgraph U[运营人员]
    A[提出问题]
    Z[对照商品管理页]
  end
  subgraph C[PowerX Core]
    B[核对两方权限与当前安装]
    V[校验范围版本、总数、顺序及回执]
  end
  subgraph P[电商插件]
    E[校验签名和精确范围]
    F[读取或复用原回执]
  end
  A -->|自然语言| B
  B -->|限时委托| E --> F
  F -->|只读回执| V -->|可查看的结果| Z
```

## 6. 前置条件与依赖

- 该租户已启用 `com.powerx.plugins.ecommerce` 0.4.16。完整包和运行程序分别核对。该版本保留 `runtime.pin_executable: true`，两个 Skill 使用同一份后端。0.4.15 只支持旧单件合同。
- 已有的 `PowerXECommerce` 保留原 UUID。智能体处于启用状态，用户能使用它。用户和智能体分别具备本项 `prepare`、`inspect`、`read` 权限。单件使用 `product.spu.status`，列表使用 `product.spu.list`。前缀均为上述插件 ID。
- 默认设置由 Core 在管理员启用时核对。私有只读文件使用 [`powerx.ecommerce.spu-defaults/v1`](../../../../specs/024-ai-engineering-skills/contracts/business-routing-contract.md#spu-defaults)，只允许明确列出的商品。成员原有的查看权、智能体的查询权及双方批准的商品范围必须同时有效。
- 临时验收继续使用 `POWERX_SPU_STATUS_GRANTS_FILE` 指向的限时审批。`powerx.ecommerce.spu-grants/v2` 保留单件 `approvals`，列表用 `list_approvals` 指定当前主体、安装、修订、程序摘要、过期时间、范围 UUID 和正整数版本。验收时 `user_all`、`agent_all` 均为 `false`，两个 UUID 数组只放同一个获准 SPU。不可传入会话或上传到仓库。
- 每次查询由 Core 自动签发最长 10 秒的委托，不影响下次提问。按双方获准范围求交，最多 64 个去重后的 UUID。双方明确授权且交集为空时，结果为 0 件。缺少任一方的范围、重复有效审批、修订变更或超限均不能扩大范围。日常预设始终限已列商品，只有旧版限时合同允许双方明确批准的全量目录。

## 7. 操作步骤

<a id="practice"></a>
### 7.1 在会话里试用

使用同一个 PowerXECommerce。每个编号用一个新会话，同一编号的第二条消息留在原会话里发。基础 4 个会话共 5 条消息，选测 2 个会话再发 4 条。刷新不增加消息。管理员和开发人员从 7.2 继续。

#### [会话 1　查列表](ecommerce-home-steps.html#list)

按[四步文字版](checklist-ecommerce-home.md#start)从「欢迎」页发出原问句。核对 1 件商品和一张商品卡。会话 3、4 使用这张卡上的完整编码。

#### [会话 2　只查数量](ecommerce-home-steps.html#count)

1. 点 **＋ 新建会话**。
2. 在底部输入「商品一共有多少件？」。
3. 点绿色纸飞机。
4. 对照第一轮的数量。这个账号应该显示 **1 件**，没有商品名、编码或卡片。

#### [会话 3　按商品编码查状态](ecommerce-home-steps.html#status)

1. 在「最近会话」打开第一轮的提问。
2. 记住商品卡右上角的状态。
3. 只选中商品名下方的编码，按 **⌘ C** 复制，保留每个连字符。
4. 点 **＋ 新建会话**。
5. 在底部手动输入「请查询电商插件里 SPU 」，末尾留一个空格。
6. 按 **⌘ V** 粘贴编码。
7. 在编码后留一个空格，再输入「的商品状态」。
8. 点绿色纸飞机。
9. 对照刚才的状态。商品没变时，两处状态应该相同。

#### [会话 4　先漏填，再补编码](ecommerce-home-steps.html#clarify)

1. 从第一轮的卡片上复制完整编码。
2. 点 **＋ 新建会话**。
3. 手动输入「请查询电商插件里的 SPU 商品状态」，保留剪贴板里的编码。
4. 点绿色纸飞机。
5. 等它说「请提供完整的 SPU 编码，我再帮你查商品状态。」
6. 在**同一会话**的输入框按 **⌘ V**，只贴入一串编码。
7. 点绿色纸飞机。
8. 对照第一轮的商品状态。

如果只含一个英文单词，编码前可加 `spu_code=`。切换会话、插入其他问题或等待过久后，可以改用上面的完整问句。格式示例 `PX-DEMO-001`、`PX-BAG-NAVY`、`spu_code=CANVAS` 仅供理解，请用自己卡片上的编码。

#### [会话 5　选测，一次查 11 件](ecommerce-home-steps.html#limit)

1. 点 **＋ 新建会话**。
2. 输入「最近更新的 11 件商品」。
3. 点绿色纸飞机。
4. 看回复是否提醒一次可列 1 到 10 件。
5. 在当前会话输入「列出最近更新的 3 个商品」。
6. 点绿色纸飞机。
7. 检查能否正常返回原来那一张卡片。

#### [会话 6　选测，按销量排序](ecommerce-home-steps.html#sort)

1. 点 **＋ 新建会话**。
2. 输入「按销量列出十件商品」。
3. 点绿色纸飞机。
4. 看它是否说明目前按更新时间列出商品，并建议可用的问法。不能给出销量排名。
5. 在同一会话输入「最近更新的 3 件商品有哪些？」。
6. 点绿色纸飞机。
7. 检查是否返回 1 件和原来的商品卡，并注明按最近更新时间排列。

#### [刷新后找回回复](ecommerce-home-steps.html#history)

1. 在智能会话页面按 **⌘ R** 刷新。
2. 从「最近会话」逐个打开刚才的会话。标题相似时，按提问时间找，也可以用「搜索会话」找关键词。
3. 核对每条原回复。会话 4 应保留追问与补码后的状态。若做了选测，也要能看到调整问法前后的两条回复。无需重新发送。

### 7.2 管理员登记与回读

1. 用 `powerx-home dev status` 对照站点的 `GET /api/v1/system/product`。核对原版本、租户状态、恢复点和包摘要，经批准后按 [Core 预置包确认流程](../../../contracts/plugin-install-request-recovery.md#staged-package)升级。遇到不确定状态先回读原任务，勿重复提交。
2. 在原租户依次处理 `com.powerx.plugins.ecommerce.spu-status-query` 和 `com.powerx.plugins.ecommerce.spu-list-query`。先把各自包内 `skills/<目录>/locales/zh-CN/skill-sync.json` 原样提交到 `POST /api/v1/admin/skills/plugin-registry/{skillId}/sync`，核对 `published` 与版本。随后分别读取准入预览。以下示例只演示已配置专用客户端的读请求。Home 验收通过已登录的本站页面调用，勿复制登录凭据。

```sh
curl --fail --silent --show-error --get \
  --config "$APPROVED_ADMIN_CURL_CONFIG" \
  --data-urlencode 'implementation_sha256=sha256:5970aab28de6510f2a46490c0fdd529b7ee2540494e72e88382375852c2b6c39' \
  'https://powerx.home.test/api/v1/admin/skills/com.powerx.plugins.ecommerce.spu-list-query/routing-admission'
```

首次发布能力前，应能核对以下响应片段。

```json
{"data":{"stage":"capabilities","version":"0.4.16","agent_key":"powerx-ecommerce","skill_id":"com.powerx.plugins.ecommerce.spu-list-query"}}
```

3. 对照预览中的租户、安装、版本、权限及摘要。仅在 `capabilities`、`definition` 阶段按当次预览向同路径 PUT，正文只含 `stage`、`implementation_sha256` 和 `review_sha256`。每次重新读取，冲突时停止。保留旧单件历史，单件新工具合同用 1.0.1，列表用 1.0.0。
4. 到 `agent_binding` 时，按[原智能体的登记和授权步骤](../../develop/ecommerce-spu-status-core.md)核对归属、原 UUID、启停状态、原有绑定和权限。**人工停用的权限优先于自动绑定**。若原来的单品读取已停用，直接追加 Skill 会因 `agent_grant_missing` 被拒绝，旧绑定保留。先核实本次批准范围，仅在获准后启用原智能体，按项开通所需能力与成员访问权，核对生效项。不要删除原来的拒绝记录来绕过检查。
5. 向 `PATCH /api/v1/admin/agents/{uuid}?env=dev` 提交 `expectedOwnerPluginId` 和包含两个 Skill 及其余旧绑定的完整 `skillIds`。回读原 UUID 和两个启用的绑定。成员还需要同租户角色授予相应的只读权限，Root 身份本身不能代替业务授权。最后核对用户与智能体各自获准的商品范围。
6. 用列表预览核对 `routing` 阶段的原代次、智能体和待发布摘要，再向列表准入路径 PUT。重新 GET 两组准入，均应为 `active` 且指向同一个新路由修订。若冲突，保留旧绑定，重读当前配置并排查差异。登记完成不能代替实际查询。

### 7.3 管理员首次启用商品查询

已有两项技能和已发布路由时，从这里开始。用户在聊天时无需操作这些设置。

1. 核对原成员在电商后台能查看商品。Core 维护者把[已批准的有限范围](../../../../specs/024-ai-engineering-skills/contracts/business-routing-contract.md#spu-defaults)放入该环境的私有只读配置。保留同一个 PowerXECommerce。勿把商品编号、成员信息或配置文件发给模型。
2. 在「智能体管理」编辑原智能体，勾选启用并保存。也可以在已登录的 Root 管理会话调用 `POST /api/v1/admin/agents/{uuid}/enable?env=dev`。若此前已撤权，先核对批准范围。管理员需明确恢复对应成员和智能体的已撤权限，启用操作不会覆盖撤权记录。
3. Core 核对两项技能、路由和安装版本，为指定成员配置查询角色与访问权，补齐智能体缺少的只读权限。任何一步失败均回退本次保存。先按提示核对成员、商品范围或原授权，再重新启用。
4. 用原成员按第 7.1 节分别查询列表、单品状态、总数和补码，确认切换会话后无需重复配置。成功后保留获准的日常设置。

### 7.4 开发回归

从 Mac 的 Core 仓库启动 Home 定向测试，确认执行主机为 `home-pc-ubuntu`，无需另启数据库或常驻服务。

```sh
powerx-home test -- -race -vet=all -run 'TestSPU|TestBusinessReadClarification|TestBusinessLiteralOnly|TestMemberWritesKeepOneTransactionAndDoNotRetainClosedRepositories' ./internal/server/agent/bootstrap ./internal/service/agent_routing ./internal/service/agent_routing/spustatus ./internal/transport/http/admin/agent ./internal/service/iam
```

检查输出中的包名和结果。失败时按任务号查看隔离记录。真实准入在 Core 记录 `skill.routing_admission`，按 `trace_id`、Skill、阶段和成功标志核对。不要打印签名委托或私有审批。

## 8. 预期结果与验收标准

| 提问或动作 | 预期 |
| --- | --- |
| 目前我们最新的有多少个商品，给我前十个就行 | 可查看的总数，按更新时间从近到远列出至多十件 |
| 目前我们有多少个商品？ | 只显示总数，历史与复制均不附带商品明细 |
| 最近更新的 11 件商品 | 提示一次可列 1 到 10 件，保留问题供修改 |
| 按销量列出十件商品 | 说明当前支持按最近更新时间列出，不能编造销量排名 |
| 有效空范围或有效查询没有匹配商品 | 「当前可查看的商品有 0 件。」 |
| 无审批或回执无法核验 | 说明未能核实范围或结果，不猜数量 |
| 同会话补完整编码 | 再核对权限和单件状态，列表授权不能替代单件审批 |
| 刷新并重开最近会话 | 读回原回复，不新增商品读取 |
| 使用原消息与幂等键恢复同一操作 | 应复用原回执，新增读取为零。此项仅在隔离环境验证 |

## 9. 代码实现映射

| 行为 | 入口 |
| --- | --- |
| 两套能力和版本摘要 | [合同](../../../../backend/internal/contract/spustatus/profile.go) |
| 预览、绑定与路由发布 | [准入](../../../../backend/internal/server/agent/bootstrap/spu_admission.go)、[合并](../../../../backend/internal/service/agent_routing/spu_publication.go) |
| 对象范围、签名与返回值 | [交集](../../../../backend/internal/service/agent_routing/spustatus/list_scope.go)、[调用](../../../../backend/internal/service/agent_routing/spustatus/transport.go)、[回执](../../../../backend/internal/service/agent_routing/spustatus/list.go) |
| 回复和展示 | [Core](../../../../backend/internal/server/agent/runtime/business_reply.go)、[管理端](../../../../web-admin/app/utils/agent/businessReply.ts) |
| 回归 | [旧版升级](../../../../backend/internal/server/agent/bootstrap/spu_list_test.go)、[页面](../../../../web-admin/tests/e2e/agent-sessions/session-scope.spec.ts) |

## 10. 常见问题与排障

会话页显示「已连接」只表示聊天连接正常。若没有商品列表，先看本次是否要求补编码、修改件数或更换排序。管理员再核对启停状态、商品查看权、两条路由和当前安装。只有临时验收需要核对授权期限。不要把拒绝、超时或旧记录改写成查空。

## 11. 回滚与风险控制

临时验收结束或明确要求撤销日常设置时，先移除对应商品范围并停用智能体，再撤回对应的授权与专用角色绑定。保留两项 Skill、原智能体、合并路由、会话和审计。遇版本或数据异常，暂停新查询，按原安装任务和恢复点恢复匹配的插件、路由及 Core 组件。不得覆盖新的业务记录。数据恢复另行评估。

## 12. 变更记录

2026-12-23，PowerX Core。增加 Home 四步试用指南与逐步图解。按 6 个会话拆开输入和预期，列出数量超限及销量排序的改问方式，单独核对刷新回读。

2026-12-22，PowerX Core。增加电商 0.4.16 商品列表、可见总数及两项 Skill 的联合验收。
