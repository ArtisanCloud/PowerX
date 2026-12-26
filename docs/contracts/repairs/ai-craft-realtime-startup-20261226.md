# AI Craft 启动时的 WS Bus 主题注册告警

2026-12-26，北京时间。交给 AI Craft 后端和发布负责人。范围限于移除启动时的旧注册请求，保留用户订阅鉴权和业务事件传输。

## 现场与归属

200 的 dev、prod 安装了相同的 AI Craft `0.1.83-rc.29`，两份 `backend/bin/plugin` 的 SHA-256 均为 `7b5f98ddfe60a863c38943037d1c04304f8b0428dc4b0bb4a42e91b96d5eef20`。本次只读检查按 `plugin.runtime` 和插件 ID 过滤，排除了同一条日志的 stdout 副本。

| 环境 | Core 提交 | 采样时段 | 启动告警 | Home 隔离回归任务 |
|---|---|---|---|---|
| dev | `2e5d4abe` | 11:38:15–11:38:37 | 1 次 | `7e013cc2b1924f73b5372c5cd6022803` |
| prod | `076ccfa7` | 11:39:48–11:40:10 | 1 次 | `e4ed33007b9f410c91740adac9f68308` |

两边都先出现 `STS token provider is required for bearer mode`，接着是 `PUBLISHER_NOT_CONFIGURED` 和 `WS bus topic registration failed`。后续均已观测到服务凭据发起的 `com.corex.runtime.realtime.stream` 调用。仅凭启动告警或订阅请求无法判断某条消息是否到达浏览器。

Home 插件 `backend/cmd/plugin/main.go` 在 `manifest.Register` 后无条件调用 `fwwsbus.RegisterTopics`。Framework v0.0.31 的 `runtime/wsbus/factory.go` 用 `NewHostPublisher` 建客户端时没有传入 TokenProvider。Bearer 模式在本地构造阶段失败，尚未发送这次注册请求。该旧接口成功时会请求 Core 的 `/admin/runtime/ws-bus/grant` 写入授权，和当前实时通道的业务需求不符。

## AI Craft 后端修改

[候选补丁](ai-craft-realtime-startup-20261226.patch) 只涉及插件入口。Home 分支 `007-agent-business-runtime` 基线为 `a18ad579`，入口有既有改动。已在下列源文件上执行 `git apply --check`，未写入插件，未编译或发布补丁。源文件 SHA-256 为 `3e4f39f7b71baf8e9250e3fa9e8fb61a240b2d4d8513e9127c071b416236e36f`。若入口已变化，请按意图合并，保留同文件其他改动。

```sh
cd /data/workspace/X/CraftWorkspace/com.powerx.plugin.ai-craft
patch=/data/workspace/X/PowerX/Core/PowerX/docs/contracts/repairs/ai-craft-realtime-startup-20261226.patch
git apply --check --whitespace=error "$patch"
```

1. 删除入口的 `fwwsbus.RegisterTopics` 调用和对应的失败日志分支。只在 `!codeOnly && ProviderModeLocal` 分支读取 Event Fabric 主题、按原顺序回退并调用 `bootstrapEventFabricTopics`。保留 manifest 注册。不要给旧调用补管理令牌、扩大权限或过滤日志。
2. 保留 `openRealtimeHub` → `NewRealtimeService` → `NewRemoteHub`，继续使用服务身份、`ai_craft.realtime.v1`、`com.corex.runtime.realtime.service_publish` 和 `com.corex.runtime.realtime.stream`。delegated 初始化失败要显式报错。保留可靠事件、TaskBus 和 Local 分支。
3. 保留插件自己的 `internal/transport/http/admin/runtime_ops/ws_bus_grant.go`。浏览器经 `/_p/com.powerx.plugins.ai-craft/api/v1/admin/runtime/ws-bus/grant` 请求当前用户的主题范围和过期时间。插件日志里可能只显示去掉代理前缀的路径。不能按 URL 全局禁止授权请求。保留插件 WS 握手、订阅及逐条发送时的租户和成员权限校验。

