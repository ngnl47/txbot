# txbench 跨机部署与校准清单

本工具只装配有限运行，不创建云资源、不注册 Bot Node。普通 txbot、Due Client、session 和服务端热路径不变。`prepare` 只生成本地部署目录；只有显式执行 `run` 才连接服务器、启动服务和发流。

2026-12-03 云实例欠费待回收，本阶段云端测试已结束。本文是工具使用说明，不是继续执行或重新租赁的授权。已完成阶段、实际拓扑、包身份与未验证边界见[完整压测报告](acceptance/cloud-final-report-20261202.md)；前 30 秒细分复验仅完成本地准备，不算云端实测。

## 单 Gate 首轮校准模板

| 宿主 | 建议规格 | 进程预算 |
|---|---|---|
| bot-a | 8 核 16 GiB | 一个 txbench，P4 |
| gate | 8 核 16 GiB | Gate node P6、独立 Login P1 |
| game | 8 核 16 GiB | Game node P6 |
| deps | 8 核 16 GiB | 独立 Redis、MongoDB、etcd、NATS |

统一采用标准型 SA9.2XLARGE16（8 vCPU、16 GiB）、TencentOS Server 4 x86_64，同一地域、可用区与 VPC。规格和镜像分别核对[腾讯云实例规格](https://cloud.tencent.com/document/product/213/11518)与[公共镜像列表](https://cloud.tencent.com/document/product/213/93093)。建议按量计费；具体价格和所在可用区库存以创建时为准。业务和依赖只监听内网；公网只做部署和取证。系统盘使用 SSD，业务和 bot 各 50 GiB，依赖宿主 100 GiB，无需额外数据盘。四机合计 32 vCPU、64 GiB 内存、250 GiB 系统盘。公网带宽只影响部署和证据下载，建议先用 5 Mbps；发流走私网，不要求 40 Mbps 公网。这个预算只用于首轮校准，不保证万连或容量上限。

依赖宿主必须为验收专用机器，工具使用随机时间标识的 Compose project，不清除已有数据库。当前可靠任务关闭，NATS 仅作为预备依赖，不把其资源使用计为业务 RPC 负载。

单 Gate 首轮包见[Linux 验收包交付](acceptance/linux-ack-package-20261201.md)，双 Gate 包见[双 Gate 验收包交付](acceptance/linux-dual-gate-package-20261202.md)。诊断轮可能使用独立 overlay 构建，应按每轮报告核对包与脚本摘要，不能将某一早期包称为全部实测的最新包。本地指标收敛后的源码尚未重打云端验收包，也未验证性能变化。连接数与 CPU 预算以各轮资产为准，不按旧模板推断实测。无需独立 MsgQ、Pvp node 或客户端 Node.js。

## 实例准备清单

- 已确认 SSH 主机指纹并登记 known_hosts；工具始终 `StrictHostKeyChecking=yes`，不自动首次信任。SSH 用户按实际镜像填写，不默认 TencentOS 存在 ubuntu 用户。
- 控制端使用 Python 3.12+（安全解包过滤）；远端全部机器安装 Python 3.9+、sysstat（pidstat/sar）、procps（vmstat）、chrony、tar；启用时间同步，`chronyc waitsync 1 0.005` 应通过。系统开机尚未同步时先等待，不让编排放宽偏差。
- 实际运行用户具备足够文件描述符（首轮建议 soft limit 至少 65536）；P 是 Go 调度预算，不等于隔离 CPU 配额。工具记录 lscpu、affinity、cgroup v2 cpu.max 与 RLIMIT_NOFILE。
- 依赖宿主安装 Docker 和 Compose v2，运行用户可访问 Docker。预先拉取 `redis:8.8`、`mongo:8.0`、`quay.io/coreos/etcd:v3.5.15`、`nats:2.14.6-alpine`；运行时使用 `--pull never`，不把下载镜像计入准备期限。
- 私网放通依赖 2379/6379/27017/4222，Gate WS 9000、Login HTTP 9102、业务宿主登记入口 9200/9201 及 Due 自动分配的内部 RPC 监听端口。限于验收机器安全组互通，不能仅放通固定登记端口而阻断原生 Node 动态端口。
- 程序、工具和运行数据都写入 `/tmp/<RunID>/<HostID>`，目录必须新建；结束后仍保留远端文件供取证，不自动清除。大日志的清理由确认归档后单独执行。

## 制包与只读准备

```sh
# 在 txbot 工程中；新输出目录，使用既有服务端构建入口。
sh tools/package-linux.sh /private/tmp/txbench-linux-package
# 将 inventory 示例复制到本轮目录并填写当前地址、SSH 用户、私钥路径。
python3 tools/cloud.py prepare \
  --inventory /absolute/path/inventory.json \
  --bundle /private/tmp/txbench-linux-package \
  --output /private/tmp/txbench-cloud-run \
  --sessions 2000 --seconds 180 --prepare-seconds 180
```

包中包含 Linux/amd64 txbench、带 `txbench` 标签的 server、原生配置模板、业务 JSON 和远端监管工具。`package.json` 记录全部文件摘要，归档另有 SHA256。运行配置另存 `run-assets`，不改已校验原包。

prepare 使用现有 debug 模板，明确生成私网地址、独立发现前缀和 Mongo database、验收专用 Login IP 限流（2000/s）、info 日志。账号使用本轮独立前缀。Redis 使用独立依赖容器和 DB14；服务端保持原会话/邮箱预算，不默默扩容。Gate 与 Game 的 metrics 只监听宿主 loopback。

分片在 inventory 的 bot 宿主中显式列出，完整计划均分至这些分片，尾数分配给前面的分片。业务宿主不能承担分片。同一机器多个分片共用宿主 procs 设置，每个进程均为该 P；不能把两进程 P4 当作总 P4。

## 经授权后执行

### 云端一次性控制进程

跨机正式验收优先将同一份`cloud.py`放在云端依赖宿主执行；不注册业务Node，不新增常驻服务。Mac仅准备配置、启动控制进程和下载归档，Ready、Release、settled、最终Ack取证和关闭许可全部经私网SSH完成，避免公网控制延迟挤占原期限。

- inventory中所有`ssh`改用宿主私网地址，`identityFile`填写云端临时密钥的绝对路径。业务`privateIP`、负载和预算保持不变。
- 临时私钥仅在控制宿主生成和保管，不上传Mac原私钥；授权公钥限制来源为控制宿主私网IP，禁用转发和PTY，并设置到期时间。运行结束后撤销该公钥并删除临时私钥，不改动原管理密钥。
- 通过已信任的公网SSH读取目标ED25519主机公钥，与原known_hosts核对一致后登记私网地址，继续严格主机校验，不能对内网使用自动首次信任。
- 控制端Python必须支持现有`tarfile.extractall(filter='data')`；本次TencentOS Python 3.11.6含该接口，需实际核对，不能只按版本号推断。宿主还需ssh/scp，无需安装新的业务依赖。
- 原归档从已校验缓存复制，运行配置另存目录；再次核对归档和控制脚本摘要。控制进程以nohup或独立进程会话脱离Mac连接，保存PID、日志和真实退出码。不得将私钥打进运行证据归档。
- 先验证各目标私网SSH、包摘要和时间同步，再运行同一`run --output`入口；保留所有原期限、失败判定和依赖关闭顺序。控制宿主的资源占用也属于本轮部署条件，不能声称新增了一台独立控制机。

```sh
python3 tools/cloud.py run --output /private/tmp/txbench-cloud-run
```

1. SSH/SCP 上传并核对包 SHA256；远端校验程序与配置文件，不覆盖已有运行目录。
2. 上传完成后冻结统一 UTC Start。准备期限包含依赖启动、服务发现就绪、客户端 Login/选角及预热。当前 25 ms 接入间隔下 2000 会话至少约 50 秒，另有接入耗时；180 秒是首轮预算，不是接入速度保证。
3. 先依赖（端口、Mongo 索引），再 Game、Gate/Login（Registry running），最后各宿主自己的 txbench 分片。客户端仍自行验证接入和预热，服务 ready 不代替客户端 Ready。
4. 全部分片 Ready 身份与摘要一致后，在 Gate 采集邮箱基线并核对活动 SID 数，再原子分发 Release。任何分片迟到失败，不修改 Start、不减少分母。
5. 分片请求结算后显式 FlushAck，写出 settled 文件并保持连接；全片严格闭合后，控制端请求 Gate 即时采样，等待积压条数和字节归零。通过后才发放关闭许可。取证失败按原有退出流程收尾，不重投请求。后续步骤中的客户端结果在关闭许可后产生。
6. 远端监管进程通过 nohup 脱离 SSH，使用本机单调期限收尾。客户端失败、服务提前退出、取证进程提前退出均记录失败。普通业务/客户端总期限为正式窗口结束后 90 秒，进程组 TERM 最多等待 45 秒后 KILL，强杀不能通过。
7. 按客户端→Gate→Game→依赖的阶段顺序停止，同阶段最多4个宿主并行。已取得的客户端退出证据直接复用，不重复发送stop。其他宿主在同次SSH内读取已有退出结果，或发送stop并短等最多8秒；长排水继续轮询，单宿主等待使用从停止操作开始计算的60秒期限，不重置等待预算。若无法确认业务进程退出，不主动提前关依赖；依赖自监管期限为正式窗口结束后600秒，仍是有限回收。SSH断开后当前控制端可能拿不到最终结果，必须标记证据不完整并在恢复后回收，不能宣称远端已清理。
8. 收集原始分片结果与实际退出码，形成 observed 副本，在仍可访问的 bot 宿主复用同一 Linux `txbench summarize`。缺片仍占完整计划，供给率和已发完成率都保留；外层 cloud-result 额外记录服务/取证/回收是否完整。

## 取证与判定

- pidstat：各进程 CPU、RSS、上下文切换；sar：宿主网络；vmstat：宿主运行队列和资源；依赖宿主另保存 docker stats。
- chronyc tracking 与有限 waitsync：开始、结束均取证。5 ms 是本批统一窗口的预检要求，不证明请求延迟精度达到该值；请求延迟仍由发生器本机单调时间度量。
- metrics：仅周期抓取已有 `/metrics` 原文，不新建采集平台。缺失指标或请求错误必须如实记录，不能视为零。
- 运行文件：清单、包/配置摘要、实际 PID/可执行文件、命令和显式环境、Ready/Release、退出码、强杀记录和总结。
- `SupplyRate` 与 `LoadSatisfied` 评价目标负载是否送足；`UpCompletion`/`DownCompletion` 评价实际发起请求完成率；各分片和总响应 P99 门槛不变。`ClientPassed=true` 不等于整轮有效，必须同时检查 `cloud-result.status`、目标负载标识和服务端取证。

最终取证使用 `--evidence-barrier`，不依赖周期采样碰巧命中。每片在最后 Ack 本地提交后写出 `*.result.json.settled.json`，等待与运行清单身份一致的关闭许可；等待最长到正式窗口结束后 60 秒，取消立即收尾。控制端收齐后最多等待约 15 秒加一次采样开销，让 Gate 邮箱归零。原请求完成期限仍为窗口结束后 10 秒，取证等待不延长响应成功期限。

Ready放行、取证请求和关闭许可使用单次SSH原子写入，不走300秒超时的SCP。取证请求在同次SSH内最多等待8秒读取监管采样，SSH仍有25秒总超时；失败直接记录，不伪造采样或关闭许可。`control-events.jsonl`记录宿主、控制文件、开始时间、耗时及结果，供定位结束编排延迟。包上传与日志回收仍使用SCP，且不在正式负载窗口内。

`serverEvidence` 初始为 `unverified`，只有以下全部满足才为 `passed`：所有实际发起请求成功完成、预期下行全部按序消费、最后 Ack 本地提交成功、基线和最终活动 SID 数都等于总连接数、积压条数及字节均为零、邮箱接纳增量等于预期下行、当前运行邮箱发布错误与水位回收计数为零。指标必须真实存在、有限且非负；缺失、重置、会话减少或结算不闭合均不通过。欠发仍只影响供给率，不从完整计划删除。

这里的零丢失证据限定为本轮 Ping/Notify→Pong 实际已发消息的闭合及邮箱发布路径，不宣称 Due 每个内部队列都有独立满拒计数。在线取证只读取实际邮箱指标，不能用不属于当前链路的计数推断零丢失。调用映射与当时的本地验证见[最终 Ack 与零丢失取证](acceptance/server-evidence-20261201.md)；后续跨机实测及其适用构建见[完整压测报告](acceptance/cloud-final-report-20261202.md)。本阶段原始指标证据按各轮构建解释，不要求当前服务继续导出旧指标；分片结果使用同包 `txbench summarize` 汇总。

## 后续重新授权时的校准顺序

1. 20 会话、20/50、30 秒跨机联通与取证。
2. 通过后独立新运行目录：2000 会话、20/50、180 秒，计划上行 720 万、下行 1800 万。
3. 根据供给率、在途等待、响应/计划延迟和各宿主实际用核，决定优化发生器、扩旁路实例或评估后端预算；不自动追加矩阵，不直接进入万连或 KCP。

## 当前关闭诊断与双Gate准备

SSH非零退出保留宿主、退出码和stderr，不重试控制操作。双Gate编排与离线回归已完成，见下节；此前关闭调查见[评审记录](acceptance/cloud-control-and-dual-gate-20261202.md)。

## 双Gate对照编排

使用[双Gate inventory模板](../tools/cloud-inventory.dual-gate.example.json)。`loginHost`必须指定一个Gate宿主ID，只有它启动Login P1；两Gate分别使用本机私网监听/公告地址，全部bot仍访问唯一Login。单Gate省略loginHost时使用该Gate，不新增登录分配协议。

远端监管先启动Gate；唯一Login命令的`waitEndpoints`等待全部Gate RPC端点在同轮发现前缀下running，再启动Login。框架`startDiscovery`等待首份Watch快照，Login服务ready后才启动bot。这不是固定sleep，也不是仅检查端口。停止、前置进程退出或总期限到达时等待失败；不改变退出期限。

两Gate稳定候选下Login使用原生轮转；6000总会话放行前必须各3000，不能整除Gate数的会话配置拒绝准备。`gateMailboxBaseline`/`gateMailboxFinal`按宿主保存完整指标，`mailboxBaseline`/`mailboxFinal`保留求和视图。任何Gate缺失、SID不均分、计数回退、发布错误、回收或非零积压均不能通过；合计发布增量仍须与客户端已收总量严格闭合。原始metrics和系统采样分宿主保存，关闭顺序仍为bot→全部Gate→Game→依赖。

离线回归为24项Python测试（18.265秒），覆盖双Gate地址与唯一Login、发现等待与取消/超时、逐Gate缺失/不均分/未清空等。2026-12-02已完成双Gate云端冒烟、6000/7000/8000会话及定向诊断，见[实测汇总](acceptance/cloud-dual-ceiling-20261202.md)。

双Gate必须使用匹配的cloud_worker.py；本次新包已部署并核对server/txbench二进制与单Gate基线摘要一致。当前通过点为6000会话：Gate各P8、Game P6、两个bot各一个P8进程，20/50、180秒。7000/8000延迟超标；每bot宿主两个P4进程未改善，不作为新的部署要求。

包基线见[双Gate验收包交付](acceptance/linux-dual-gate-package-20261202.md)，云端重打包的传输摘要与逐文件校验见[部署实测](acceptance/cloud-dual-6000-20261202.md)。通过点不是长期稳态或Due纯吞吐上限，继续扩容需以独立运行证据为准。


## 下行比例

`cloud.py prepare --down-rate 20`选择20/20（每个Ping仅一个Pong），默认`--down-rate 50`仍为20/50（交替1/2条Notify后一个Pong）。上行保持20次/秒，不扩展任意比例。单进程`txbench run`同样支持`--down-rate`，清单模式由清单唯一决定，禁止CLI覆盖。

20/20清单使用`txbench-pong-v1`，20/50使用`txbench-alternate-v1`。两者保持完整计划分母、供给率与已发完成率、累计Ack及邮箱归零取证；场景、分母或通知数量不匹配会失败。服务端沿用现有txbench构建，20/20显式将`TXBENCH_PING_EXTRA_DOWN_COUNT`设为空，关闭额外Notify；不是丢弃通知或改动生产协议。20/20仅验证Pong路径，不冒充Notify→Pong的同等业务覆盖。

本批回归与构建摘要见[接线记录](acceptance/pong-mode-20261202.md)；8000会话180秒实测通过，见[20/20对照](acceptance/cloud-pong-8000-20261202.md)。
