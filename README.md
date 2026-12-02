# txbot

基于 Due Client 的 txgame 协议验收与旁路客户端。已完成独立协议生成、有限大厅验收、SID 短断回放、Gate 重启重登，以及独立 txbench 发生器、跨机编排和阶段容量实测。2026-12-03 云端测试已结束；当前结论与未验证边界见[压测报告](docs/acceptance/cloud-final-report-20261202.md)。KCP 后置。

## 职责

- 功能验收：登录、选角、角色请求、响应顺序、SID 短断回放和 Ack 裁剪。
- 后续战斗验收：作为 KCP Client 连接 PVP 宿主，发送操作并校验下行；一个进程可以连接多个宿主。
- 旁路负载测试：复用协议流程，记录完整计划分母、未发送、响应完成、错误、延迟和发生器资源占用。

```text
txbot
├── HTTP → Login
├── WebSocket → Gate node → Game node
│   └── 大厅 SID、恢复凭据与 Ack
└── （后置，未实现）KCP → Pvp node 客户端接入端点 → Room actor
    └── 战斗连接独立于大厅连接
```

txbot 不连接内部 Node RPC 地址，不导入服务端 Handler 或运行时，不持有权威战斗状态，不实现行为树。首期不注册 Due Node、不监听 KCP Server、不接入 NATS；NATS 只作为未来任务控制的可能方向。

## 实施入口

职责与批次唯一维护在 [客户端协议与 txbot 分批评审](../tx/docs/client-protocol-txbot-plan.md)，交付起点见 [四工程基线](../tx/docs/acceptance/due-v268-delivery-baseline-20261128.md)：

基础 Due 主线的 N3 有限本地验收已收口。本工程按以下边界推进：

1. T0：同一 Go 声明生成独立客户端类型与命令映射，复用 BON，验证 Go/TS 互通。
2. T1：用 Due WS Client 完成大厅有限验收，保留 SID/Ack，不直连内部 RPC。
3. T3：先做大厅发生器；按计划与账本、Due 发起/完成解耦、有限场景、多机汇总、校准分批实施，L1/L2 再验收集群目标与容量。
4. T2：KCP 直连后置，另行确认，不阻塞大厅发生器。

T0 只验证协议生成与离线编解码；T1-A/B/C 覆盖有限大厅接入、原 SID 短断回放和 Gate 重启重登，KCP 准入后置。Due 原生 Client 不自动理解 tx 的 SID 回放信封；这是 T1 的应用协议接线，不是新增 Due fork 的理由。

客户端类型由 txgen 同源生成，BON 编解码复用 tx，不另写一套协议或编解码器。Protobuf 迁移已暂停，不是本工程的前置条件。

txclient 保留为 txgen 生成协议的使用范例；已有有效验收断言在 txbot 覆盖前不删除。

## 协议前置条件

- txgame/gen 同一入口生成服务端 Go、TS 客户端和本工程 gen/cmd、gen/data；本工程只依赖 tx 的 BON 包，不导入 txgame-server、Actor 或 GD Store 运行时。
- 生成产物不可手改；协议变更回到 txgame/gen 的 Go 声明，再执行 `../txgame/gen/export-txbot.sh`。本地 go.mod 的 replace 指向同级 tx，运行协议测试无需启动集群。
- N3 验收证据属于 txgame/txclient，不直接继承为 txbot 结果。本工程功能验收与云端容量结果分别记录适用构建；已有实测不会随本地代码更新自动成为新构建的证据。

## T0 使用与离线验证

```go
payload, err := cmd.EncodeBONCommand("PVP_Act", &cmd.PVP_Act{RoomId: roomID})
// payload 只有 BON 正文；传输接线在 T1 实现。
descriptor := cmd.CmdDescriptors["PVP_Act"]
_, value, err := cmd.DecodeBONCommand(descriptor.CommandHash, payload)
request := value.(*cmd.PVP_Act)
```

成功响应按 `ResponseNamesByRoute` 解析原请求 Route，再用对应 descriptor 解码；主动通知按 `NotificationNamesByRoute`。不能把原请求 Route 当作响应正文类型。示例省略了错误处理，实际使用必须检查 err。

```sh
go test ./...
# 互通夹具借用现有 txclient 的 TS 实现与已安装的 tsx，不新增客户端编码器。
node --import ../txclient/node_modules/tsx/dist/loader.mjs tests/protocol-cross.ts
```

