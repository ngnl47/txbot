# txbot 玩家核心设计

一个具名玩家可以完成多次操作。玩家的本地句柄、角色 ID、大厅 SID 和战斗连接代次各有自己的有效期。先看[启动与指令](../README.md#t2-b-stdinstdout-控制)，接入后按下图定位代码。

## 谁持有连接

```text
人工输入 / 外部脚本 → 普通 txbot 的 stdin → internal/control ─┐
内部场景 → app.Run → scenarios/lobby、replay、battle ───────┤
                                                         ↓
                                                app.Runtime 按句柄管理
                                                         ↓
cmd/txbench → internal/bench → player.Login ───────→ player.Client
                                                  ├─ login → HTTP Login
                                                  ├─ session → tx/client WS → Gate node
                                                  └─ battle → tx/client KCP → Pvp node
```

[Runtime](../internal/app/runtime.go)管理具名玩家与进程共享资源，构造时不登录。一个玩家释放后才能复用该句柄。关闭先停止接纳，取消进行中的操作并等待收尾。玩家的 `release` 释放本地资源，服务端逻辑登出使用 `logout`。大厅与战斗通过 `transport` 复用 `tx/client` 和 BON 协议，两个拨号器分别持有各自的包长配置。大厅 Session 支持有界异步请求，战斗 Session 同时只接纳一个同步操作。关闭不占用战斗操作的准入位。

[控制层](../internal/control/stdio.go)按玩家串行安排指令，不同玩家可并行。stdin 每行一条 JSON，stdout 返回关联 `id` 的结果和独立事件，日志写 stderr。输入、在途和输出有界，外部程序应持续读取 stdout。EOF、退出指令或终止信号触发关闭。场景直接调用 Go API。独立的 [txbench](../internal/bench) 借用玩家核心，玩家包不依赖压测调度，也不负责启动集群。

## 同一条查询的两种写法

以已经配置 Login 和区服的 Runtime 为例。人工输入时逐条等待成功结果。`p1` 只在本进程内标识一个玩家。

```jsonl
{"id":"1","op":"player.login","player":"p1","credential":"debug:alice"}
{"id":"2","op":"player.call","player":"p1","command":"Bag_Get","args":{}}
{"id":"3","op":"player.release","player":"p1"}
```

在 txbot 内部场景可直接使用以下函数。调用方持有 Runtime，函数只释放自己创建的玩家。`cmd` 来自本工程的 [Go 客户端协议](../gen/cmd)。

```go
func bag(ctx context.Context, rt *app.Runtime) (value any, err error) {
	p, _, err := rt.Login(ctx, "p1", player.LoginOptions{Credential: "debug:alice"})
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rt.Release("p1")) }()
	return p.Call(ctx, "Bag_Get", &cmd.Bag_Get{})
}
```

### 登录与已有票据

```text
Runtime.Login → FetchTicket → 校验指定角色或选择首个角色 ─┐
独立取票或已有授权票据 → Runtime.ConnectAccount ─────────┤
                                                       ↓
                  账号接入 → AccountReady → 可选 CreateRole → SelectRole → Ready
```

便利入口由 [player.Login](../modules/player/player.go) 完成整段流程。`ConnectAccount` 只等待账号接入，后续由调用方显式建角或选角。若账号仍在线、选角收到明确账号错误且没有 Ready，可在原连接另选角色。结果未知时不自动重投。参见[分步登录示例](../README.md#e5-a-分步账号操作)。

## 发送、完成与累计确认

[玩家 API](../modules/player/client.go)把大厅请求交给同一 Session。根据业务需要等待的结果选择方法。

| 方法 | 返回成功能说明什么 | 后续如何判断 |
| --- | --- | --- |
| `Call` | 已收到关联响应 | 使用返回 DTO，例如 `Bag_GetResp` |
| `Submit` | 本地已接纳有界请求 | Go 查看 `session.Update`，stdio 持续读关联结果 |
| `Send` | 本地发送完成，返回请求 Seq | 监听携带原序号的 `System_Error`，成功由后续业务状态验证 |

例如成员已进入房间、业务允许操作时，经 Gate 直达只发送一次。拒绝事件可能先于方法返回，消费回调应在登录时就绪。控制指令 `id`、请求 Seq 和 SID 下行序号互不替代。

```go
seq, err := p.Send(ctx, "PVP_Act", &cmd.PVP_Act{RoomId: roomID})
```

若要核对操作数，后续只查询 [CurrentRoom](../modules/player/rooms.go)。参考 [txe2e 的单向操作断言](../../txe2e/docs/design.md#单向操作如何确认)。取消等待不撤销已发请求。

### 暂停消费期间如何取证

```text
开启 Observe → pause → submit → 响应到达，Held 增加
                                   ↓
           校验代次和原帧 → resume → 按序消费 → 累计 Ack
                                                  ↓
                                  FlushAck → 独立核对 Gate 裁剪
```

暂停后若先用 `call` 等响应，同一玩家的恢复指令也会排队。`submit` 允许后续控制指令继续执行。按返回的代次恢复，避免把旧连接的放行操作用于新连接。下段简化自[会话观测调用示例](../README.md#e5-c-大厅协议观测与暂停消费)，其中 `p` 是已经暂停消费的玩家。

```go
held, err := p.Observation()
if err != nil { return err }
if err := p.ResumeConsumption(ctx, held.Generation); err != nil { return err }
return p.FlushAck()
```

[观测记录](../modules/session/observe.go)按玩家显式启用，普通玩家和压测默认关闭。换代后未消费的旧帧不再交付，原 SID 的累计进度用于恢复。客户端提交 Ack、Gate 实际裁剪、外部脚本持久保存结果是三件独立的事。敏感响应只读取脱敏元数据。分页示例见[控制协议](../README.md#e5-d-分步操作与分批读取)。

## KCP 接入与追帧

```text
首次 EnterBattle(false) → 大厅 Access → 缓存本局凭据 → 安全握手 → Connect
同局 EnterBattle(true)  → 复用原凭据 ──────────────→ 安全握手 → Resume
冷恢复 RecoverBattle    → 大厅 Current → 可接入时重新取票 → Connect，从 0 回放
```

`false` 和 `true` 分别指 `EnterBattle(ctx, roomID, resume)` 的末个参数。[接入实现](../modules/player/battle.go)在同局恢复时先核对缓存的 RoomID，短断无需重新向大厅取票。退房撤销资格，冷恢复遇到 `pending` 或 `unavailable` 不能据此创建另一局。大厅 SID 与战斗帧确认分别推进。

```text
实时广播 ─┐
历史补帧 ─┴─ 按时间线和帧号合流 → 最大连续收帧 ReceivedFrame
                  │                    ↓
                  │              ReadBattleFrames → 执行 → ConfirmBattleFrames
                  │                                        ↓
                  └─ 有缺口且无连续批次 → CatchupBattle    ExecutedFrame
```

例如已执行 318，先收到 320，补帧请求从 `AfterFrame=318` 开始。查询超时后若广播已经补齐 319，就消费连续的 319、320。仍缺才在本轮期限内退避、重查并补取。重复帧不重复执行，确认必须携带本连接代次。读取批次只返回副本，消费方负责实际执行。

[双玩家场景](../scenarios/battle/pair.go)用下面的循环取得可执行批次，`core` 指向 [modules/battle](../modules/battle)。调用方给 `ctx` 设置整轮期限，检查完连续帧后用 `p.ConfirmBattleFrames(ctx, batch.Generation, last)` 确认到实际执行的末帧。断链与取消直接返回。

```go
func nextBatch(ctx context.Context, p *player.Client) (core.FrameBatch, error) {
	for {
		batch, err := p.ReadBattleFrames(ctx)
		if !errors.Is(err, core.ErrFrameGap) {
			return batch, err
		}
		if _, err = p.CatchupBattle(ctx); err != nil {
			return core.FrameBatch{}, err
		}
	}
}
```

[进度计算](../modules/battle/recovery.go)使用已执行帧差。当前 50 ms 示例允许最多落后 4 帧，水位有效期为 250 ms。`RecoveryFrame` 是记录值，`InputReady` 也不保证已经追平。输入还需通过时钟校准与目标帧检查。

```go
func (s *Session) progressLocked() FrameProgress {
	b := &s.frames
	head := max(s.sealed, b.historyHead)
	fresh := s.ready && !s.observedAt.IsZero() && time.Since(s.observedAt) <= maxWatermarkAge
	return FrameProgress{
		Generation: s.generation, RoomID: b.roomID, TimelineID: b.timeline,
		ReceivedFrame: b.received, ExecutedFrame: b.executed, RecoveryFrame: b.boundary,
		SealedFrame: head, WatermarkFresh: fresh, InputReady: fresh && head-b.executed <= maxInputLagFrames,
	}
}
```

操作流程见[有界帧消费与恢复](../README.md#d3-b-有界帧消费与恢复)。服务端的成员资格与房间队列见 [txgame 应用设计](../../txgame/docs/design.md#从-room-actor-到业务房间)。
