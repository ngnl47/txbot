# txbot

基于 Due Client 的 txgame 协议验收与压测客户端。当前后置到基础 Due 主线稳定后的独立 feature，尚无可运行的客户端程序。

## 职责

- 功能验收：登录、选角、角色请求、响应顺序、SID 短断回放和 Ack 裁剪。
- 后续战斗验收：作为 KCP Client 连接 PVP 宿主，发送操作并校验下行；一个进程可以连接多个宿主。
- 后续负载测试：复用协议流程，记录完整计划分母、未发送、响应完成、错误、延迟和发生器资源占用。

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

职责与批次唯一维护在 [tx 主线计划](https://github.com/ngnl47/tx/blob/main/docs/due-native-routing-plan.md)：

基础 Due 主线的 N3 有限本地验收已收口。本工程仍未开始；后续在独立 feature 中评审并实施：

1. 保留 Go 声明，txgen 生成 Protobuf 中间文件及客户端协议产物。
2. txbot 大厅协议验收与 PVP KCP 直连。
3. 单独授权后的负载发生和统计。

不会为了启动 txbot 先实现另一套自定义 Go 客户端协议输出。

txclient 保留为 txgen 生成协议的使用范例；已有有效验收断言在 txbot 覆盖前不删除。

## 协议前置条件

- txgen 当前输出服务端 Go 协议和 TypeScript 客户端协议。服务端 Go 包同时包含 Actor/Runtime 绑定，并依赖 txgame-server 数据包，不能直接作为本工程的独立协议包。
- 后续评审 Go 声明 → Protobuf 的生成链；不手工复制 DTO、命令号，不通过导入服务端模块绕过协议边界。
- 当前 N3 验收证据属于 txgame/txclient，不能视为 txbot 已通过验收。本工程尚无功能测试或压测结果。
