<h1><img src="./docs/assets/readme/powerx-wordmark.svg" alt="PowerX" width="150" /></h1>

**企业数字化与智能化的开源底座。**

用业务插件把客户、会话和流程管起来，再让智能体在同一套权限下查数据、跑流程、调用业务能力。这个仓库是 PowerX Core，包含服务端和管理后台。

[快速开始](#快速开始) · [插件开发](https://powerx-doc.artisan-cloud.com/zh/developers/) · [产品官网](https://artisan-cloud.com/products/powerx-base) · [English](./README-en.md)

## 一套底座，两类能力

```mermaid
flowchart TB
    Apps["业务应用：SCRM · CRM · 电商 · MediaX Studio"]
    Gateway["能力注册与授权调用"]
    subgraph Core["PowerX Core"]
        direction TB
        Digital["数字化：租户与权限 · 插件运行时 · 事件与调度"]
        Agent["智能化：模型与知识 · 工作流 · 智能体"]
        Agent -->|"沿用租户与权限"| Digital
    end
    Apps <-->|"业务能力"| Gateway
    Gateway <--> Core
```

应用保留自己的数据、界面和业务规则。Core 提供共用的租户、权限和运行能力，工作流与智能体通过授权接口调用插件，不直接读写插件数据库。

## SCRM：从沟通入口到业务执行

[SCRM](https://github.com/ArtisanCloud/PowerXPluginSCRM) 是 PowerX 生态的重点业务入口：员工在这里处理客户会话、协同跟进，也可以从对话发起跨应用任务。

例如，员工在 SCRM 说：“用这个视频链接，按品牌模板做一版重构。”

```mermaid
flowchart TB
    Staff["员工在 SCRM 发出请求"]
    Agent["PowerX 智能体：确认素材、模板与参数"]
    Run["MediaX Studio：执行视频重构"]
    Result["SCRM：查看进度与结果"]
    Staff --> Agent
    Agent -->|"按授权调度"| Run
    Run -->|"任务状态与产物"| Result
```

这是跨应用的**场景示意**，不是 Core 自带的一键演示。实际可用能力取决于插件版本、集成配置和租户授权。

## 产品实景：智能体工作台

![PowerX 智能体工作台：对话与会话历史](https://raw.githubusercontent.com/ArtisanCloud/PowerXDoc/91e8b1342ac5187c350b2f0a2f4aa49dbaffd4ad/docs/website/public/images/readme/zh/agent-workspace-dark.png)

*这是 PowerX 管理后台的智能体工作台，不是上方 SCRM 场景的运行截图。另见[插件市场界面](https://powerx-doc.artisan-cloud.com/images/readme/zh/plugin-market.png)。*

<details>
<summary>开发者视角：智能体如何调用业务能力</summary>

```mermaid
flowchart TB
    Entry["业务入口：请求与身份"]
    Context["PowerX：租户与会话上下文"]
    Agent["智能体：理解意图，按需编排工作流"]
    Gate["能力网关：解析能力并校验授权"]
    Plugin["业务插件：按自身规则执行"]
    Trace["PowerX：返回结果并记录执行"]
    Entry --> Context --> Agent --> Gate --> Plugin --> Trace
```

应用决定提供哪些能力，PowerX 负责在租户和授权边界内调度。上图是逻辑链路，不是具体部署拓扑。参见[网关契约](https://github.com/ArtisanCloud/PowerX/blob/develop/docs/guides/develop/gateway_contract.md)与[插件开发指南](https://powerx-doc.artisan-cloud.com/zh/developers/)。

</details>

## 快速开始

| 你想做什么 | 从这里开始 |
| --- | --- |
| 在服务器上部署并体验后台 | [用 XDocker 部署](https://powerx-doc.artisan-cloud.com/zh/guides/xdocker.html)，无需在服务器上编译 Go 或 Nuxt |
| 修改 PowerX 源码或本地联调 | [本地开发启动](https://powerx-doc.artisan-cloud.com/zh/guides/local-dev.html)，配置依赖并启动后端和管理后台 |
| 已有 PowerX，想接入自己的业务 | [开发第一个插件](https://powerx-doc.artisan-cloud.com/zh/developers/)，从本地初始化到安装验证 |

第一次跑起来，可以先登录管理后台，打开「开放市场 → 插件市场」，查看当前环境的插件、版本和启用状态。

## 仓库导航

| 目录 | 用途 |
| --- | --- |
| [`backend/`](./backend) | Go 服务端、API、数据迁移和插件运行时 |
| [`web-admin/`](./web-admin) | Nuxt 4 管理后台 |
| [`deploy/`](./deploy) | 部署相关配置 |
| [`docs/`](./docs) · [`specs/`](./specs) | 仓库内的开发运维说明、功能规格与验收 |

有可复现的问题，欢迎提交 [Issue](https://github.com/ArtisanCloud/PowerX/issues)；业务合作请走[官网](https://artisan-cloud.com/products/powerx-base)。

## 许可证

PowerX Core 采用 [Apache License 2.0](./LICENSE)。插件独立发布，许可不随 Core 继承；CRM、MediaX Studio 等商业插件不随核心一起开源，功能、交付及二次开发权限以各插件的版本和授权为准。