目录：`gen/cmd` 为命令结构及映射，`gen/data` 为客户端数据投影，`tests` 为有限离线校验。互通用例分别声明 Go/TS 期望，覆盖 Bag 的 map/嵌套、Rank 的列表/内联字段、PVP 的请求/通知和全部命令映射；不以自身往返替代跨语言证据。Go 可以表示更大整数，但对接 TS 时仍遵守现有安全整数范围。

## T1-A 有限大厅联通

```sh
# 目标服务需已启动；不启动或注册 txbot Node。
go run ./cmd/txbot --login http://127.0.0.1:9102 --credential debug:alice --server 1001
# 本地 Docker 缓存镜像就绪后，隔离启动正式 Login/Gate/Game 再验收。
python3 tests/lobby-local.py
```

默认每步 10 秒、每会话最多 8 个未完成请求；`--buffer-bytes` 默认 1 MiB，必须与服务端 Due 正文上限一致。CLI 仅有限步骤，不接受连接数、发流速率或持续时长。使用凭证只输出结果，不将票据与恢复凭据写入报告。

结构：`cmd/txbot` 管普通机器人入口，`cmd/txbench` 管独立压测进程；`internal/app` 装配普通场景，`internal/bench` 装配压测计划与统计，`internal/config` 管普通场景及共享接入参数，`internal/report` 只保留通用流程结果；`modules/player` 组合登录与选角，`modules/login`、`transport`、`session` 分离登录协议、物理连接、逻辑会话；`scenarios/lobby` 只编排业务步骤。包之间不导入 txgame-server。`tests/lobby-local.py` 仅在测试工具侧复用 txgame 已有隔离依赖/资产辅助，不是运行依赖。

流程：HTTP Login → AccountReady → 必要时 CreateRole → RoleLogin/Ready → Bag/Rank → 订阅与发布通知 → Ping/Pong → 发送累计 Ack → 关闭连接。该通知通过普通包业务入口发布，不依赖 txbench；它验证 Notify 在 Pong 之前被消费，不等同于自动产生 20/50 负载。

Due 原生回调中的字节仅借用到回调返回；session 当场 BON 解码，控制结果复制后交给等待方。`Consume` 是短时同步消费回调，不得在其中调用发送、关闭或恢复方法；需要中止时返回错误。成功才推进累计 Ack。每会话等待有界，没有跨会话发送锁；超时、取消和发送失败均不重投，超时后的业务结果可能未知。Due 原生 Dial/Send 没有逐调用 context 入口，正在执行的网络等待由配置的原生超时约束，不能承诺取消后立刻中断 I/O。

`Close` 关闭物理连接并结束待处理请求，不发送业务 Logout，不宣称 SID 已销毁。SID、恢复凭据和消费序号由 session 持有；T1-B 已接入原 SID 重连与接入代次隔离，Gate 重启后新登录见 T1-C 验收。`Ack sent` 只表示本地发送接纳，不能证明远端邮箱已裁剪归零。

输出包含 Due 启动日志和最终单行 JSON；`status=failed` 同时非零退出。隔离验收的构建摘要、结果、进程退出码及容器回收记录写入脚本打印的临时目录。功能成功不能当作万连容量或延迟证据。

有限链路证据见[T1-A 验收](docs/acceptance/t1a-20261130.md)；累计追赶的[20 会话本地冒烟](docs/acceptance/catchup-smoke-20261201.md)与[同总会话数双进程验证](docs/acceptance/catchup-sharded-smoke-20261201.md)保留各自构建边界。跨机结果另见[云端压测报告](docs/acceptance/cloud-final-report-20261202.md)，不将本地回归替代云端实测，不自动恢复压测或启动 KCP。

## T1-B 原 SID 短断回放

```sh
go run ./cmd/txbot --scenario replay \
  --login http://127.0.0.1:9102 --credential debug:alice \
  --peer-credential debug:bob --server 1001
# 隔离正式入口验收：同一 Gate 上 A 短断，B 发布三条离线通知。
python3 tests/lobby-local.py --scenario replay
```

