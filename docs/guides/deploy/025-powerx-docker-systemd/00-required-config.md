# 00. 必须配置项清单（Deploy Required Config）

本清单用于部署前核对“必须配置对象”，避免服务可启动但不可用。

适用范围：
- systemd 部署
- docker 部署（字段语义一致）

---

## 0) 先选部署入口

| 入口 | 设置位置 | 用途 |
|---|---|---|
| 独立镜像包 | `.env` 中的 `DEPLOYMENT_ENV` | 首装时写入实例身份，Compose 自动传递运行参数。见 [镜像包说明](../../../../deploy/powerx/container/README.md) |
| 原生服务及手动配置 | `config.yaml` 中的 `deployment.env` | 固定的实例身份。进程的 `POWERX_ENV` 影响默认端口和开发配置加载，不能覆盖它 |
| 隔离开发实例 | 显式追加 `compose.dev.yml` | 复用运行镜像，只读挂载编译产物。仅设置 `dev` 仍按原方式启动，见 [开发与发布规范](../../../ops/home-development-and-release.md) |

容器由镜像标识，无需手填运行方式。以下手工配置清单不要求独立镜像包用户再配一套原生服务环境文件。

### 端口默认策略

默认值按 `POWERX_ENV` 生效：

| 环境 | web-admin | backend | grpc |
|---|---:|---:|---:|
| dev | 3030 | 8077 | 9001 |
| prod | 3000 | 8080 | 9010 |

覆盖优先级（高 -> 低）：
1. 进程环境变量（`POWERX_WEB_ADMIN_PORT`、`POWERX_BACKEND_PORT`、`POWERX_GRPC_PORT`）
2. setup 保存的端口配置（`/api/v1/admin/setup/status` 可见 `desired_ports`）
3. 配置文件默认值（按 `POWERX_ENV` 选择 dev/prod）

生效语义：
- setup 修改端口后，若 `restart_required=true` 表示当前进程尚未生效，需重启 backend/web-admin。

---

## 1) /etc/powerx/config.yaml（必须）

至少要改下面这些对象（不要使用示例默认值）：

### 1.1 `deployment`

```yaml
deployment:
  env: prod
```

- 必填，只允许 `dev/test/staging/prod`；生产必须明确选择 `prod`。
- 这是 PowerX 实例身份，也是插件 Role/User 命名的唯一环境来源；Schema/Database 名称不随环境改变。
- 不得从 `POWERX_ENV`、`version`、`plugin.dev_mode`、目录名或插件安装元数据推导。
- 配置、setup 与 plugin manager 必须共同消费该字段；只在 YAML 中添加字段不能形成角色隔离。

### 1.2 `server`
- `server.mode`：生产环境建议 `release`
- `server.secret_key`：必须使用本站独立的 32 字节随机 Base64 密钥；手动首装运行 `database init-secrets -config /etc/powerx/config.yaml` 自动生成并保存，无需手动粘贴，详见[手动初始化](manual-secret-initialization.md)。

已有外部密钥管理流程时，也可以自行生成并持久保存：

```bash
umask 077 && head -c 32 /dev/urandom | base64
```

### 1.3 `database`
- `database.dsn`：必须指向真实 PostgreSQL
- 推荐同时核对：`database.host/port/username/password/database`
- 若启用知识库向量能力（pgvector）：目标库必须可用 `vector` 扩展（已安装，且账号具备创建扩展权限或已由 DBA 预装）

### 1.4 `cache`
- `cache.host`
- `cache.port`
- `cache.password`（有密码时必须配置）

### 1.5 `queue.redis`
- `queue.redis.addr`
- `queue.redis.password`（有密码时必须配置）

### 1.6 `auth`
- 手动部署并跳过 Setup 时，先执行 `database init-secrets -config /etc/powerx/config.yaml`（源码开发为 `make init-secrets`），自动保存 JWT 与服务加密密钥，之后执行迁移。重复执行保留有效原值；完整步骤见[手动初始化](manual-secret-initialization.md)。
- 普通 `migrate/status` 只验证迁移所需配置，不要求 JWT 或服务加密密钥；迁移不会自动生成密钥。Core、seed 等运行入口仍严格校验；显式升级模式仍保留完整预检。
- 首次安装（install.status=uninstalled/configuring 且 allow_without_db=true）无需用户手动配置 JWT 密钥，可直接进入 `/setup`。此阶段只运行安装/健康接口，不开放登录或 STS 签发服务。
- Setup 在数据库初始化前自动生成 32 字节加密随机密钥，保存到实际运行配置的 `auth.jwt_secret`；重试、后续完整服务启动与 migrate/seed 使用同一值。页面不显示或要求用户输入密钥。
- 已有有效配置保持不变。显式 `POWERX_AUTH_JWT_SECRET`继续优先使用，必须有效；多副本部署应预先提供同一个受保护密钥。不要每次启动重新生成，也不要提交真实密钥到 Git。
- JWT 环境变量只接受 `POWERX_AUTH_JWT_SECRET`。出现旧名 `CORE_X_AUTH_JWT_SECRET` 或 `CORE_X_JWT_SECRET`（包括空值或与新名相同的值）会明确报错，不做兼容或回退。部署新版本前同步把环境文件中的变量名改为新名称，保留原密钥值并删除旧变量。
- 已安装环境仍严格拒绝空值、公开默认值和占位值；不会通过重新启动自动换钥。历史部署的密钥更换属于受控升级操作，会使旧用户/客户 JWT 和 STS 失效，需要重新登录/交换凭证。

