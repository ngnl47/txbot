# txbot

基于 Due Client 的 txgame 协议验收与旁路客户端。已完成独立协议生成、有限大厅验收、SID 短断回放、Gate 重启重登，以及独立 txbench 发生器、跨机编排和阶段容量实测。2026-12-03 云端测试已结束；当前结论与未验证边界见[压测报告](docs/acceptance/cloud-final-report-20261202.md)。T2-A/B 已实现常驻玩家核心与 stdin/stdout 驱动；D3-A/B 已接入安全 KCP、时间探测、目标帧选择与有界追帧，E 已完成正式入口有限本地验收。分批结果见 [F 阶段原构建交付](../tx/docs/acceptance/t2-f-delivery-20261204.md)、[G4 正式入口记录](../tx/docs/acceptance/t2-g4-formal-20261205.md)和[同局原票恢复专项](../tx/docs/t2-room-ownership-plan.md#ticket-resume)。

开放房间、指定阵营与房主开战已接入，流程与边界见[T2-F计划](../tx/docs/t2-open-room-plan.md)。F3 提供 List/Join/Current 及已有玩家操作入口；F4 已接入整局历史的分批消费、长恢复与指令上界恢复，F5 已补齐玩家房间 API、冷恢复和 `battle-pair` 同房间双玩家编排，核心/协议脚本回归见 [F5 证据](../tx/docs/acceptance/t2-f5-pair-20261204.md)，F6 完整正式进程已通过，见[F6 证据](../tx/docs/acceptance/t2-f6-formal-20261204.md)。旧证据保持原构建含义。

## 职责

- 功能验收：登录、选角、角色请求、响应顺序、SID 短断回放和 Ack 裁剪。
- 有限战斗验收：作为 KCP Client 连接 PVP 宿主，发送操作并校验下行；一个进程可以连接多个宿主。
- 旁路负载测试：复用协议流程，记录完整计划分母、未发送、响应完成、错误、延迟和发生器资源占用。

```text
txbot
├── HTTP → Login
├── WebSocket → Gate node → Game node
│   └── 大厅 SID、恢复凭据与 Ack
└── KCP → Pvp node 客户端接入端点 → Room actor
    └── 战斗连接独立于大厅连接
```

txbot 不连接内部 Node RPC 地址，不导入服务端 Handler 或运行时，不持有权威战斗状态，不实现行为树。首期不注册 Due Node、不监听 KCP Server、不接入 NATS；NATS 只作为未来任务控制的可能方向。

## 实施入口

职责与批次唯一维护在 [客户端协议与 txbot 分批评审](../tx/docs/client-protocol-txbot-plan.md)，交付起点见 [四工程基线](../tx/docs/acceptance/due-v268-delivery-baseline-20261128.md)：

基础 Due 主线的 N3 有限本地验收已收口。本工程按以下边界推进：

1. T0：同一 Go 声明生成独立客户端类型与命令映射，复用 BON，验证 Go/TS 互通。
2. T1：用 Due WS Client 完成大厅有限验收，保留 SID/Ack，不直连内部 RPC。
3. T3：先做大厅发生器；按计划与账本、Due 发起/完成解耦、有限场景、多机汇总、校准分批实施，L1/L2 再验收集群目标与容量。
4. T2：常驻玩家核心 → stdin/stdout 驱动 → KCP 契约评审 → 正常直连 → 恢复及正式入口有限验收；T2-A/B 已完成，T2-C 已按唯一 Actor Handler 来源、客户端纯协议和响应归属修订[声明与接线提案](../tx/docs/t2c-kcp-protocol-proposal.md)，T2-D1 声明与输出隔离已完成，D2-A/B/C 服务端队列、关闭宽限与统一封帧已通过本地回归，D3-A/B 已接入并通过针对性本地回归，E 已完成[正式入口有限验收](../tx/docs/acceptance/t2-e-formal-20261203.md)，见 [D2-C 证据](../tx/docs/acceptance/t2-d2c-frames-20261203.md)和下节职责。

T0 原批次只验证协议生成与离线编解码；T1-A/B/C 原批次覆盖有限大厅接入、原 SID 短断回放和 Gate 重启重登，不包含后续 T2 的 KCP 结果。Due 原生 Client 不自动理解 tx 的 SID 回放信封；这是 T1 的应用协议接线，不是新增 Due fork 的理由。

客户端类型由 txgen 同源生成，BON 编解码复用 tx，不另写一套协议或编解码器。Protobuf 迁移已暂停，不是本工程的前置条件。

客户端生成目录只承载消息、数据类型、命令与编解码元数据，不输出 Actor 代理、Store/Provider 或标脏。Call/Submit、登录、SID/Ack、玩家操作与场景属于 txbot 的手写运行层，其他客户端无需使用；T2-C 由 Actor 接口统一声明服务端 Handler，本批剥离客户端产物中的 ToService/Stateful 等服务端路由策略。内部 RPC、Gate、KCP 分别回复原调用方；主动通知显式选择大厅或战斗目标。客户端运行层在接收入口本地标记 lobby/battle，标记不进入协议；静默展示仍须消费数据并推进正常 Ack，消费失败不得确认。T2-D1 投影迁移与针对性本地回归已完成，见[有效证据](../tx/docs/acceptance/t2-d1-declarations-20261203.md)；txbot 不因此增加 UI 或行为树。

txclient 保留为 txgen 生成协议的使用范例；已有有效验收断言在 txbot 覆盖前不删除。

## T2 常驻玩家核心与后续接入

T2-A 已实现 `internal/app.Runtime` 和 `modules/player.Client`：构造运行核心不登录、不执行场景；多个具名玩家共用 HTTP/Due Client，每个玩家独立持有 SID、Ack 和请求状态。大厅、回放与 Gate 重启重登用例通过玩家 API 操作；单次请求结束不关闭连接，有限场景由 `app.Run` 负责最终关闭。

T2-B 已支持外部脚本启动并持有普通 txbot，通过 stdin/stdout 交换逐行 JSON，人工使用同一格式。内部场景直接调用同一套 Go API，不经过命令解析。

```text
cmd/txbot
    ├── stdio → internal/control → internal/app.Runtime
    └── scenario → internal/app.Run → scenarios/lobby、replay、battle
                       ↓ 共用 Runtime 与玩家操作 API
                  modules/player
                       ├── login、session → transport → Due WS Client
                       └── battle → transport → Due KCP Client

cmd/txbench → internal/bench → 同一客户端核心
```

`session` 保留大厅 SID/Ack 和异步有界 Submit；`battle` 管理战斗准入、时间校准、选帧与连接替换。两者复用 `transport` 的原生回调、连接和发送，battle 仅接纳一个同步操作，未另建异步发送队列或每请求协程，因此不为两种不同会话新建通用 exchange 层，也不把 SID 套给战斗连接。Due Packet 配置由进程统一初始化；BON 与同源生成协议继续复用。

控制层只转换命令与结果；普通客户端核心不依赖 `internal/bench`，也不接入行为树、匹配、容量预占或集群任务控制。Pvp node 直连仍由 Role actor 校验并通过内部 RPC 建房，房间可进入后才下发实际 KCP 地址及凭据；txbot 不连接内部 RPC 地址。

控制接口区分带关联 id 的 `result` 与主动 `event`。stdout 只输出结构化消息，日志走 stderr；输入、在途命令和输出均有界，慢读端或断管不能阻塞网络回调。EOF/退出/信号结束常驻运行并关闭资源。玩家登录需要有效凭据并校验选角；控制命令 id 不替代 Due Seq、SID Ack 或服务端幂等键。大厅 Ack 确认 txbot 消费，不承诺外部脚本的持久消费。

详细文件范围、控制契约与 T2-A～E 验收统一见 [T2 实施计划](../tx/docs/client-protocol-txbot-plan.md#t2-常驻客户端与-kcp-接入)。CLI 默认仍执行有限场景；`--run-mode stdio` 启用下文的常驻控制。以下 Go API 可在 txbot 内部编排中使用。后续提交和推送由用户操作，不自动扩展多人玩法或恢复云测。

### T2-A 玩家 API

```go
// txbot 内部编排示例；app 是进程装配层，外部 Go 调用者可直接使用 player.Login。
func bagOnce(ctx context.Context, cfg player.Config) (err error) {
    runtime := app.NewRuntime(ctx, cfg)
    defer func() { err = errors.Join(err, runtime.Close()) }()

    p, _, err := runtime.Login(ctx, "alice", player.LoginOptions{
        Credential: cfg.Credential,
        RoleID:     0, // 选首个角色；账号无角色时创建。指定 ID 时必须属于该账号。
        Consume:    func(e session.Event) error { return nil },
    })
    if err != nil { return err }
    value, err := p.Call(ctx, "Bag_Get", &cmd.Bag_Get{})
    if err != nil { return err }
    bag := value.(*cmd.Bag_GetResp)
    _ = bag.Items
    // 此处玩家连接仍存活，可继续请求或接收通知。
    return runtime.Release("alice")
}
```

- `Runtime.Login/Player/Release/Close` 管本地句柄与共享资源。句柄不是 RoleID 或 SID；重复句柄先拒绝，不重复认证。释放会取消进行中的登录并等待关闭，关闭完成后才能复用句柄。
- `player.Login` 借用 HTTP Client 和 Dialer，返回已就绪 `Client` 与登录步骤；失败自行关闭半成品并传回清理错误。txbench 直接复用它，调度、直方图和取证仍只在 `internal/bench`。
- `Client.Call/Submit` 使用生成命令名及 Go 结构，复用原有有界在途、取消、顺序及不重投语义。`Submit` 返回成功只表示本地接纳；完成回调沿用 `session.Update`。大厅 Call/Submit 只处理请求/响应；战斗输入使用下节 BattleInput，发送成功不等于服务端接纳。
- `Disconnect()` 结束物理接入；`Restore(ctx)` 使用对象内保存的原 Gate、原 SID 和最后 Ack，失败不自动新登录。`Close()` 释放玩家会话，不能恢复，不发送业务 Logout，也不销毁共享客户端。通过 Runtime 管理时优先用 `Release` 一并移除句柄。
- 登录操作的 context 只约束接入，不控制登录成功后的玩家存活；Runtime 父 context 取消停止新接入及正在进行的登录，所有者仍须调用 `Close`。关闭顺序是停止接入 → 等待玩家登录/会话收尾 → Due Client → HTTP 空闲连接；等待期限不代表原生 I/O 已结束。
- `Consume` 必须短时同步消费，返回成功后 session 才推进 Ack；不要在其中同步发送、恢复或关闭。`Submit` 回调可并发，必须短时且非阻塞。`Role()` 包含恢复凭据，不能直接写入日志或未来控制输出。

本批全包测试、定向 race 和正式本地大厅/回放/重启用例的结果及构建摘要见 [T2-A 验收](docs/acceptance/t2a-20261203.md)。没有修改 session 收发状态机、BON、tx 或 Due 运行实现；不继承旧云测吞吐结论。

## T2-B stdin/stdout 控制

在 macOS/Linux 启动普通客户端；无需启动时提供账号，每条登录指令独立提供凭据。Due 已使用 `--mode` 表示 debug/test/release 等运行环境，txbot 使用不同的 `--run-mode`。

```sh
go run ./cmd/txbot --run-mode stdio --login http://127.0.0.1:9102 2>txbot-control.log
```

人工逐行输入以下 JSON，或由脚本写入同一 stdin。示例逐条等待相应 `result`，脚本应持续读取 stdout，并读取 stderr 或将其重定向到文件。

```json
{"id":"1","op":"player.login","player":"p1","credential":"debug:alice"}
{"id":"2","op":"player.call","player":"p1","command":"Bag_Get","args":{}}
{"id":"3","op":"player.call","player":"p1","command":"System_Ping","args":{"probeID":7}}
{"id":"4","op":"player.disconnect","player":"p1"}
{"id":"5","op":"player.restore","player":"p1"}
{"id":"6","op":"player.status","player":"p1"}
{"id":"7","op":"player.release","player":"p1"}
{"id":"8","op":"exit"}
```

| 指令 | 参数与语义 |
| --- | --- |
| `player.login` | `player` 是本地句柄；`credential` 必填；可选 `roleId` 必须属于账号，0/省略表示默认选角或建角 |
| `player.call` | `command` 指生成的请求名，`args` 按对应生成 Go 类型解析，省略为 `{}`；返回实际响应，不自动重投 |
| `player.status` | 返回 `roleId`、`sessionId`、累计 `ack`；不输出恢复凭据或票据 |
| `player.disconnect` / `player.restore` | 物理断开 / 恢复原 Gate、原 SID 与最后 Ack；恢复失败不自动重新登录 |
| `player.ack` | 将当前累计 Ack 提交到本地发送路径，返回状态；不证明服务端已完成裁剪 |
| `player.release` | 释放玩家及本地句柄，不结束其他玩家或共享客户端 |
| `cancel` | `target` 为在途指令 id，例如 `{"id":"cancel-1","op":"cancel","target":"3"}`；`canceled:true` 只表示已发取消信号，终态看原 id，不证明服务端未执行 |
| `exit` | 停止接入指令、取消在途工作、关闭玩家和共享客户端，返回退出结果 |

`player.call` 当前开放 Bag_Get/Bag_Claim、Rank_GetServerRank、System_GetDataBundleVer、Role_AdvanceLevel、System_Ping、System_SubscribeNotify、System_PublishNotify、System_StorageProbe、FightRoom_Create/List/Join/Current/Enter/Leave/StartFight。直接使用生成结构，不通过 JSON→BON 中转构造类型。player.call 的单向 FightRoom_Act/PVP_Act 未开放，不伪装成有响应的调用；不提供 `room.create` 等大厅命令别名；`battle.enter` 首次接入时内部调用 `FightRoom_Access` 取票，同一玩家对象的 `battle.resume` 使用缓存的房间票直连原 Pvp node。

输出为 JSON Lines：`result` 按 id 关联；`event` 带 player、name、sequence 和生成协议 data，只输出主动通知，正常请求响应由 result 返回。不同玩家允许交错；同一玩家操作按输入顺序执行，排队时间计入 `--timeout`。命令 id 仅在未完成期间占用；它不代替 Due Seq、SID Ack 或幂等键。

| 固定资源边界 | 当前值与处理 |
| --- | --- |
| 输入正文 | 单行最多 1 MiB，不含换行；超限退出，格式/参数错误返回失败后可继续 |
| 在途指令 | 全进程最多 32 条，含排队；满额返回 `busy`，cancel/exit 仍可处理 |
| 玩家句柄 | 最多 64 个，包含正在登录及已断开但未释放的玩家；登录失败归还名额 |
| 输出 | 最多 128 条且总计 4 MiB，包含正在写出的消息；满额或单条超限明确失败并关闭 |
| 输出写入 | 每条最多等待 5 秒；慢读、断管、短写触发失败退出，不在网络回调中等待管道 |

事件成功进入有界输出队列才算 txbot 消费，session 随后推进 Ack。请求响应则沿用 session 解码、消费和完成请求的流程，控制层随后输出 result，不与 stdout 写出形成原子确认。队列接纳或 stdout 写出均不等于外部脚本已处理；本模式不提供脚本级 Ack、持久化或脚本崩溃恢复保证。输出失败将终止进程并清理资源，不能依赖重启脚本找回已经确认的通知。

EOF 与 exit 均取消未完成指令，**不要一次性写入全部命令后立即关闭 stdin 并期待它们执行完毕**。保持管道打开，按结果推进；需要持续收通知时也保持 stdin 打开。业务失败以失败结果返回，可继续操作；输入/输出故障、信号取消或关闭失败使进程非零退出。日志与 Due 启动信息进入 stderr；标准管道由入口接入 Go poller，关闭会唤醒阻塞读写。

分层：`internal/control/command.go` 只做 JSON 与玩家 API 转换，`stdio.go` 管有界并发、取消和关闭，`output.go` 管单一写出方；`cmd/txbot/stdio.go` 仅处理 Unix 标准文件描述符。控制协议不进入 modules、tx、Due 或 txbench。

验收入口与证据：

```sh
# 自动隔离启动本地正式 Login/Gate/Game，外部脚本持有一个 txbot 子进程。
python3 tests/lobby-local.py --scenario control
# 服务已有时，可直接运行有限步骤驱动；本脚本不是压测调度器。
python3 tests/control-process.py --client /absolute/path/txbot --login http://127.0.0.1:9102 --output /tmp/txbot-control-proof
```

[T2-B 原构建](docs/acceptance/t2b-20261203.md)未接 KCP，Linux 只有交叉编译证据；后续 KCP 结果见整批交付索引，不能把该 Linux 构建当作当前 KCP 运行证据。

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

结构：`cmd/txbot` 管普通机器人入口，`cmd/txbench` 管独立压测进程；`internal/app` 持有常驻资源并装配普通场景，`internal/bench` 装配压测计划与统计，`internal/config` 管普通场景及共享接入参数，`internal/report` 只保留通用流程结果；`modules/player` 提供持续可用的玩家操作 API，`modules/login`、`transport`、`session` 分离登录协议、物理连接、逻辑会话；`scenarios/lobby` 只编排业务步骤。包之间不导入 txgame-server。`tests/lobby-local.py` 仅在测试工具侧复用 txgame 已有隔离依赖/资产辅助，不是运行依赖。

流程：HTTP Login → AccountReady → 必要时 CreateRole → RoleLogin/Ready → Bag/Rank → 订阅与发布通知 → Ping/Pong → 发送累计 Ack → 关闭连接。该通知通过普通包业务入口发布，不依赖 txbench；它验证 Notify 在 Pong 之前被消费，不等同于自动产生 20/50 负载。

Due 原生回调中的字节仅借用到回调返回；session 当场 BON 解码，控制结果复制后交给等待方。`Consume` 是短时同步消费回调，不得在其中调用发送、关闭或恢复方法；需要中止时返回错误。成功才推进累计 Ack。每会话等待有界，没有跨会话发送锁；超时、取消和发送失败均不重投，超时后的业务结果可能未知。Due 原生 Dial/Send 没有逐调用 context 入口，正在执行的网络等待由配置的原生超时约束，不能承诺取消后立刻中断 I/O。

`Close` 关闭物理连接并结束待处理请求，不发送业务 Logout，不宣称 SID 已销毁。SID、恢复凭据和消费序号由 session 持有；T1-B 已接入原 SID 重连与接入代次隔离，Gate 重启后新登录见 T1-C 验收。`Ack sent` 只表示本地发送接纳，不能证明远端邮箱已裁剪归零。

输出包含 Due 启动日志和最终单行 JSON；`status=failed` 同时非零退出。隔离验收的构建摘要、结果、进程退出码及容器回收记录写入脚本打印的临时目录。功能成功不能当作万连容量或延迟证据。

有限链路证据见[T1-A 验收](docs/acceptance/t1a-20261130.md)；累计追赶的[20 会话本地冒烟](docs/acceptance/catchup-smoke-20261201.md)与[同总会话数双进程验证](docs/acceptance/catchup-sharded-smoke-20261201.md)保留各自构建边界。跨机结果另见[云端压测报告](docs/acceptance/cloud-final-report-20261202.md)，不将本地回归替代云端实测，不自动恢复压测；KCP 功能结果以 T2 证据为准。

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

[验收记录](docs/acceptance/t1c-20261130.md)说明实际构建、退出结果、首轮失败及复验边界。T1 已完成有限链路验证；T2 KCP 的当前进度见下文 D3；T3 的进度见下文。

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

本次拆分的回归和依赖核验见 [职责隔离验收](docs/acceptance/bench-isolation-20261201.md)。同机与跨机证据分别记录；云端阶段已结束，KCP 功能独立按 T2 推进。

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

D2-C 同步生成了 `PVP_Input`、`PVP_Frames` 及嵌套纯 DTO，并扩展 Go/TS BON 互通样本；这仅是协议产物，txbot 已接入 KCP transport、玩家操作 API、RTT 选帧与有界补帧，见下节。


## D3 战斗玩家操作

只由 Pvp node 监听 KCP；客户端复用 Due 原生安全握手及主动心跳，不回退明文。通过 `--battle-config /path/to/battle.yml` 载入可信公钥：

```yaml
publicKey: |
  -----BEGIN PUBLIC KEY-----
  # 填入部署方提供、与 Pvp node 签名私钥对应的 RSA 公钥 PEM 正文
  -----END PUBLIC KEY-----
```

未配置该文件时只创建 WS Client，大厅与 txbench 不依赖 KCP 接入。文件中的 `publicKey` 是 PEM 内容，配置阶段检查格式；不从 Access 响应采信公钥。Runtime 先统一配置 Packet，再创建共享 WS/KCP Client；玩家释放不销毁共享客户端。

```go
room, err := p.CreateRoom(ctx, cmd.FightRoom_Create{MapID: 1001})
if err != nil { return err }
roomID := room.State.RoomId
// 内部领取 Access 并 Connect；准备期不自动 Probe，不建立 Gate 场景绑定。
if _, err = p.EnterBattle(ctx, roomID, false); err != nil { return err }
if _, err = p.StartFight(ctx, roomID); err != nil { return err }
// applyFrames 由业务消费者提供，成功表示按序应用了全部帧。
for {
    progress, err := p.BattleProgress()
    if err != nil { return err }
    if progress.InputReady { break }
    if !progress.WatermarkFresh {
        if _, err = p.ProbeBattle(ctx); err != nil { return err }
        progress, err = p.BattleProgress()
        if err != nil { return err }
        if progress.InputReady { break }
    }
    if progress.ReceivedFrame < progress.SealedFrame {
        if _, err = p.CatchupBattle(ctx); err != nil { return err }
    }
    batch, err := p.ReadBattleFrames(ctx)
    if errors.Is(err, battle.ErrFrameGap) { continue } // 下一轮按最新水位显式补缺
    if err != nil { return err }
    if err = applyFrames(batch.Frames); err != nil { return err }
    last := batch.Frames[len(batch.Frames)-1].Number
    if _, err = p.ConfirmBattleFrames(ctx, batch.Generation, last); err != nil { return err }
}
timing, err := p.ProbeBattle(ctx)
if err != nil { return err }
_ = timing.NetworkRTTMicros
sent, err := p.BattleInput(ctx, battle.Controls{MoveX: 1, Commands: []int32{9}})
// sent 是已尝试发送的正文；PVP_Frames 才显示接纳后封帧，System_Error 表示业务拒绝。
_ = sent
if err != nil { return err }
if err = p.DisconnectBattle(); err != nil { return err }
if _, err = p.EnterBattle(ctx, roomID, true); err != nil { return err } // 缓存原票直连原宿主、新连接重新握手和校准
return p.LeaveBattle(ctx) // 收到 LeaveResp 才主动关闭本地连接
```

人工/脚本以相同 API 操作。以下列出操作格式，不是可以整段盲发的脚本：`enter/resume` 后必须先按下节读取、补帧和确认到 `inputReady`，再 `probe/input`。持续读取 stdout，不能只等待 result 而不消费 event：

```json
{"id":"create","op":"player.call","player":"p1","command":"FightRoom_Create","args":{"mapID":1001}}
{"id":"connect","op":"battle.enter","player":"p1","args":{"roomId":123}}
{"id":"start","op":"player.call","player":"p1","command":"FightRoom_StartFight","args":{"roomId":123}}
{"id":"probe","op":"battle.probe","player":"p1"}
{"id":"input","op":"battle.input","player":"p1","args":{"moveX":1,"commands":[9]}}
{"id":"disconnect","op":"battle.disconnect","player":"p1"}
{"id":"resume","op":"battle.resume","player":"p1","args":{"roomId":123}}
{"id":"leave","op":"battle.leave","player":"p1"}
```

`roomId` 使用 create 返回的 `state.roomId`。准备期 EnterBattle 成功后不自动 Probe；房主通过 `FightRoom_StartFight` 提前开战，或等待状态变为 fighting 后再校准。event 附本地 `channel: lobby/battle`；battle 不使用 SID sequence 或 Ack。静默展示不改变大厅消费确认。战斗会话单操作在途，额外并发操作返回 busy；控制层沿用原有玩家顺序和有界输入输出，取消/迟到响应不重投。

时间轴以房间单调 epoch 为零，微秒整数。四时间戳扣除探测在服务端停留时间，RTT/2 估计上行；EWMA 平滑 RTT、偏移和抖动。示例 Q=10ms、M=2ms，校准有效2秒，长时间操作应主动调用 ProbeBattle 更新；超过有效期返回 calibration_required，目标超过未来8帧或终局帧返回 frame_window，不静默截断。探测过滤负 RTT、超过1秒的样本和异常跳变；这些常量不是弱网或容量测试结论。

重连清空校准与 InputSeq，同一玩家对象的 CommandID 跨房间保持递增。Resume 只接受当前保留对局状态的 RoomID/TimelineID，从本地已执行 E 继续；未执行缓存丢弃。不支持重建进程后凭一个帧号恢复真实战斗状态。KCP ACK 不代表应用消费。

```sh
# 手工部署完成后运行有限场景
go run ./cmd/txbot --scenario battle --credential debug:alice --battle-config /path/to/battle.yml
# 或本地隔离依赖、正式四服务和两种调用入口验收（不是压测）
python3 tests/lobby-local.py --scenario battle
```

D3-A 原构建入口实测见 [D3-A 证据](../tx/docs/acceptance/t2-d3a-battle-20261203.md)。

Due 原生安全握手当前在 Dial 内部最多另等5秒；操作取消不等于底层握手已结束，返回后会关闭迟到的新连接。`--timeout` 不承诺立即中断这段原生握手；不为此修改 Due fork。


## D3-B 有界帧消费与恢复

`PVP_Frames` 不再直接投递给原始事件回调。battle 核心把实时通知与 `PVP_CatchupResp` 放入同一个有界缓存，连续收到推进 V；调用方读取、应用成功后才显式确认 E。事件回调保留状态通知与业务错误，不执行战斗模拟。所有 API 均在 `modules/player`，stdio 与场景不维护第二套补帧状态。

```go
progress, err := p.BattleProgress() // V、E、H、generation 与 inputReady
if err != nil { return err }
if progress.ReceivedFrame < progress.SealedFrame {
    if _, err = p.CatchupBattle(ctx); err != nil { return err } // 单次最多32帧
}
batch, err := p.ReadBattleFrames(ctx) // 等待连续批次，返回独立副本
if err != nil { return err }
// 业务消费者先逐帧应用 batch.Frames；失败不得确认。txbot有限场景只核对顺序和载荷。
last := batch.Frames[len(batch.Frames)-1].Number
progress, err = p.ConfirmBattleFrames(ctx, batch.Generation, last)
// 重复读取尚未确认的批次不推进E；确认上报取消、断连或结果未知时不重投，保留本地已执行E。
```

进入/重连后的调用方循环补帧和消费，直到 `InputReady`；选帧仍需有效的时间校准，必要时显式 `ProbeBattle`。后续正常实时帧也通过同一读取/确认 API 消费。`ReadBattleFrames` 没有新连续帧时受调用方 context 控制等待；已知缺口且没有连续帧可读时返回 `ErrFrameGap`（stdio为 `frame_gap`），并释放操作准入位；调用方显式 Catchup 后重新读取。

一次 Catchup 只交付一批。只读查询超时后先看连续收帧游标 V：已有连续帧可执行就返回；仍有已知缺口才退避 50 ms，再按当时的 V 发送新 Seq。退避可被补齐缺口的广播、取消或断连唤醒。例如 V=318，320、321 已暂存，广播补回 319 后直接消费；否则仍从 318 后读取。迟到响应按请求 Seq 和物理代次隔离，重叠帧按帧号合并。恢复流程串行持有战斗操作准入；原连接断开或对局结束会解除等待，随后可以 Resume。输入和进度上报保持单次发送。

跨批恢复沿用调用方的同一截止时间。单次查询最多等待配置的请求超时，并取本次 Catchup 初始剩余预算的一半作为上限；没有调用方期限时，以配置的请求超时封顶本次调用。

`battle.status` 的 `inputReady` 由玩家核心逐次计算：连接有效、`sealedFrame − executedFrame ≤ 4`，且水位观测年龄 ≤ 250 ms（两端含等号）。`sealedFrame` 是最高已知封帧号，`watermarkFresh` 单独表示观测新鲜度。推进的实时帧或状态通知按本机接收时刻计龄；接入响应和有效探测按请求发出时刻保守计龄，可确认同一水位。历史响应只能提高已知上界，重复或落后的广播不能续期。阈值是当前 50 ms 示例的本地策略；目标帧窗口和时间校准仍独立校验。差距归零仅表示赶上这个已知水位，随后还要验证新广播能按序执行。恢复期限应由调用方在循环外设置并传给每次操作，以覆盖多次成功但差距不缩小的补帧。

在 txbot 工程目录运行 `python3 -B tests/lobby-local.py --scenario battle-resume`，可用本机隔离依赖验证正式 KCP 重连。脚本断开大厅，复用原房间凭据 Resume，验证首次确认前已合并实时帧，再逐帧消费并在目标帧核对操作广播。普通追帧操作共用 15 秒期限；等待房间自然结束使用独立观察窗口。[正式入口结果](../tx/docs/client-protocol-txbot-plan.md#kcp-live-recovery)

[弱网追帧验收](modules/battle/weaknet_test.go) 从断线 320 帧开始，以虚拟时间模拟每批期间新增 20、32、40 帧，分别检查追平后连续消费三次广播、差距持平时恢复超时，以及差距扩大时房间结束解除在途等待。该验收覆盖 txbot 会话和 BON 消息处理，网络由本地夹具模拟。

人工与脚本入口：

```json
{"id":"status","op":"battle.status","player":"p1"}
{"id":"catchup","op":"battle.catchup","player":"p1"}
{"id":"frames","op":"battle.frames","player":"p1"}
{"id":"confirm","op":"battle.confirm","player":"p1","args":{"generation":2,"executedFrame":110}}
```

`generation` 和帧号必须来自本轮 `battle.frames` 的结果，且消费者已应用至该连续帧；这里只示意参数。旧代次确认被拒绝。stdout写入成功不自动确认E。

服务端按单场 BattleSeconds×20 保留整局历史；每批最多32帧，房间销毁释放。客户端以E为起点限制256帧及1MiB估算结构载荷（不含Go分配器、map及临时解码开销），确认后释放缓存。非法时间轴、恢复帧或缓冲超限明确失败，不丢掉缺口继续前进；恢复失败不结束其他健康玩家所在的房间。

首次 Connect 从0帧开始，Resume在房间队列中固定H，验证历史后才替换连接。接入后服务器即可推送E后256帧窗口内的帧；被跳过的缺口显式Catchup。未消费完当前连续批次时Catchup不继续发请求，先Read/Confirm释放缓存。达到H只表示本轮恢复边界已消费，不保证追上不断增长的最新帧。没有真实战斗核心、快照恢复或跨进程断点存档。大厅SID/Ack与战斗进度独立，txbench未接入战斗发生器。

当前整局历史、分批长恢复和连接隔离断言见 [F4 回归](../tx/docs/acceptance/t2-f4-history-20261204.md)。Connect/Resume 的 CommandID 上界包含待封帧指令，新对象从0追帧也不会复用编号。原批次核心断言见 [D3-B 回归](../tx/docs/acceptance/t2-d3b-recovery-20261203.md)；下节E已完成两玩家各自房间与同机两Pvp进程验收，不包含同房间多人玩法或弱网。

## T2-E 原构建正式入口有限验收

`python3 tests/lobby-local.py --scenario battle` 复用普通server/txbot二进制，依次运行固定场景和stdin驱动，后者通过本机阶段文件协调第二个Pvp进程启动与第一个进程排水退出。该 E 原构建中两玩家各自单成员房间；核对串房/串角色、旧房恢复拒绝、B新房自然60秒结束（该原构建）及大厅SID/Ack不变，不新增生产协议或发生器。

脚本原始日志留在独立临时目录；只收集自己创建的进程和Docker容器，SIGTERM也清理持有的txbot。运行边界、普通二进制摘要和退出结果见[E证据](../tx/docs/acceptance/t2-e-formal-20261203.md)。这是同机正式源码入口验收，不是两台物理机器、同房间多人玩法或弱网/压测结论。

F2 已迁移上述协议与玩家入口，Go/TS 互通及本地核心回归见 [F2 证据](../tx/docs/acceptance/t2-f2-room-20261204.md)。历史 E 结果仅对应其原构建；当前脚本已扩展并完成 F6，完整新规则以[F6 证据](../tx/docs/acceptance/t2-f6-formal-20261204.md)为准。

### 开放房间与当前对局

`FightRoom_List` 输入 `mapID/afterRoomID/limit`，以返回 `nextRoomID` 翻页（0 结束，过期摘要的空页仍继续）；`FightRoom_Join` 输入 `roomId/team`，红蓝来自 `gen/data.EnumPvpTeam`。`FightRoom_Current` 请求为空，由已认证 Role actor 查询当前角色，不依赖客户端缓存 RoomID。pending/unavailable 不允许自动重发创建或加入。

这些命令复用 `player.call`；加入业务成员不等于建立 KCP 连接。得到 RoomID 后再通过 `battle.enter` 领取凭据并接入；同一玩家对象的 `battle.resume` 只读本局缓存，不经过大厅。显式重新签发将撤销旧票，主动退房或房间结束后服务端拒绝再接入。操作示例、真实 Redis 与完整进程的验证边界见 [F3 证据](../tx/docs/acceptance/t2-f3-directory-20261204.md)。


### F5 当前对局与双玩家场景

`modules/player/rooms.go` 提供 `CreateRoom`、`ListRooms`、`JoinRoom`、`StartFight`、`CurrentRoom` 与 `RecoverBattle`。控制层的 `player.call` 房间命令委托这些 API；原通用 Call 仍可使用。新场景编排位于 `scenarios/battle/pair.go`，重新登录的资源释放与替换仍归 `internal/app` 的 Runtime；player 核心没有场景调度或后台补帧工作器。

新登录玩家不需要保存 RoomID：

```go
current, err := p.CurrentRoom(ctx) // 只查询，不接入
if err != nil { return err }
_ = current.Status
state, err := p.RecoverBattle(ctx) // 内部重新查询 Current → Access → Connect(E=0)
if err != nil { return err }
_ = state.RoomId
// 仍须逐批 Read/Catchup → 应用 → Confirm 到 H，然后 Probe 校准。
// RecoverBattle 本身不执行游戏帧，也不把收到帧当作已消费。
```

这里展示两个独立用途，恢复时直接调用 `RecoverBattle` 即可，无需事先调用 `CurrentRoom`。`none` 返回 `no_current_room`，`pending/unavailable` 返回 `room_not_ready`；查询或 Access 失败原样失败，不自动 Create、Join 或重投。仍持有原对象与真实 E 时使用 `battle.resume`；重新登录后使用 `battle.recover` 从0重放，不能把任意旧帧号当作恢复了战斗状态。

```json
{"id":"current","op":"player.call","player":"a","command":"FightRoom_Current"}
{"id":"recover","op":"battle.recover","player":"a"}
```

调用 `battle.recover` 前须通过 `player.login` 建立新玩家对象；外部脚本继续使用现有 `battle.status/catchup/frames/confirm/probe` 循环，没有自动消费确认。冷恢复后的输入同样检查帧差、水位新鲜度及时间校准。

```sh
# 两个不同账号；默认地图1001，peer-team=2（蓝）；改为1可验证同红方。
go run ./cmd/txbot --scenario battle-pair \
  --credential debug:alice --peer-credential debug:bob \
  --battle-map 1001 --peer-team 2 --battle-config /path/to/battle.yml
```

这是已部署环境中的有限场景入口；F6 已通过当前普通源码构建运行两种地图。场景临时覆盖准备期为600秒并允许房主开战，战斗时长仍取地图配置；开战后以服务端返回的BattleEndsAt作为场景截止，终态通知缺失时也会退出等待（沿用本地联调时钟已对齐的前提）；地图须容纳两人、允许当前人数开战，且战斗时长需足以完成超过256帧（约13秒）的断线及后续恢复步骤。原 `battle` 单玩家场景保留，`txbench` 不接入此流程。

```text
A/B 登录 → A Create（红方）→ B List / Join（指定红或蓝）
 → 两人 KCP Connect → A StartFight → 发送输入 / 比对同一帧完整载荷
 → A KCP 断线；B 持续消费超过256帧 → A Resume / 分批消费 / 确认 / 校准
 → Runtime 释放A并重新登录；B仍可操作
 → 新A Current / Access / Connect(E=0) / 分批追帧 / 确认 / 校准
 → A Leave → B仍可操作并查询原对局 → B Leave → 两人大厅 Ping / Ack
```

场景每次各读取至多32帧，按共同前缀比对完整帧，并检查两人的输入目标帧、移动值和指令；一致后才分别确认这段前缀，未比较后缀留在原有有界缓存，不保存第二份整局历史。冷恢复在消费前核对原TimelineID。消费确认只发生在本场景检查通过后；没有真实战斗核心或快照模拟。F5 的可控时钟协议脚本复用真实玩家核心，服务端断言另在正式 room 模块；这两类证据不等于多进程端到端通过。原 SID 回放、双宿主和单玩家用例保留；F6 已分别复验完整正式流程与核心故障边界，未做弱网或性能测试。


### F6 正式有限入口

```bash
python3 tests/lobby-local.py --scenario battle
```

同一对普通 server/txbot 先跑单玩家，再跑 map1001＋蓝方加入、map1002＋红方加入的 `battle-pair`，最后跑 stdin 控制、单人到期自动开战、Pvp A/B 交接和原60秒自然结束。单人自动场景只对该房间覆盖2秒准备/3秒战斗，不修改配置源；列表发现与退出关联清理最多观察5秒，查询错误/取消立即失败，不重投创建或加入。关闭时准入拒绝可以先于最终通知，验收仍须等到对应房间最终状态并确认进程正常退出。

这是本机普通源码构建＋隔离依赖，非发行归档、压测或任意弱网保证。脚本输出临时目录，含实际源码/配置/二进制摘要及退出结果；不要提交临时密钥或全部逐帧记录。实际结果、五轮失败与专项断言映射见[F6 报告](../tx/docs/acceptance/t2-f6-formal-20261204.md)。
