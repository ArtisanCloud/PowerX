# 原生安装的路由与媒体增量升级

仅适用于部署环境 dev 的后端 2e5d4abe8fdf1514b73d91f42d11b5f6fa582b93 或 prod 的后端 076ccfa7c75b2d359b84e330d49c6b2c5d443de7。部署方须先核对运行程序的发行清单、校验值和原版本，管理端的提交号不能代替后端。其他来源需独立核验。保留容器升级和开发演练各自的入口。

1. 依照 [数据变更与正式发布](home-development-and-release.md) 先在隔离库验证恢复和回退。按同一提交编译 database 工具及应用，核对迁移登记摘要。工具编译时须为 main.commit 注入完整目标提交。先验 dev，再用相同制品验 prod。
2. 使用原生安装根作为 --data-dir，需有 backend、plugins/installed 和 storage。核对 backend/powerx、配套构建清单和来源提交。独立 runner 不作为数据挂载证明，停写前仍须独立检查服务与后台进程。配置文件必须私有且与运行配置相同。核对实际 DSN、数据库名和部署环境，保留账号和凭据。仅在原生增量模式下显式传入 --native-database。只读计划命令如下。

```sh
database migrate --action plan --source-sha "$SOURCE_SHA" --target-release "sha-$TARGET_SHA" --config "$CONFIG" --data-dir "$INSTALL_ROOT" --native-database "$DATABASE"
```

3. 计划仅应有一项 native_routing_media。若有阻断项或表已有行，停止并重新评估。停止全部相关写入，确认可恢复备份、原程序和配置，复核计划。将 --action plan 换成 --action apply，追加 --confirm-offline 和 --expected-plan "$PLAN_HASH"。计划变化时重新审核，禁止重置履历或绕过保护。
4. 事务只补齐七张路由表、一张模型绑定表、五个媒体列、三个审批列和相关索引。沿用平台升级履历表。旧业务表锁冲突立即失败，失败时核查运行记录。再次计划应为 up_to_date，核对原有数据和插件。应用恢复前确认原版本能兼容新增结构。需要恢复时保持停写，按演练恢复一致备份，不删除已产生业务数据的表。放行定时清理前另核对保护和可恢复范围。