### 1.7 `media.s3`（启用对象存储时必须）
- `media.s3.endpoint`
- `media.s3.bucket`
- `media.s3.access_key`
- `media.s3.secret_key`

---

## 2) /etc/powerx/powerx.env（必须）

来源模板：`backend/.env.example`（打包后在 `dist/.../config/powerx.env`，兼容保留 `powerx.env.example`）

至少确认：
- `POWERX_ENV`
- `POWERX_LINKS_ROOT`（默认 `/opt/powerx`）
- `POWERX_RELEASES_ROOT`（默认 `/opt/powerx/releases`）
- `POWERX_RUNTIME_ROOT`（默认 `/etc/powerx`）
- `POWERX_CONFIG`（建议 `${POWERX_RUNTIME_ROOT}/config.yaml`）
- `POWERX_HTTP_PROXY_BASE` 或 `POWERX_INTERNAL_GATEWAY_BASE_URL`（插件后端访问宿主网关的内部基址，常见为 `http://127.0.0.1:8080`）
- `POWERX_PUBLIC_BASE_URL`（插件前端浏览器访问宿主的公网 HTTPS 地址）
- `POWERX_PUBLIC_WS_ORIGIN`（插件前端浏览器访问宿主 WS 的公网 WSS origin）
- `DATABASE_DSN`
- `REDIS_ADDR`
- （Docker 内置库模式）`POSTGRES_DB` / `POSTGRES_USER` / `POSTGRES_PASSWORD`

推荐示例（生产）：

```env
POWERX_HTTP_PROXY_BASE=http://127.0.0.1:8080
POWERX_PUBLIC_BASE_URL=https://agent.example.com
POWERX_PUBLIC_WS_ORIGIN=wss://agent.example.com
```

说明：
- `POWERX_HTTP_PROXY_BASE` 是宿主内部代理地址（常见为 `http://127.0.0.1:8080`），不用于浏览器端 WS 合同注入。
- 插件安装生成的 `host-values.yaml` 会使用内部地址生成 `PX_GATEWAY_BASE_URL`，使用 `POWERX_PUBLIC_*` 生成 `NUXT_PUBLIC_POWERX_CORE_BASE/NUXT_PUBLIC_WS_ORIGIN`。
- 兼容旧变量：未设置 `POWERX_PUBLIC_BASE_URL` 时会回退到 `POWERX_GATEWAY_BASE_URL`；未设置 `POWERX_PUBLIC_WS_ORIGIN` 时会回退到 `POWERX_GATEWAY_WS_BASE_URL`。

Docker 模式建议新增：
- `POWERX_HOST_CONFIG_DIR`（建议 `/etc/powerx`）
- `POWERX_HOST_DATA_DIR`（建议 `/var/lib/powerx`）
- `POWERX_CONFIG`（建议 `/etc/powerx/config.yaml`）

---

## 3) web-admin 环境变量（按需）

来源模板：`web-admin/.env.example`（打包后在 `dist/.../config/web-admin.env`，兼容保留 `web-admin.env.example`）

最常用必改项：
- `POWERX_BACKEND`（指向 backend 地址）
- `NUXT_PUBLIC_WS_ORIGIN`（浏览器可达的 ws 或 wss 地址）和 `NUXT_PUBLIC_WS_PATH`（路径，默认 `/api/ws`）

如果 web-admin 仍与 backend 共用 `/etc/powerx/powerx.env`，请确保 service 与实际变量来源一致。

---

## 4) 部署前最小核对（建议逐条打勾）

- [ ] `/etc/powerx/config.yaml` 中 `server.secret_key` 已替换
- [ ] 手动 `init-secrets`／首次 Setup 已保存独立 JWT 密钥，或已配置有效的外部签名密钥
- [ ] `/etc/powerx/config.yaml` 中 `deployment.env=prod` 已明确配置并通过校验
- [ ] PostgreSQL 可连通（`database.dsn` 正确）
- [ ] Redis 可连通（`cache` 与 `queue.redis` 正确）
- [ ] `/etc/powerx/powerx.env` 已从模板复制并改成真实值
- [ ] web-admin 的后端地址和浏览器 WebSocket 地址、路径均正确
- [ ] Docker 宿主机目录已准备：`/etc/powerx` 与 `/var/lib/powerx/{postgres,redis,uploads}`
- [ ] 启用插件安装时，数据库管理员账号具备创建受限 Role/User 与 Schema/Database 的权限