`Session.Disconnect()` 仅结束物理接入并释放当前等待请求；`Session.Restore(ctx, dialer, originalGateURL)` 使用原恢复凭据及最后成功消费 Ack，等待空 Ready。它不重新 Login、不分配新 SID，也不重投断链前的业务请求。请求 Seq 跨接入持续递增，迟到响应可正常消费，但不能完成新请求。`Session.Close()` 结束整个对象，之后不能 Restore。

每次拨号创建独立 attachment，回调必须匹配当前 attachment；旧 Ready、旧下行、旧断开回调均不得影响新接入。Ack 发送与接入切换串行，恢复前等待旧接入关闭，防止将旧 Ack 发到新连接。回放去重与 Ack 使用同一消费进度，消费失败的消息仍可在恢复后重新交付。

T1-B 的[证据与边界](docs/acceptance/t1b-20261130.md)区分正式三进程回放、真实 WS 对端断链回归和 Gate 旧 CID Ack 专项。拒绝恢复时返回错误；不自动回退新登录，不把发送接纳等同于远端裁剪完成。

## T1-C Gate 重启后重新登录

```sh
python3 tests/lobby-local.py --scenario restart
```

工具启动真实 Login/Gate/Game，使用测试二进制复用 app 登录装配；客户端短断后暂停，工具重启原地址 Gate，客户端先验证原 SID 收到 `ErrSessionEnded`，再获取新票据、登录既有角色。新 SID 重新读取 Bag 快照、重建订阅并验证 Notify→Pong。测试编排不进入运行层，不新增 CLI 自动重登或业务重投。

`errors.Is(err, session.ErrRejected)` 表示 Gate 拒绝本次接入；`session.ErrSessionEnded` 表示原逻辑会话已结束。超时与断网不等同于这两类控制结果，是否重新登录由调用方决定。旧 Session 关闭后另建新对象，不能将旧 Ack 和请求记录带入新 SID。

[验收记录](docs/acceptance/t1c-20261130.md)说明实际构建、退出结果、首轮失败及复验边界。T1 已完成有限链路验证；T2 KCP 未开始；T3 的进度见下文。

## T3 大厅发生器与跨机编排

复用 Due Client 多连接、Push、Route 回调与 session 的 SID/Ack，不自建传输框架。固定计划、发起/完成解耦、有限场景、分片汇总、统一窗口和跨机编排均已实现；当前发流采用下文的累计追赶与双指标契约。阶段容量结果按实测构建和拓扑解释，不宣称已确定唯一瓶颈或全局上限。

