# txbot

txbot 使用 Due Client 驱动 txgame 的玩家协议。大厅走 WebSocket，战斗直连 Pvp node 的安全 KCP 端点。人工输入与外部脚本共用 [stdin/stdout 指令](#t2-b-stdinstdout-控制)及玩家操作 API。

```text
登录大厅 → 建房 / 加入 → 领取房间凭据 → KCP 接入
开战 → 时间探测 → 发送目标帧输入 → 接收广播 → 连续执行并确认
切网 → 复用原凭据 Resume → 合并历史与实时帧 → 恢复操作
```

Pvp node 示例只验证 KCP 直连与乐观帧同步。[F6 原构建](../tx/docs/acceptance/t2-f6-formal-20261204.md)记录双玩家和冷恢复，[正式重连专项](../tx/docs/client-protocol-txbot-plan.md#kcp-live-recovery)记录首次确认前的广播合流。独立 txbench 的大厅云测结果见[阶段报告](docs/acceptance/cloud-final-report-20261202.md)。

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

创建常驻玩家并手工或用脚本驱动时，从[控制指令](#t2-b-stdinstdout-控制)开始。单场对局的输入、补帧和执行确认见[战斗玩家操作](#d3-战斗玩家操作)。单独复核 KCP 重连见 [txe2e 定向验收](../txe2e/README.md#单独验收战斗重连)。

[统一计划](../tx/docs/client-protocol-txbot-plan.md)索引原构建结果。T0 验证生成与互通，T1 验证大厅 SID/Ack 和重登，Pvp node 的正式功能结果分别见 F6 和重连专项。

客户端类型由 txgen 同源生成，BON 编解码复用 tx，不另写一套协议或编解码器。Protobuf 迁移已暂停，不是本工程的前置条件。

客户端生成目录只承载消息、数据类型、命令与编解码元数据，不输出 Actor 代理、Store/Provider 或标脏。Call/Submit、登录、SID/Ack、玩家操作与场景属于 txbot 的手写运行层，其他客户端无需使用；T2-C 由 Actor 接口统一声明服务端 Handler，本批剥离客户端产物中的 ToService/Stateful 等服务端路由策略。内部 RPC、Gate、KCP 分别回复原调用方；主动通知显式选择大厅或战斗目标。客户端运行层在接收入口本地标记 lobby/battle，标记不进入协议；静默展示仍须消费数据并推进正常 Ack，消费失败不得确认。T2-D1 投影迁移与针对性本地回归已完成，见[有效证据](../tx/docs/acceptance/t2-d1-declarations-20261203.md)；txbot 不因此增加 UI 或行为树。

txclient 保留 TS 协议示例与 WS 调试能力，[Go/TS 互通测试](tests/protocol-cross.ts)使用其生成协议。[txe2e 系统用例](../txe2e/README.md#system-coverage)通过普通 txbot 的 stdio 驱动玩家，运行时无需 txclient 或 Node.js。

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
- `player.Login` 借用 HTTP Client 和 Dialer，返回已就绪 `Client` 与登录步骤；失败自行关闭半成品并传回清理错误。txbench 直接复用它，单分片调度、直方图和客户端统计在 `internal/bench`，集群取证在 txe2e。
- `Client.Call/Submit` 使用生成命令名及 Go 结构，复用原有有界在途、取消、顺序及不重投语义。`Submit` 返回成功只表示本地接纳；完成回调沿用 `session.Update`。大厅 Call/Submit 只处理请求/响应；战斗输入使用下节 BattleInput，发送成功不等于服务端接纳。
- `Disconnect()` 只断开大厅 WebSocket。`Restore(ctx)` 使用原 Gate、原 SID 和最后 Ack，失败不自动新登录。两者都不改变独立的 KCP 连接。`Close()` 关闭该玩家的大厅与战斗会话，不发送业务 Logout，也不销毁共享客户端。通过 Runtime 管理时用 `Release` 一并移除句柄。
- 单次调用的 context 只约束本次接入，不控制登录成功后的玩家存活。Runtime 父 context 取消或 `Close` 会拒绝新接入，并取消进行中的查服、取票和登录。取消后不公布迟到的成功结果。所有者仍须调用 `Close`，等待玩家登录、会话和独立 HTTP 请求实际退出后，再由 Runtime 关闭 Due Client 及 HTTP 空闲连接。
- `Consume` 必须短时同步消费，返回成功后 session 才推进 Ack；不要在其中同步发送、恢复或关闭。`Submit` 回调可并发，必须短时且非阻塞。`Role()` 包含恢复凭据，不能直接写入日志或未来控制输出。
- 同一 SID 的业务下行从 1 连续编号。只消费 `Sequence == Ack + 1` 的消息，已消费的重复帧直接跳过。跳号或消费失败会使当前接入失效，保留最后连续 Ack，调用方可用 `Restore(ctx)` 恢复原 SID。连续消费多条后允许一次累计确认。此规则不约束 Due 请求序号 `RequestSeq` 或 KCP 战斗帧号。

本批全包测试、定向 race 和正式本地大厅/回放/重启用例的结果及构建摘要见 [T2-A 验收](docs/acceptance/t2a-20261203.md)。没有修改 session 收发状态机、BON、tx 或 Due 运行实现；不继承旧云测吞吐结论。

## E5-A 分步账号操作

Go 调用方可以在取得票据、账号认证、建角和选角之间分别观察结果。日常使用仍可通过 `Runtime.Login` 一次完成。两条路径共用 [player](modules/player/player.go) 和 [session](modules/session/session.go)。下面使用已创建的 Runtime。

```go
func enter(ctx context.Context, runtime *app.Runtime) (err error) {
    opts := player.LoginOptions{
        LoginURL: "http://127.0.0.1:9102", ServerID: 1, Credential: "debug:alice",
    }
    ticket, err := runtime.FetchTicket(ctx, opts)
    if err != nil { return err }
    p, err := runtime.ConnectAccount(ctx, "alice", ticket.Access(), opts)
    if err != nil { return err }
    defer func() { err = errors.Join(err, runtime.Release("alice")) }()

    var id int64
    if len(ticket.Roles) == 0 {
        id, err = p.CreateRole(ctx, "alice")
        if err != nil { return err }
    } else {
        id = ticket.Roles[0].RoleID
    }
    if _, err = p.SelectRole(ctx, id); err != nil { return err }
    return p.Logout(ctx)
}
```

- `runtime.ServerIDs(ctx, loginURL)` 读取开放服，`runtime.FetchTicket(ctx, opts)` 只取票。两者共用 Runtime 的 HTTP 客户端，不占用玩家句柄。单次 Login 地址为空或 ServerID 为零时使用进程默认值。返回的 `ticket.ServerID` 是登录服，`ticket.Roles[i].ServerID` 是角色出生服。Login 决定 Gate，调用者可根据 `ticket.GateTarget.InstanceID` 筛选结果。
- 已有票据可传 `login.Access{Endpoint: gateWS, Token: token}` 直接认证。票据应与签发的公开端点配对，禁止将票据和恢复凭据写入日志。连接成功停在 AccountReady，建角后仍无角色 SID。收到账号错误回包时可用 `errors.As` 识别 `*session.AccountError`，允许在原连接改选。客户端等待已发账号操作时取消或超时会关闭结果未知的连接。
- `Logout` 在线等待 Gate 的 LoggedOut，离线携恢复凭据向原 Gate 登出。大厅登出不会替玩家调用 `FightRoom_Leave` 或 `LeaveBattle`。保留玩家句柄即可继续 KCP 战斗，在本局资格有效时仍可用原票恢复战斗连接。保留原角色身份可用于显式验证旧 SID 恢复被拒。

## E5-B 大厅单向操作

玩家在登录或票据接入时通过 `player.LoginOptions.Consume` 接收下行。选角成功后，`Client.Send` 与 `Call`、`Submit` 共用请求序号、有界队列及单写流程。它仅等待本地发送结果，不等关联响应。取消、超时和断链均不自动重投，已经尝试发送的操作结果可能未知。

```go
// 经 Game node 上行。另一路经 Gate node 直达 Pvp node 时使用 PVP_Act。
seq, err := p.Send(ctx, "FightRoom_Act", &cmd.FightRoom_Act{RoomId: roomID})
if err != nil {
    return err
}
// seq 用于与 Consume 收到的 System_Error 的 RequestSeq 对照。
current, err := p.CurrentRoom(ctx)
if err != nil {
    return err
}
if current.RoomId == roomID && current.State != nil {
    fmt.Printf("requestSeq=%d actions=%d frame=%d\n", seq, current.State.Actions, current.State.Frame)
}
```

在回调中保留必要事实，完成消费后再返回。事件可以早于 Send 返回，不能等拿到 seq 才开始接收。

- 大厅按需调用 `CurrentRoom`（`FightRoom_Current`）。Game node 的 Role actor 按房间 ID 调用 Pvp node 的 Room actor，返回当前成员快照。大厅不接收周期或终局 `FightRoom_State` 推送。单玩家验收核对同一 RoomId、未终局和 Actions 增量。单向操作可能晚于查询生效，遇到旧快照时只在截止前有限重查，不补发操作。多人并发时，仅凭房间累计操作数无法确认某个玩家的操作是否成功。
- 拒绝通过 `session.Event{Name: "System_Error"}` 送达，`Value` 为 `*cmd.System_Error`。用 `RequestSeq` 关联请求，`Sequence` 仅用于 SID 回放去重和累计 Ack。单向错误不会结束其他在途查询。
- 有关联响应的请求继续使用 Call/Submit，KCP 的 `PVP_Input` 使用 BattleInput。分步账号操作与单向发送已接入 [stdio](#e5-d-分步操作与分批读取)。

## E5-C 大厅协议观测与暂停消费

仅在目标玩家的 `player.LoginOptions` 中设置 `Observe: true`。一键登录和已有票据接入共用该选项。普通玩家、压测发生器默认不分配原帧记录，也不启用暂停。KCP 战斗会话不参与大厅 SID 观测。Go API 和 stdio 共用相同的观测记录。

```go
// p 已开启观测并选角。暂停后由另一玩家发布通知。
if err := p.PauseConsumption(); err != nil { return err }
// 等待目标下行到达后读取快照，断开前保存需要跨代比较的原帧。
held, err := p.Observation()
if err != nil { return err }
if err := p.ResumeConsumption(ctx, held.Generation); err != nil { return err }
if err := p.FlushAck(); err != nil { return err }
```

```text
417 收帧 → 记录原帧 → 暂停时只收帧，控制帧继续处理
                      ↓ 按到达顺序消费
             去重 → 检查 SID 序号连续 → BON 解码 → Consume 成功
                        ↓ 跳号                         ↓
              保留 Ack，等待调用方恢复           累计 Ack → 416 本地发送
```

| 观察量 | 可证明的事实 |
| --- | --- |
| `Frames`、`Bytes` | 本代实际捕获的业务帧及总字节，含重复帧。Raw 为 417 正文，前 8 字节为 SID 序号，余下为 Due 原帧，末尾 PayloadBytes 字节是原始 BON。用 Sequence、CommandHash 和原始字节核对回放。 |
| `Held`、`Consumed`、`Ack` | 暂停待处理条数、本代成功消费条数和跨代累计确认位置。暂停期间关联响应也延后处理，原请求期限继续生效。 |
| `AckSends`、`LastSentAck` | 本代自动及显式 416 本地发送成功次数、最近一次成功发送的值。发送失败不计入，不能据此认定 Gate 已清空。 |
| `RestoreAttempts`、`RestoreAck`、`UpAttempts` | 本代恢复发送尝试数、恢复使用的 Ack 和业务上行发送尝试数。核对握手时同时检查尝试数，零值本身不能证明已发送。 |

每个玩家每代最多 2048 条、4 MiB 原始正文，含已消费记录。任一超限时标记 Overflow 并以 `ErrObservationFull` 结束该接入的处理，不覆盖证据或确认越界帧。观测用于有限场景，读取快照会复制原帧，不要高频轮询大快照或将原文直接写入日志。

暂停期间可预收多帧。例如先后收到 1、3、2，恢复消费时处理完 1 就会在 3 处报错，Ack 停在 1。恢复原 SID 后，若依次回放 1、2、2、3，只会再消费 2 和 3。txe2e 另查 Gate 邮箱条数和字节，确认实际裁剪。

断开后未消费帧不再可执行。重新拨号会清空旧代记录，保留暂停设置和最后累计 Ack。需要验证短断回放时，先保存旧快照，再 Disconnect、Restore，等新代收到回放后用新 Generation 恢复消费。禁止在 Consume 回调内调用暂停或恢复消费。

## T2-B stdin/stdout 控制

在 macOS/Linux 启动普通客户端；无需启动时提供账号，每条登录指令独立提供凭据或引用进程内票据。Due 已使用 `--mode` 表示 debug/test/release 等运行环境，txbot 使用不同的 `--run-mode`。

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
| `player.submit` | 与 player.call 共用命令和参数。请求入队后允许同玩家继续操作，原 id 在完成时只返回一次 result |
| `player.call` | `command` 指生成的请求名，`args` 按对应生成 Go 类型解析，省略为 `{}`；返回实际响应，不自动重投 |
| `player.status` | 返回 `roleId`、`sessionId`、累计 `ack`；不输出恢复凭据或票据 |
| `player.disconnect` / `player.restore` | 物理断开 / 恢复原 Gate、原 SID 与最后 Ack；恢复失败不自动重新登录 |
| `player.ack` | 将当前累计 Ack 提交到本地发送路径，返回状态；不证明服务端已完成裁剪 |
| `player.release` | 释放玩家及本地句柄，不结束其他玩家或共享客户端 |
| `cancel` | `target` 为在途指令 id，例如 `{"id":"cancel-1","op":"cancel","target":"3"}`；`canceled:true` 只表示已发取消信号，终态看原 id，不证明服务端未执行 |
| `exit` | 停止接入指令、取消在途工作、关闭玩家和共享客户端，返回退出结果 |

`player.call` 当前开放 Bag_Get/Bag_Claim、Rank_GetServerRank、System_GetDataBundleVer、Role_AdvanceLevel、System_Ping、System_SubscribeNotify、System_PublishNotify、System_StorageProbe、FightRoom_Create/List/Join/Current/Enter/Leave/StartFight。直接使用生成结构，不通过 JSON→BON 中转构造类型。单向 FightRoom_Act/PVP_Act 通过 `player.send` 发送；不提供 `room.create` 等大厅命令别名；`battle.enter` 首次接入时内部调用 `FightRoom_Access` 取票，同一玩家对象的 `battle.resume` 使用缓存的房间票直连原 Pvp node。

输出为 JSON Lines：`result` 按 id 关联；`event` 带 player、name、sequence 和生成协议 data，只输出主动通知，正常请求响应由 result 返回。不同玩家允许交错；同一玩家按输入顺序发起操作，submit 入队后可与后续操作交错完成。排队时间计入 `--timeout`。命令 id 仅在未完成期间占用；它不代替 Due Seq、SID Ack 或幂等键。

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

普通制品的双玩家控制用例检查连续指令、事件关联、离线回放与 EOF 退出。见 [txe2e 用例](../txe2e/tests/test_lobby_control.py) 和[制品运行命令](../txe2e/README.md#e3-普通制品端到端验收)。

[T2-B 原构建](docs/acceptance/t2b-20261203.md)未接 KCP，Linux 只有交叉编译证据；后续 KCP 结果见整批交付索引，不能把该 Linux 构建当作当前 KCP 运行证据。

### E5-D 分步操作与分批读取

一键登录仍用 `player.login`。下列操作按 player 排队，不同玩家可并行。登录、取票可在顶层传 `loginURL` 和 `serverId` 覆盖启动默认值。`observe:true` 在 login 或 connect 时开启，默认关闭。

| 指令 | 输入与结果 |
| --- | --- |
| `player.servers` | 可选 loginURL，返回开放服 ID 数组。 |
| `player.ticket` | credential 必填，返回 accountId、serverId、roles（Login 的 roleID、serverID、name）、gateId、endpoint 和 ticketId，不创建连接。 |
| `player.connect` | args 传 ticketId，或同时传 endpoint 和外部 ticket。认证停在 AccountReady，未选角时 roleId 和 sessionId 为 0。 |
| `player.createRole`、`player.selectRole` | 前者传 args.name，后者传顶层 roleId。收到账号错误回包时返回 `account_rejected`，允许原连接改选。Gate 下游 RPC 超时也可能产生该回包，具体拒绝原因需另行核对。 |
| `player.logout` | 在线或离线等待大厅 LoggedOut。保留句柄可继续战斗或验证旧 SID 恢复被拒。结束两边会话时再 release。 |
| `player.send` | 传 command 和 args，仅发一次。结果中的 requestSeq 用于匹配独立 System_Error 事件的 requestSeq。事件可能先到，房间状态通过 `player.call` 的 `FightRoom_Current` 按需查询。 |
| `player.pause`、`player.resume` | 暂停业务消费，使用 args.generation 恢复。取消在帧间生效，已消费的帧不回退，剩余帧仍暂停。连接恢复使用 player.restore。 |
| `player.observation` | 返回 generation、frameCount、bytes、held、consumed、ack、ackSends、lastSentAck、restoreAttempts、restoreAck、upAttempts、lastRequestSeq、paused、overflow 及下述控制计数。仅读取统计。 |
| `player.frames` | args.generation 必填。index、offset 从 0 开始，limit 默认 32，范围 1～32。读取不推进消费或 Ack。 |

`ticketId` 是票据的 SHA-256 摘要，只能在当前进程中引用已缓存的票。每个取票句柄只保留最近成功的一张，最多 64 个取票句柄。可用另一玩家名引用同一张票，引用时不能改写 Gate 地址。取票句柄 release 会清理对应缓存。脚本不要归档明文账号凭据、外部票和原始正文。

逐行调用示例。用上一步结果替换 ticketId、roleId 和 generation。示例按空账号建角，已有角色直接选角。

```json
{"id":"1","player":"a","op":"player.ticket","credential":"debug:alice","serverId":1}
{"id":"2","player":"a","op":"player.connect","args":{"ticketId":"<第 1 步返回的 ticketId>"},"observe":true}
{"id":"3","player":"a","op":"player.createRole","args":{"name":"alice"}}
{"id":"4","player":"a","op":"player.selectRole","roleId":47}
{"id":"5","player":"a","op":"player.pause"}
{"id":"6","player":"a","op":"player.observation"}
{"id":"7","player":"a","op":"player.frames","args":{"generation":1,"limit":8}}
{"id":"8","player":"a","op":"player.resume","args":{"generation":1}}
{"id":"9","player":"a","op":"player.ack"}
{"id":"10","player":"a","op":"player.logout"}
{"id":"11","player":"a","op":"player.release"}
```

暂停后可由另一名玩家发布通知。每页最多读取 32 KiB 原始字节，JSON 中的 raw 为 Base64，编码开销另计。按 index 分组、offset 顺序拼接解码后的片段，完整长度应为 rawBytes。将结果 next 原样用作下一次 args。more 仅表示本次快照仍有后续数据，后到帧可从末尾游标继续读取。FightRoom_AccessResp 只返回元数据和 redacted 标记，不输出战斗票据。未开启观测返回 observation_disabled，旧代次或越界游标返回 invalid_cursor。恢复连接或同名句柄重建后重新获取 generation。输出队列仍受上表总量限制，脚本必须并行读取 event 和 result。

### E6 暂停消费期间发起请求

`player.call` 等待响应期间，同玩家的 resume 也会排队。需要在响应到达后、消费之前取证时改用 `player.submit`。下例省略前置的订阅及登录，连接须开启 observe。

```text
pause → submit(id=pub, System_PublishNotify) → observation 看到 held 增加
      → 核对 Gate 邮箱 → resume(generation) → 收齐 pub 与 resume 的结果 → ack
```

提交与 call 复用同一发送队列。调用方持续读取 stdout，按 id 匹配唯一终态，两个结果的先后顺序不固定。提交后指令仍占用在途名额，原期限、cancel 和退出排水仍生效。取消不能撤销已经发出的请求。客户端不自动重投。

`player.observation` 的 createAttempts、selectAttempts 和 upAttempts 记录实际开始发送的次数。lastRequestSeq 记录本代最近一次业务发送的请求序号。readyCount、accountRejects、rejections、endedCount 分别记录角色 Ready、账号错误回包、接入拒绝和会话结束。connected 表示当前连接仍可用。transportClosed 仅记录本代活跃连接的传输断开，本地关闭和协议拒绝不计入。换代重置这些计数，保留 SID 的消费进度。接管结论由 [pytest](../txe2e/tests/test_ownership.py) 关联服务端证据判定。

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
```

默认每步 10 秒、每会话最多 8 个未完成请求；`--buffer-bytes` 默认 1 MiB，必须与服务端 Due 正文上限一致。CLI 仅有限步骤，不接受连接数、发流速率或持续时长。使用凭证只输出结果，不将票据与恢复凭据写入报告。

结构：`cmd/txbot` 管普通机器人入口，`cmd/txbench` 管独立压测进程；`internal/app` 持有常驻资源并装配普通场景，`internal/bench` 装配压测计划与统计，`internal/config` 管普通场景及共享接入参数，`internal/report` 只保留通用流程结果；`modules/player` 提供持续可用的玩家操作 API，`modules/login`、`transport`、`session` 分离登录协议、物理连接、逻辑会话；`scenarios/lobby` 只编排业务步骤。包之间不导入 txgame-server。环境启停与跨进程断言由 txe2e 编排。

流程：HTTP Login → AccountReady → 必要时 CreateRole → RoleLogin/Ready → Bag/Rank → 订阅与发布通知 → Ping/Pong → 发送累计 Ack → 关闭连接。该通知通过普通包业务入口发布，不依赖 txbench；它验证 Notify 在 Pong 之前被消费，不等同于自动产生 20/50 负载。

Due 原生回调中的字节仅借用到回调返回；session 当场 BON 解码，控制结果复制后交给等待方。`Consume` 是短时同步消费回调，不得在其中调用发送、关闭或恢复方法；需要中止时返回错误。成功才推进累计 Ack。每会话等待有界，没有跨会话发送锁；超时、取消和发送失败均不重投，超时后的业务结果可能未知。Due 原生 Dial/Send 没有逐调用 context 入口，正在执行的网络等待由配置的原生超时约束，不能承诺取消后立刻中断 I/O。

`Close` 关闭物理连接并结束待处理请求，不发送业务 Logout，不宣称 SID 已销毁。SID、恢复凭据和消费序号由 session 持有；T1-B 已接入原 SID 重连与接入代次隔离，Gate 重启后新登录见[系统验收入口](#gate-重启后重新登录)。`Ack sent` 只表示本地发送接纳，不能证明远端邮箱已裁剪归零。

输出包含 Due 启动日志和最终单行 JSON；`status=failed` 同时非零退出。txe2e 将制品清单、观察结果及环境退出记录写入指定运行目录。功能成功不能当作万连容量或延迟证据。

有限链路证据见[T1-A 验收](docs/acceptance/t1a-20261130.md)；累计追赶的[20 会话本地冒烟](docs/acceptance/catchup-smoke-20261201.md)与[同总会话数双进程验证](docs/acceptance/catchup-sharded-smoke-20261201.md)保留各自构建边界。跨机结果另见[云端压测报告](docs/acceptance/cloud-final-report-20261202.md)，不将本地回归替代云端实测，不自动恢复压测；KCP 功能结果以 T2 证据为准。

## T1-B 原 SID 短断回放

```sh
go run ./cmd/txbot --scenario replay \
  --login http://127.0.0.1:9102 --credential debug:alice \
  --peer-credential debug:bob --server 1001
```

`Session.Disconnect()` 仅结束物理接入并释放当前等待请求；`Session.Restore(ctx, dialer, originalGateURL)` 使用原恢复凭据及最后成功消费 Ack，等待空 Ready。它不重新 Login、不分配新 SID，也不重投断链前的业务请求。请求 Seq 跨接入持续递增，迟到响应可正常消费，但不能完成新请求。`Session.Close()` 结束整个对象，之后不能 Restore。

每次拨号创建独立 attachment，回调必须匹配当前 attachment；旧 Ready、旧下行、旧断开回调均不得影响新接入。Ack 发送与接入切换串行，恢复前等待旧接入关闭，防止将旧 Ack 发到新连接。回放去重与 Ack 使用同一消费进度，消费失败的消息仍可在恢复后重新交付。

T1-B 的[证据与边界](docs/acceptance/t1b-20261130.md)区分正式三进程回放、真实 WS 对端断链回归和 Gate 旧 CID Ack 专项。拒绝恢复时返回错误；不自动回退新登录，不把发送接纳等同于远端裁剪完成。

## Gate 重启后重新登录

系统验收入口为 txe2e 的 [gate-restart](../txe2e/tests/test_gate_restart.py)，运行参数见[定向执行说明](../txe2e/README.md#单独验收-gate-重启)。pytest 通过 clusterctl 重启 Gate；普通 txbot 保持 WS 在线，观察断开与旧 SID 恢复被拒，再以原角色重新登录、读取 Bag 并验证重新订阅后的 Notify→Pong。

`errors.Is(err, session.ErrRejected)` 表示 Gate 拒绝本次接入；`session.ErrSessionEnded` 表示原逻辑会话已结束。超时与断网不等同于这两类控制结果，是否重新登录由调用方决定。旧 Session 关闭后另建新对象，不能将旧 Ack 和请求记录带入新 SID。

[验收记录](docs/acceptance/t1c-20261130.md)说明实际构建、退出结果、首轮失败及复验边界。T1 已完成有限链路验证；T2 KCP 的当前进度见下文 D3；T3 的进度见下文。

## T3 大厅发生器与跨机编排

txbench 复用 Due Client、玩家 API 和 session 的 SID/Ack。txbot 工程负责单分片发流、客户端统计与离线汇总。[txe2e 入口](../txe2e/bench/README.md)统一负责制品组合、目标选择、远端监管和全轮取证。普通玩家程序和发生器通过同一个交付脚本各自构建。

```sh
tools/package-player.sh /path/to/txbot
tools/package-player.sh --bench /path/to/txbench
```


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
# 已部署同契约诊断服务时：
go run ./cmd/txbench run --login http://127.0.0.1:9102 \
  --credential debug:traffic --connections 4 --duration 2s --max-pending 8
```

服务端必须使用 `-tags txbench` 和 `TXBENCH_PING_EXTRA_DOWN_COUNT=alternate`；该标签启用应用侧诊断场景，不在 tx 库安装存储 I/O 计时钩子或提供专属统计查询。普通包无法通过该场景的预热断言。`scenarios/traffic` 校验探针，`internal/bench/load` 推进计划，`internal/bench/report` 记录完整分母与 HdrHistogram 延迟，`internal/bench` 装配 Ready 屏障、预热和关闭。没有额外 socket 循环或无限请求历史。

统计收尾固定最多 10 秒；请求默认超时 10 秒。结果另列窗口／收尾完成、未发原因、下行组成、Gate 分布、延迟及关闭耗时。Due 资源关闭仍有原生排空等待，故障时不能把统计截止当作进程退出保证。见 [T3-C 实测及剩余边界](docs/acceptance/t3c-20261201.md)。


### 独立进程与依赖边界

旁路压测是 txbot 的一种职责，`txbench` 是本工程的独立命令，不是新工程，也不注册后端 Due Node。通过运行清单划分全局账号范围，等待各分片 Ready 后使用统一窗口；由 [txe2e](../txe2e/bench/README.md) 管理进程和资源。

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

20/50 的奇偶探针各占计划的一半。满发 20 条必须对应 50 条预期下行，发出 19 条时只可能为 47 或 48 条，实际值仍逐探针累计。汇总按已发量校验通知上限。窗口内完成的探针必须已收到对应的 Notify 和 Pong，允许通知先到、Pong 在收尾期到达。成功状态附带错误或计数矛盾的分片计入未知量。

损坏文件不会阻断其后健康分片的读取，也不改写原始文件。[CLI 回归](cmd/txbench/summary_test.go)核对完整计划、未知量、健康分片计数与延迟、解析错误及失败返回；这些离线断言不启动会话或发流。

`run` 现已通过清单模式生产 `ShardResult`，旧单进程报告仍不能作为分片结果导入。全局分片、统一窗口和落盘的本地边界见该批报告，跨机实际结果见[云端压测报告](docs/acceptance/cloud-final-report-20261202.md)。见 [T3-D1 契约与回归](docs/acceptance/t3d1-20261201.md)。


### T3-D2 同机分片启动

[编排调用方](../txe2e/bench/coordinator.py)写入运行清单，每个分片由同一份 txbench 执行。清单运行必须声明 `Target`。单进程直接调试仍可使用上文的参数模式。

| 目标 | 服务端身份 | 取证 |
| --- | --- | --- |
| `external` | 只提供一个 Login 地址和逻辑区服，按票据连接 Gate，服务端摘要为空 | 只统计客户端，不能传 `--evidence-barrier` |
| `managed` | 核对诊断 test 包内 server 的 SHA-256，归档摘要另存 | 必须传 `--evidence-barrier`，分片等待编排端核实最终 Ack 才关闭 |

两种模式都核验客户端二进制，按全局账号区间和统一窗口发起。迟到不顺延，已发请求不重投。汇总保留健康分片的实际 Gate 分布。未声明目标的原构建清单只用于离线汇总。[原 D2 结果](docs/acceptance/t3d2-20261201.md)只证明对应构建。

[S3-C 托管取证](../txe2e/bench/README.md#s3-c) 在提交最终 Ack 后复用每个玩家的观察结果，按 `GateURL()` 汇入结算文件的 `ReceivedByGate`。取得关闭许可后、主动关闭前读取 `RoleReady()`，在分片结果的 `Traffic.OnlineAtPermit` 记录本地仍可操作的角色数。短断保留 SID，此时 `RoleReady()` 为假。两次读取均在发流窗口外，无需启用原帧观测。外部模式不等待许可，不提供该字段。

### 当前发流与统计契约（结果 v2）

- 到期未发请求按原顺序追赶，每轮最多 16 条后让出执行机会；无工作或在途满时按 50 ms 粗周期等待，不为每条消息设置精确定时器，也不人为错开会话相位。
- 在途满只延后首次发送，`CapacityWaits` 记录遇满次数，不计丢弃。窗口结束后的欠发仍记录为 `missed_slot`，其含义仅为未能在窗口内发起；取消或其他错误仍单独记录。等待次数不能直接判断 CPU 或服务端瓶颈。
- `SupplyRate = NetworkStarted / PlannedUp`；`LoadSatisfied` 仅在完整计划全部实际发起时为真。目标负载未满足不等于已发请求处理失败。
- `UpCompletion = 完成请求 / NetworkStarted`；`DownCompletion = 收到下行 / ExpectedDown`。实际发起包括发送错误或结果未知的请求；交替通知的下行分母逐请求累计 2/3 条，不按平均值推算奇数请求。
- 原完成率 ≥99.99%、响应 P99 <60ms、通知顺序和内容校验用于已发请求。`ClientPassed` 不要求供给率为 100%，因此应同时检查 `LoadSatisfied` 才能评价目标负载。零发送不能通过。缺片、取消、错误退出和坏数据仍不能通过。
- 实际发起到响应、原计划到响应两套延迟继续保留。计划到响应包含追赶等待；不能仅用低响应 P99 宣称发生器没有积压。

清单格式保持 v1，分片结果及汇总格式为 v2，拒绝把旧结果按新分母解释。历史验收报告保持原构建和原门槛，不追改结果。双指标的本地契约证据见[双指标契约回归](docs/acceptance/catchup-metrics-20261201.md)。


### 云端编排与取证

[本机与云端运行指南](../txe2e/bench/README.md)涵盖显式交付、跨机离线准备、统一放行和逐 Gate 取证。编排 CLI 默认 20/20，20/50 必须显式选择。直接使用单进程 `txbench run` 时默认仍为 20/50，普通 IDE 服务请传 `--down-rate 20`。

2026-12-03 云端测试结束。原构建数据见[压测报告](docs/acceptance/cloud-final-report-20261202.md)、[双 Gate 对照](docs/cloud-deployment.md#双gate对照编排)及[下行比例](docs/cloud-deployment.md#下行比例)。这些数据不代表新编排已实测。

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

`roomId` 使用 create 返回的 `state.roomId`。准备期 EnterBattle 成功后不自动 Probe。房主可以通过 `FightRoom_StartFight` 提前开战，或等待 KCP 的 `FightRoom_State` 进入 fighting 后再校准。该通知和终局状态只走战斗连接，事件标记为 `channel: battle`。战斗帧和状态不占用大厅 SID 邮箱，也不推进大厅 Ack。大厅通知即使静默展示仍须消费确认。战斗会话单操作在途，额外并发操作返回 busy。取消或响应迟到均不重投。

时间轴以房间单调 epoch 为零，微秒整数。四时间戳扣除探测在服务端停留时间，RTT/2 估计上行；EWMA 平滑 RTT、偏移和抖动。示例 Q=10ms、M=2ms，校准有效2秒，长时间操作应主动调用 ProbeBattle 更新；超过有效期返回 calibration_required，目标超过未来8帧或终局帧返回 frame_window，不静默截断。探测过滤负 RTT、超过1秒的样本和异常跳变；这些常量不是弱网或容量测试结论。

重连清空校准与 InputSeq，同一玩家对象的 CommandID 跨房间保持递增。Resume 只接受当前保留对局状态的 RoomID/TimelineID，从本地已执行 E 继续；未执行缓存丢弃。不支持重建进程后凭一个帧号恢复真实战斗状态。KCP ACK 不代表应用消费。

```sh
# 手工部署完成后运行有限场景
go run ./cmd/txbot --scenario battle --credential debug:alice --battle-config /path/to/battle.yml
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

KCP 重连的系统验收由 [txe2e 的 battle-resume](../txe2e/tests/test_battle_resume.py) 编排，使用普通玩家制品。普通 battle 与 battle-pair 场景由 txbot 执行，地图 1002 自动开战、双宿主交接及房间自然结束由 txe2e 编排。[完整场景回归](../tx/docs/txe2e-plan.md#e4-完整-battle-本地回归)。旧源码构建的实测数据见[原入口结果](../tx/docs/client-protocol-txbot-plan.md#kcp-live-recovery)。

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

历史 E 批次在同机两个 Pvp 进程上验证独立房间、旧房恢复拒绝、新房自然结束与大厅 SID/Ack。原构建摘要和退出结果见 [E 证据](../tx/docs/acceptance/t2-e-formal-20261203.md)。当前制品的双宿主编排见 [txe2e 房间用例](../txe2e/tests/test_battle_hosts.py)。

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


### F6 有限场景与双宿主验收

txe2e 使用普通发行制品运行单玩家与两组双玩家地图/阵营，再由独立用例驱动 2 秒准备、3 秒战斗的自动开战房间和双宿主交接。运行时按 txe2e 的 pytest 命令选取 `tests/test_player_scenarios.py` 与 `tests/test_battle_hosts.py`。历史构建的五轮失败、复验结果与专项断言映射见 [F6 报告](../tx/docs/acceptance/t2-f6-formal-20261204.md)。

### 交付独立 E2E 的玩家程序

在 txbot 根目录执行 `sh tools/package-player.sh <新二进制路径>`。产物为普通 cmd/txbot，支持现有 stdio 与 `--battle-config` 接口；运行机无需 Go 或服务端源码。txe2e 记录制品摘要并驱动玩家，服务环境由 txgame 交付。
