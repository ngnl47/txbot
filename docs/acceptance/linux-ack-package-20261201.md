# Linux 验收包交付核对

日期：2026-12-01。复用现有 txbench 与制包入口，仅制包、离线配置核验和工具回归；未连接云实例、未发流、未提交。

## 交付物

- 解包目录：`/private/tmp/txbench-linux-ack-evidence-20261201`
- 原始归档：`/private/tmp/txbench-linux-ack-evidence-20261201.tar.gz`，旁附 `.sha256`。
- 离线部署检查目录：`/private/tmp/txbench-ack-deployment-20261201`。
- 机器地址使用文档保留地址 192.0.2.0/24 和示意内网地址，不可直接部署；实例准备好后须以真实 inventory 重新 prepare。
- 构建来自当前未提交工作区，不将 HEAD 提交号当作完整构建身份。临时目录不是长期归档，不纳入 Git。

| 身份 | SHA256 |
|---|---|
| archiveSHA256 | `9281ada86001f2b04d7e6033b8fab8161faceeb0dca364e56d1cfdb3425d0317` |
| deploymentArchiveSHA256 | `c643de9d7dce5615af649e298152b0f306f61b7131322b8ba12feda5454ec512` |
| clientSHA256 | `dd1725844dff6795e70a29e6362b4a8b73dc8aabff4cbaeda2eb0841f949b054` |
| serverSHA256 | `7b8565aa737f3990c8d4e984f5e10783afd5daf1b06d2a6031ed2570181d404a` |
| workerSHA256 | `a26ccc7cb225d23236b66b20fca875f831a223f889097f26699e0b60e996721b` |
| controllerSHA256 | `746dd37b66cc3ca67fe5f078690e7ae1282adc0accef38a8bccc0b24f7a20908` |
| manifestSHA256 | `61bf55e03a0727d2062b36daf57d141d7fa097b46bdd68e152949ee1af004daa` |

prepare 会重新生成部署归档，压缩包摘要与原始归档不同；已逐项验证两份归档中 24 个文件均与 package.json 一致。上传时必须核对实际 deployment 目录中的 package.tar.gz，不能拿原始归档摘要代替。控制端 cloud.py 不在 Linux 运行包内，故另记录摘要；本次离线清单摘要仅适用于示意地址，真实地址生成的新清单应另行记录。

## 实际核验

- Linux/amd64、CGO 关闭；txbench 和 server 均为静态 ELF。制包退出 0。Go 模块缓存写入的沙箱提示不影响本次构建完成。
- server 使用既有 txbench 构建标签，与前一包服务端 SHA256 相同；没有生产链路改动。
- 24 个文件摘要、原始及部署归档内容、各宿主 configFiles、清单中的客户端和服务端身份全部核对通过。
- 工具回归 `python3 -m unittest discover -s tests -p '*_test.py'`：10 项通过，8.361 秒；本轮未重复业务流量验收。
- manifest-template 保留 2000 会话、20/50、180 秒、8 在途，未提前填 Start；准备期限 180 秒。完整计划上行 720 万、下行 1800 万。
- bot P4；Gate P6，独立 Login P1；Game P6。验收专用 Login IP 限流 2000/s；Registry、Redis、Mongo、Login 和 WS 使用配置中的私网地址；metrics 仅 loopback。
- 当前模板每目标连接数为 5；单 SID 1024 条/1 MiB，实例回放预算 256 MiB、回收水位 192 MiB；本轮不调整这些参数。
- 所有 txbench 分片显式携带 `--evidence-barrier`；运行包的监管脚本包含按请求即时采集 metrics，控制端包含基线、结算、最终 Ack 与关闭许可接线。
- 供给率与已发请求完成率分开，原完成率 ≥99.99%、响应 P99 <60ms 不变。零丢失另按严格闭合与有效邮箱指标判断，缺失不是零。

## 部署边界

最终建议四台同系列、同地域/可用区/VPC 的 8 核16 GiB TencentOS Server 4 x86_64。具体清单、依赖、端口与取证顺序见[跨机部署清单](../cloud-deployment.md)。先20会话联通，再经确认跑2000会话校准；不是万连能力承诺。

最终 Ack/零丢失的源码映射和先前针对性回归见[取证记录](server-evidence-20261201.md)。本轮只证明包和离线配置具备接线，不能证明真实 TencentOS、SSH、Docker 或跨机 Ack 取证已经通过。
