# PowerX 原生部署的索引维护

仅供同机运行两套 PowerX、共用 PostgreSQL 16 的 200 原生部署使用。使用已有 cron 和本地 peer 认证，不需要安装扩展、开新端口或重启 PowerX。此任务独立于管理端的表缩容计划，不能通过修改数据库目标容量来开关。

## 执行条件

北京时间每天 02:15 检查两库的系统目录，只评估两张能力调用表的 19 个已登记 B-tree 定义。默认执行脚本只读。仅计划入口 `--daily` 允许重建，执行窗口为 02:00 至 06:00，05:50 起不再接新任务，不在白天补跑。

- 索引至少 256 MiB，估计可收回量至少 128 MiB 且占当前大小的 40%。预算取行数估计较大值乘以两倍的对齐键宽与 32 字节开销之和，再加 1 MiB。统计缺失、过期或修改过多时跳过。估算用于筛选，实际收益取重建前后的文件大小差。
- 同一物理索引连续三个自然日命中才可执行。同日重复采样不累计，断档、文件或定义变化重计。两库合计每天最多选一个，按预计收益排序，同一索引完成后冷却 7 天。
- 复用发布锁、保留任务锁和 Core 数据库维护会话锁。表维护运行中或十分钟内到期、长事务、备份、复制、清理冲突、服务异常、磁盘或 WAL 保护不通过时跳过。首次部署前确认数据库和 WAL 使用同一文件系统、主机时区为 Asia/Shanghai。部署需绑定实际主机、集群和数据库 OID。
- 只执行单个 `REINDEX INDEX CONCURRENTLY`。锁等待上限 4 秒，语句上限 5 分钟。监测服务响应、磁盘、WAL 和本次会话造成的等待。失败只取消本次命令。任何执行结果不明的情况保留 pending，停止自动重建，禁止自动删除或盲重试。明确未取得锁则下一晚重新判断。

## 安装与检查

在 Home 用工作站 test 调度运行 `python3 -B -m unittest discover -s scripts/ops/powerx-index-maintenance`。提交冻结后只安装校验过的 maintain.py 到 `/opt/powerx-ops/index-maintenance/`。状态目录 `/var/lib/powerx-index-maintenance/` 归 root，权限 0700。首次手动建立 binding.json，包含 hostname、cluster（system_identifier 字符串）、powerx_pro 和 powerx_dev（整数 OID）。state.json 初始为 JSON 对象，可按已核验的历史回执填入 cooldown，键为数据库名和索引名以点连接，值为成功时间的 Unix 秒。升级不得覆盖状态。

先执行 `/usr/bin/python3 -IB /opt/powerx-ops/index-maintenance/maintain.py --check` 核验绑定、服务、索引及候选数量。通过后安装 powerx-index-maintenance.cron 到 `/etc/cron.d/powerx-index-maintenance`，root 所有、0644。用 `journalctl -t powerx-index-maintenance` 查看结果。状态只保留最新观测、冷却记录和最近 30 条重建回执。

## 故障与回退

先停用本任务的 cron 条目，保留状态与回执。已开始的任务需先核对 pg_stat_progress_create_index 和目标会话。按 pending 中的数据库、原 OID、表、索引定义和约束，核实有效索引、依赖及是否有无效副本。人工完成核验和必要处置后，存档原状态，补记成功冷却时间或确认原索引完好，再移除已解决的 pending。禁止按名称后缀批量清理。停用调度不需要还原已经有效的等价索引。
