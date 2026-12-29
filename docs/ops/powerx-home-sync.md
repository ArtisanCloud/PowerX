# 怎样让各项目使用同一份 Home 开发约定

日常调试请读[轻量开发与发布约定](powerx-home.md)。本页供维护文档、脚手架和插件仓库的人使用。**先改 Core 原文，再更新 Framework 模板和已接入的项目，最后用同一份原文检查所有副本。** 校验不启动服务，也不会写入其他仓库。

## 改动应该放在哪里

| 内容 | 维护位置 | 其他项目怎样获得 |
|---|---|---|
| 共同约定 | PowerX Core 的 `docs/ops/powerx-home.md` | 在获准仓库保存相同内容的实体文件，使用 UTF-8 和 LF，连同两个入口一起评审 |
| Agent 的最小提示 | Core 根目录 `AGENTS.md` 中 `powerx-home:begin` 到 `powerx-home:end` 的整段 | 每个项目只保留一段。自动生成的文件放在 `MANUAL ADDITIONS` 区内。单数 `AGENT.md` 也要直接链接本地说明 |
| 新项目默认文件 | Framework 根目录的两个入口和同路径说明 | 通过 `root-agents` 同步到 `scaffold/templates` 和 `tools/cli/internal/templates/data`，再用现有生成器验证 |
| 主机、端口、启动命令、鉴权、验收和回退 | 对应项目的操作说明及项目规则 | 放在公共段落之外，保留原有管理者与更严格的约束。不要把这些信息复制进通用模板 |
| 插件的轻量开发命令 | Framework 的 `tools/cli` 维护 `px-plugin dev runtime --target <目标>`，v3 的 `px-plugin home` 保留为 Home 兼容入口 | 按版本验证工具，项目按授权单独登记。同步文档不会安装工具、创建配置或启停服务 |

全局 Agent 规则只负责指路。有 Mac 会话入口和 Home 主工作区时，两处都要能找到约定。核对工作区、分支、实际管理者和授权，不修改归档、验收基线、部署目录和未获准仓库。

Framework 新版命令、配置和错误码以对应发布版本的 `docs/ops/dev-runtime.md` 为准。下方校验只核对 v3 约定，不能代替目标选择及调度回归。

## 更新已有项目

1. 在 Core 修改原文。内容升级时更新正文版本和 Agent 公共段落中的版本。先审查与上次的差异，再向本次获准的各仓库分发。
2. 在目标仓库保存原文。仅替换 `AGENTS.md` 的公共段落，首次接入时插入一次。单数入口已有项目规则时只加文档链接，缺少时新建入口并指向 `AGENTS.md`。保留项目自己的内容和暂存状态。使用 `Docs/operations` 的文档工作区沿用该目录并调整两个相对链接。
3. 将项目根目录传给下方校验器。同步旧插件文档时不执行 `px-plugin init` 或 `px-plugin home init`，不覆盖项目的整个 Agent 文件。框架版本升级、全局提示修改、发布新模板均不会自动回写旧插件。

## 更新新插件模板

在 Home 的 **Framework 隔离源码快照** 中操作。先确认当前版 `scripts/sync-templates.mjs` 支持 `--agents-only`。旧脚本会忽略陌生参数，切勿用旧脚本执行定向写入。

```bash
set -eu
grep -q -- '--agents-only' scripts/sync-templates.mjs
node scripts/sync-templates.mjs --agents-only
node scripts/sync-templates.mjs --agents-only --check
```

只评审三个源文件和两处各三个 `.tmpl`。正式集成前仍运行原有的 `node scripts/sync-templates.mjs --check`。全量检查报告其他组件差异时按所属项目处理，禁止为消除告警覆盖业务模板。

## 验证生成和跨项目同步

在 Home 隔离目录中执行。将 `core`、`framework`、`existing` 换成已核对的快照路径。构建时使用 Framework 原有 Go 工作区和依赖。重复验收使用新的空目录。

先按[插件怎样选择 Framework 依赖](powerx-home.md#插件怎样选择-framework-依赖)核实 Go、管理端和客户端的正式版本，在当前 Shell 设置下方三个版本变量。显式传参能避免脚手架默认值落后或自动发现附近的源码。`PX_TEST_FRAMEWORK_CHECKOUT` 只供联调测试读取，不参与生成项目的依赖选择。

```bash
set -eu
core="$PWD/core"
framework="$PWD/framework"
existing="$PWD/existing-plugin"
work=$(mktemp -d)
: "${PX_PLUGIN_FRAMEWORK_VERSION:?请指定已核验的 Go 模块版本}"
: "${PX_PLUGIN_FRAMEWORK_ADMIN_REF:?请指定已核验的管理端版本}"
: "${PX_PLUGIN_FRAMEWORK_CLIENT_REF:?请指定已核验的客户端版本}"
unset POWERXPLUGIN_USE_LOCAL_FRONTEND
python3 "$core/scripts/dev/test_check_home_docs.py"
(
  cd "$framework"
  node scripts/sync-templates.mjs --agents-only --check
  PX_TEST_FRAMEWORK_CHECKOUT=/data/workspace/X/PowerX/Core/Plugins/PowerXPlugin \
    go test -count=1 ./tools/cli/internal/home ./tools/cli/cmd -run '^Test(Home|Init|ConfigureFrameworkOnly)'
  go build -o "$work/px-plugin" ./tools/cli/cmd/px-plugin
  "$work/px-plugin" home --help
)
"$work/px-plugin" init com.example.home-docs --directory "$work/sample" \
  --backend go-gin --admin nuxt --git-init=false --init-config=false \
  --framework-version "$PX_PLUGIN_FRAMEWORK_VERSION" \
  --framework-admin-ref "$PX_PLUGIN_FRAMEWORK_ADMIN_REF" \
  --framework-client-ref "$PX_PLUGIN_FRAMEWORK_CLIENT_REF"
python3 "$core/scripts/dev/check-home-docs.py" --framework "$framework" \
  "$existing" "$work/sample"
```

已有多个项目时在命令末尾逐个追加项目根路径。校验器只读取传入的项目和自身所在的 Core，不自动扫描机器。它检查文档字节、主入口的公共段落、单数入口链接、两套模板的一致性。Framework 的原生检查另行比对源文件与生成规则。输出中的 `FAIL` 会给出项目和原因，返回非零。记录版本、SHA-256、已检查的目录和失败项，核对本次生成目录后清理测试文件。

**验收范围**　文档一致只代表对应快照拿到了规则。生成项目通过还需实际发布包含模板的工具版本，其他人才能从该版本生成项目。运行验收另需核对实例、授权、变更组件、业务回读和回退结果。