依据为插件 `docs/contracts/host-realtime-return.md` 和 [Core 实时事件合同](../realtime-service-v1.md)。

## 插件团队验收顺序

1. 在插件的 Home 隔离测试任务中，从 `backend` 运行下方回归。另补一项**经过启动组装**的回归，覆盖 delegated Bearer、API Key、Local 及 code-only。模拟 Host 统计启动时的出站请求，断言没有调用旧 grant，Local 仅在允许时准备 Event Fabric 主题。单测只调用 `openRealtimeHub` 无法覆盖此次回归。

```sh
go test -count=1 -v -run '^(TestRealtimeStartupHostScopeCredentialsAndActualReturn|TestWSGrantUsesProofTopicScopeBoundExpiryWithoutHostACLWrite|TestDelegatedWS.*|TestRuntimeEventBridge.*)$' ./cmd/plugin ./internal/transport/http/admin/runtime_ops ./internal/transport/http/wsbus
```

2. 按插件发布流程先上 200 dev。限定本次启动时间和新版本，检查下方日志，记录插件自动启用、API 健康和页面可用。用专用测试身份订阅允许的主题，发送一条不触达客户的隔离测试事件。比对同一事件 ID 的 Core 接受记录和浏览器收件，重连后再测。其他租户及已撤权账号不得收到。禁止向真实客户发送消息或以刷新页面代替收件验证。
3. dev 通过后由插件发布负责人按授权晋升相同制品，核对 SHA-256，在 prod 复查版本、原租户绑定、启动日志与正常业务回执。缺少可关联的收件记录就保留为待验。若启动、权限或回送异常，停止晋升并按插件原流程回退到上一可用版。

## 200 只读启动检查

在 200 的 Bash 中使用有日志读取权限的账号。下方给出 dev 的故障样本，应退出 1。复验时更新四个变量，生产单元为 `powerx-backend`。时间窗只覆盖一次完整启用，避免跨版本混算。退出 0 只说明该窗口未见这些启动告警或注册尝试，1 表示命中，2 表示缺少版本或插件日志，其他错误需排查采集。还要独立确认启用成功及业务收件。

```bash
unit=powerx-dev-backend
since='2026-12-26 11:38:15'
until='2026-12-26 11:38:37'
version=0.1.83-rc.29
set -euo pipefail
: "${unit:?}" "${since:?}" "${until:?}" "${version:?}"
journalctl -u "$unit" --since "$since" --until "$until" --no-pager -o cat |
python3 -c '
import collections, json, sys
plugin = "com.powerx.plugins.ai-craft"
mark = "[plugin-enable] id=" + plugin + " ver=" + sys.argv[1] + " "
counts = collections.Counter()
for line in sys.stdin:
    try:
        row = json.loads(line)
    except ValueError:
        continue
    if not isinstance(row, dict):
        continue
    msg = str(row.get("msg", ""))
    if msg.startswith(mark):
        counts["enable_records"] += 1
    if row.get("module") != "plugin.runtime" or row.get("plugin_id") != plugin:
        continue
    counts["runtime_records"] += 1
    text = str(row.get("line", ""))
    for key in ("PUBLISHER_NOT_CONFIGURED", "failed to initialize wsbus host client",
                "WS bus topic registration failed", "wsbus host register start"):
        if key in text:
            counts[key] += 1
print(dict(counts))
if not counts["enable_records"] or not counts["runtime_records"]:
    sys.exit(2)
sys.exit(int(any(v for k, v in counts.items() if not k.endswith("_records"))))
' "$version"
```

## PowerX 已完成的边界验证

上述两个已部署 Core 提交各通过 4 项 Home 隔离测试，覆盖服务凭据与作用域隔离、实时事件内容与在线撤权、WebSocket 凭据处理及带身份的代理升级。未改 Core 鉴权、服务器授权、DNS 或证书。未执行插件补丁后的联调。历史记录中的 `stream interrupted` 需结合具体连接关闭原因判断，不纳入本启动告警的消除标准。
