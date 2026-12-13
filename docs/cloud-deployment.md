# 原云端构建与压测记录

当前 [制品交付、运行与取证](../../txe2e/bench/README.md)由 txe2e 维护。txbot 负责 txbench 发流及同包汇总。2026-12-03 云端阶段已结束，以下数据只对应各自归档，不能作为 P1～P3 的实测结论。

## 原始制品与取证

[单 Gate 交付](acceptance/linux-ack-package-20261201.md)和[双 Gate 交付](acceptance/linux-dual-gate-package-20261202.md)分别记录当时的 Linux 包与资源。跨机运行时按实际归档、配置与进程预算解读。[最后 Ack 与零丢失](acceptance/server-evidence-20261201.md)的范围为已发探针闭合与在线邮箱裁剪。控制和回收问题见[双 Gate 控制记录](acceptance/cloud-control-and-dual-gate-20261202.md)。

## 双Gate对照编排

原构建由单个 Login 指派两台 Gate，两个 Gate 各 P8、Game P6、两个发生器各 P8。20/50 的 6000 会话、180 秒通过，7000 和 8000 的响应 P99 超标。核对[部署记录](acceptance/cloud-dual-6000-20261202.md)与[逐轮汇总](acceptance/cloud-dual-ceiling-20261202.md)。这组通过点不能直接推断长期稳态上限。

## 下行比例

20/20 每个 Ping 返回一个 Pong。20/50 在每个 Pong 前交替返回 1、2 条 Notify。原[接线记录](acceptance/pong-mode-20261202.md)和[20/20 对照](acceptance/cloud-pong-8000-20261202.md)记录了当时 8000 会话、180 秒的实测。Gate 内部往返取样只适用于对应诊断构建，前 30 秒细分复验止于本地准备。完整 CPU、时延、连接数边界与未完成项见[压测报告](acceptance/cloud-final-report-20261202.md)。
