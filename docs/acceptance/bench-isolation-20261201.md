# 压测职责隔离验收

2026-12-01。目标是将压测作为独立进程职责，与普通机器人客户端分离；不改变原计划、分母、阈值、SID/Ack、取消、顺序及不重投语义。不做多机编排、KCP 或容量压测。

## 当前职责

- `cmd/txbot` → `internal/app`：有限 lobby/replay 场景。
- `cmd/txbench run` → `internal/bench`：压测参数、Ready/预热、固定窗口与关闭装配。
- `internal/bench/load`、`internal/bench/report`：固定计划、互斥账本和 HdrHistogram；普通入口不依赖它们。
- `modules/player`：HTTP Login → AccountReady → 已有角色或 CreateRole → RoleLogin/Ready。返回的 Session 由调用方关闭，共享 HTTP/Due Client 由装配方持有；接入失败仍返回已创建的 Session，避免泄漏。
- `modules/session`、`modules/transport`：继续复用原取消、有限在途、响应关联、SID 回放与 Due Client。它们不读取压测计划或统计参数。
- `internal/config`：普通场景参数及共享接入 flags；压测计划配置只在 `internal/bench`。

`txbench` 是 txbot 工程的独立二进制，不是新增后端集群节点。普通命令删除 `--scenario traffic`、`--connections`、`--duration`、`--ramp-interval`，不保留兼容入口。测试工具 `tests/lobby-local.py --scenario traffic` 仅是验收场景选择，实际构建并调用 `cmd/txbench run`。

## 本轮验证

先新增普通入口拒绝压测参数的测试，观察旧实现失败；拆分后该测试和迁移的压测配置断言通过。已有计划、账本、取消、发送顺序与关闭测试整体迁入新包，未删除有效断言。

- `GOCACHE=/private/tmp/tx-go-build go test ./... -count=1`：通过。
- `GOCACHE=/private/tmp/tx-go-build go test -race ./internal/bench/... ./internal/app ./modules/session -count=1`：通过。
- `go list -deps ./cmd/txbot ./modules/player ./modules/session`：未包含 `internal/bench`、`scenarios/traffic` 或 HdrHistogram。
- Python 验收入口语法检查通过。
- 后置只读审查无必修项。

正式源码入口的有限验收：

| 入口／场景 | 实际结果 | 构建边界 |
|---|---|---|
| txbot / lobby | 新账号建角、既有角色登录、Bag/Rank、Notify→Pong、Ack 均通过 | 普通服务端构建 |
| txbot / replay | 原 SID 短断回放及现有接入隔离断言通过 | 普通服务端构建 |
| txbench / traffic | 4 会话×2 秒，上行 160/160、下行 400/400；P99 1.297 ms；未发、顺序错误、超期均为 0 | `txbench` 标签，`TXBENCH_PING_EXTRA_DOWN_COUNT=alternate` |

三次运行的 Login/Gate/Game 退出码均为 0，依赖容器已回收。包摘要、进程状态、实际结果见 [JSON 证据](bench-isolation-20261201.json)。没有用历史结果充当本批验证。

## 未覆盖的边界

本批不重复 Gate 重启的正式进程验收；该测试已迁共享 player API、编译通过，常规测试未设置环境时跳过。旧 CID、请求取消和关闭仍有现有 session 回归，本批未扩大服务端验证范围。

4 会话有限样本不证明万连容量。统计截止仍为窗口后 10 秒，Due 资源回收另计；故障下总关闭期限、服务端所有队列丢弃和邮箱最终归零仍未由本样本证明。多进程全局身份、统一窗口、直方图导出合并和取证留待 T3-D1/D2。