万连 20/50、180 秒对应完整计划上行 3600 万、下行 9000 万；完整计划用于供给率；已发请求完成率独立使用实际调用 Due Push 的请求数，不能使用成功返回数作分母。T3-C 已确认 20 Pong＋30 ProbeNotify、固定统计截止与 P99 起点。阶段容量结果见[云端压测报告](docs/acceptance/cloud-final-report-20261202.md)，职责与批次详见[主线 T3 分批计划](../tx/docs/client-protocol-txbot-plan.md#t3-大厅发生器实施计划2026-12-01-修订)。

`internal/bench/load` 管理计划、会话游标和累计追赶，`internal/bench/report` 管理分片账本；发流复用 session。计划计算可用传入时间离线验证，160 条虚拟样本的原始结果见 [T3-A 离线验收](docs/acceptance/t3a-20261201.md)，当前网络发流与统计口径以下文双指标契约为准。

### T3-B 提交接口

```go
err := s.Submit(ctx, "Bag_Get", &cmd.Bag_Get{}, func(e session.Update) {
    switch e.Phase {
    case session.SendReturned:
        // 本地 Due Push 返回，不能解释为远端接纳。
    case session.Completed:
        // 唯一请求终态；检查 e.Err、e.Value 和 e.Attempted。
    }
})
// err != nil 表示未接纳，无回调。已接纳请求不自动重投。
```

同步 `Call` 复用相同 pending 和发送核心；无需业务方自行开无限 goroutine。Submit 返回前已经编码，之后修改原请求不影响已入队字节。每会话单写、有界队列；不同会话没有共享发送锁。回调允许并发，必须短时非阻塞且不能同步关闭 Session；完成可先于 Send 返回，关闭仍等待实际任务退出。

`internal/bench/load.Dispatcher` 将计划槽交给 Submit 并记录账本；统计回调错误交给 ReportError。详见 [T3-B 验收与边界](docs/acceptance/t3b-20261201.md)。压测入口为下文的 `cmd/txbench`，普通 `cmd/txbot` 不装配发生器。


### T3-C 有限 20/50 场景

```sh
# 自动构建 txbench 服务端与 txbot，启动隔离依赖；固定 4 会话、2 秒。
python3 tests/lobby-local.py --scenario traffic
# 已部署同契约诊断服务时：
go run ./cmd/txbench run --login http://127.0.0.1:9102 \
  --credential debug:traffic --connections 4 --duration 2s --max-pending 8
```

服务端必须使用 `-tags txbench` 和 `TXBENCH_PING_EXTRA_DOWN_COUNT=alternate`；该标签启用应用侧诊断场景，不在 tx 库安装存储 I/O 计时钩子或提供专属统计查询。普通包无法通过该场景的预热断言。`scenarios/traffic` 校验探针，`internal/bench/load` 推进计划，`internal/bench/report` 记录完整分母与 HdrHistogram 延迟，`internal/bench` 装配 Ready 屏障、预热和关闭。没有额外 socket 循环或无限请求历史。

统计收尾固定最多 10 秒；请求默认超时 10 秒。结果另列窗口／收尾完成、未发原因、下行组成、Gate 分布、延迟及关闭耗时。Due 资源关闭仍有原生排空等待，故障时不能把统计截止当作进程退出保证。见 [T3-C 实测及剩余边界](docs/acceptance/t3c-20261201.md)。


### 独立进程与依赖边界

旁路压测是 txbot 的一种职责，`txbench` 是本工程的独立命令，不是新工程，也不注册后端 Due Node。通过运行清单划分全局账号范围，等待各分片 Ready 后使用统一窗口；同机编排由 `tests/bench-processes.py` 执行，跨机部署与取证由 `tools/cloud.py` 执行。

```text
cmd/txbot   → internal/app   → modules/player → login/session/transport
cmd/txbench → internal/bench → modules/player → login/session/transport
                           └→ bench/load、bench/report、scenarios/traffic
```

普通客户端不依赖 bench、流量探针或 HdrHistogram；登录凭证、超时和在途上限属于共享接入配置，20/50 计划、运行身份、漏槽和延迟统计属于压测装配。原 `txbot --scenario traffic` 已移除，不保留兼容入口。两种入口各自关闭自己创建的会话与共享连接资源，不新增通用服务容器或常驻调度器。

本次拆分的回归和依赖核验见 [职责隔离验收](docs/acceptance/bench-isolation-20261201.md)。同机与跨机证据分别记录；云端阶段已结束，KCP 后置。

### T3-D1 离线运行清单与汇总

`internal/bench/runfile` 校验运行身份、构建摘要和完整分片范围。压测报告导出 HdrHistogram 桶；合并后重算 P99，同时保留各分片 P99。

```sh
go run ./cmd/txbench summarize --manifest run.json shard-a.json shard-b.json
```

缺失、重复、混跑或损坏的结果不会缩小分母；汇总仍输出已知结果并失败退出。`ClientPassed` 仅表示客户端侧阈值，不包含服务端零丢弃和邮箱清零证明。

损坏文件不会阻断其后健康分片的读取，也不改写原始文件。[CLI 回归](cmd/txbench/summary_test.go)核对完整计划、未知量、健康分片计数与延迟、解析错误及失败返回；这些离线断言不启动会话或发流。

`run` 现已通过清单模式生产 `ShardResult`，旧单进程报告仍不能作为分片结果导入。全局分片、统一窗口和落盘的本地边界见该批报告，跨机实际结果见[云端压测报告](docs/acceptance/cloud-final-report-20261202.md)。见 [T3-D1 契约与回归](docs/acceptance/t3d1-20261201.md)。


### T3-D2 同机分片启动

```sh
# 清单模式必须使用与 ClientSHA256 匹配的编译后二进制。
./txbench run --manifest run.json --shard a \
  --ready-file a.ready.json --release-file release.json --result-file a.result.json
# 一次性编排所有本机分片，等待全部 Ready 后统一放行：
python3 tests/bench-processes.py --manifest run.json \
  --client /path/to/txbench --server-package /path/to/server --output /path/to/new-run-dir
# 固定 2 进程、共 4 会话、2 秒正式入口验收：
python3 tests/lobby-local.py --scenario sharded
```

Manifest 还包含 LoginURL、ServerID；客户端核验实际包摘要，使用全局账号编号和累计到期计划。准备或放行晚于窗口便失败，不顺延窗口、不重投已发请求；窗口内允许延后首次发送。原子落盘保留完整分母，编排将实际退出码写入单独 observed 副本后汇总，强杀不算正常退出。参数模式的单进程有限入口继续可用，普通机器人入口不变。

同机共享时钟不是跨机校时证明；`bench-processes.py` 只启动本机进程，不是远端部署器。详见 [D2 证据及剩余边界](docs/acceptance/t3d2-20261201.md)。


### 当前发流与统计契约（结果 v2）

- 到期未发请求按原顺序追赶，每轮最多 16 条后让出执行机会；无工作或在途满时按 50 ms 粗周期等待，不为每条消息设置精确定时器，也不人为错开会话相位。
- 在途满只延后首次发送，`CapacityWaits` 记录遇满次数，不计丢弃。窗口结束后的欠发仍记录为 `missed_slot`，其含义仅为未能在窗口内发起；取消或其他错误仍单独记录。等待次数不能直接判断 CPU 或服务端瓶颈。
- `SupplyRate = NetworkStarted / PlannedUp`；`LoadSatisfied` 仅在完整计划全部实际发起时为真。目标负载未满足不等于已发请求处理失败。
- `UpCompletion = 完成请求 / NetworkStarted`；`DownCompletion = 收到下行 / ExpectedDown`。实际发起包括发送错误或结果未知的请求；交替通知的下行分母逐请求累计 2/3 条，不按平均值推算奇数请求。
- 原完成率 ≥99.99%、响应 P99 <60ms、通知顺序和内容校验用于已发请求。`ClientPassed` 不要求供给率为 100%，因此应同时检查 `LoadSatisfied` 才能评价目标负载。零发送不能通过。缺片、取消、错误退出和坏数据仍不能通过。
- 实际发起到响应、原计划到响应两套延迟继续保留。计划到响应包含追赶等待；不能仅用低响应 P99 宣称发生器没有积压。

清单格式保持 v1，分片结果及汇总格式为 v2，拒绝把旧结果按新分母解释。历史验收报告保持原构建和原门槛，不追改结果。双指标的本地契约证据见[双指标契约回归](docs/acceptance/catchup-metrics-20261201.md)。


### 云端编排与取证

跨机入口见 [部署与取证清单](docs/cloud-deployment.md)。`tools/package-linux.sh` 只构建 Linux 包；`tools/cloud.py prepare` 只生成本地部署目录；显式 `run` 才通过严格 SSH 启动远端监管、分片及有限流量。现有 txbench、供给率与已发完成率复用，不创建 Bot Node 或常驻控制服务。

已在 TencentOS 完成跨机部署、校时、依赖启停和双 Gate 实测。20/50当前6000会话、180秒通过，7000/8000响应P99超标；新增20/20对照8000会话通过，P99 43.743ms。两种负载分别记录，均为双Gate拓扑。2026-12-03用户确认实例欠费待回收，云端测试已结束。Gate内部往返已有实测，后续前30秒细分复验仅完成本地准备、未云端发流；未确定唯一瓶颈，不再等待SSH恢复。结论、有效证据及未验证边界见[完整压测报告](docs/acceptance/cloud-final-report-20261202.md)，构建、CPU预算、完整计数、Ack及退出证据见[云端容量探索汇总](docs/acceptance/cloud-dual-ceiling-20261202.md)。不自动租赁资源。

云端编排默认开启关闭前取证屏障：所有分片显式提交最后 Ack 后保持连接，由 Gate 的真实邮箱指标核对活动 SID、积压归零和已发下行接纳闭合，再允许关闭。缺失指标不会按零处理；供给率和已发完成率仍分开报告。取证范围与回归见[最终 Ack 与零丢失取证](docs/acceptance/server-evidence-20261201.md)。


20/20对照可通过`txbench run --down-rate 20`或`tools/cloud.py prepare --down-rate 20`选择；默认20/50不变。清单场景身份、预期消息数和汇总均随模式匹配，具体边界见[下行比例](docs/cloud-deployment.md#下行比例)。
