# 最终 Ack 与已发消息零丢失取证

日期：2026-12-01。只补齐既有 txbench 编排和本地回归，不租机、不发起负载、不改 Due fork 或生产链路、不提交。

## 正式调用映射

| 证据 | 真实调用方 | 使用边界 |
|---|---|---|
| 活动 SID、积压条数/字节 | txgame `services/gate/registration.go` → 内嵌邮箱 `msgqservice.Start` → `RegisterMailboxMetrics` → `BacklogSnapshot` | 只读在存活 SID 上统计；无来源或会话已清理也会导出零，因此必须同时验证预期活动 SID 数 |
| `tx_msgq_downlink_published_total{kind="session"}` | Game node 原生 Reply → Due Gate 下行委托 `Network.push` → `PubSession` → `RecordMsgQPublish` | 当前探针单播正式窗口的接纳增量；基线在所有预热结束后采集 |
| `tx_msgq_downlink_publish_errors_total{kind="session"}` | 同上 `PubSession` 返回错误 | 本轮独立进程要求从开始至最终均为零；不能覆盖进入邮箱前的所有错误，因此同时检查客户端闭合 |
| `tx_msgq_replay_reclaimed_sessions_total` | `reclaimReplayBacklog` → `RecordReplayReclaim` | 水位淘汰必须为零；单 SID 溢出还会造成发布错误/活动 SID 数减少 |
| 最终 Ack | txbot `Session.FlushAck` → Gate `control.go` → 本地 `stream.Ack` → 邮箱裁剪 | 本地发送成功不代表已裁剪，最终由 Gate 关闭前采样确认 |
| 上下行严格闭合 | txbench LoadLedger、traffic.Observer | `Sent == Completed`，预期下行等于按序消费下行，Pending/Invalid 为零；无实际发流不能通过 |

`tx_agent_uplink_total`、`tx_agent_downlink_*`、`tx_rpc_stream_*`、`tx_rpc_tell_queue_full_total`、`tx_actor_tell_mailbox_full_total`、`tx_msgq_publish_queue_full_total` 的相关 Record 函数在当前正式路径没有调用。保留导出不等于有效观测，本次不清理这些无关历史指标，也不将其零值用于验收。角色广播指标不是本轮精确会话单播的替代。

## 取证顺序

1. 全部分片 Ready；读取 Gate 基线，活动 SID 必须等于总会话数。然后才发放 Release。
2. 请求仍按原窗口与原完成期限结算。每个分片 FlushAck 后写出带 RunID、清单摘要和 ShardID 的 settled 记录，保留客户端连接。
3. 控制端收齐后检查实际已发请求严格闭合，触发 Gate 采样并保留原始文本。等待积压条数与字节清零，核对活动 SID 未减少、发布失败/水位淘汰为零、接纳增量准确。
4. 通过后原子发放各片关闭许可。最终客户端结果、退出码及原有汇总仍必须通过。失败时不发许可，走有限取消/关闭；客户端等待自身也有期限，SSH 中断不会无限保活。

`serverEvidence` 缺省为 `unverified`，只有完整取证后才置为 `passed`。缺指标不是零；无法闭合也不能据此断言一定由服务器丢包，可能是客户端失败或证据不完整。零丢失结论只覆盖本轮实际已发 Ping/Notify→Pong 消息，不是每个 Due 内部队列的独立计数证明，不改变供给率和已发完成率两套指标。

## 本地回归与适用范围

- Linux/amd64 txbench 交叉编译通过；未重新发布整套验收归档。
- Python 工具回归：10 项通过，包括缺指标、NaN、会话消失、剩余积压、发布失败、计数回退/不闭合、未提交 Ack 和不完整响应的反例。
- txbot：`go test -race ./internal/bench/... ./modules/session ./scenarios/traffic`，覆盖取证身份、取消、缺许可有限超时及既有 session/Ack、统计与消费断言。
- tx：`go test -race ./modules/msgq/service -run TestServiceStartsWithExplicitDependencies -count=1`，从实际内嵌邮箱装配发布、接收、Ack，再检查 HTTP metrics 中活动 SID 仍为 1、积压和预算归零，最后正常停止。

本机监听端口起初被沙箱拒绝；在允许本地监听的环境重新运行通过。它是测试环境限制，不是业务失败。没有运行正式集群流量或云测；跨机传输、TencentOS 与实际窗口仍待实例到位后验证。

本批改变了客户端与监管脚本，上一批 Linux 归档不能用于本批取证；后续必须重新制包并核对新摘要。测试证据对应当前工作区代码，不冒用旧包摘要。
