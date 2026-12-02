# 6000会话准备阶段连接上限失败

日期：2026-12-01。RunID：`txbench-20261201T142345`。

## 条件与结果

复用同一Linux归档（SHA256 `c9f70819f6df56fd8323cb1729c5dad14fc2ac4d45ee87f7a0f08d742c71157f`）和私网控制编排。两台txbot各3000会话、各P4，Gate node和Game node各P6；20/50、180秒、8在途，原阈值不变。

准备阶段失败，未进入计划22:31:18.899–22:34:18.899的正式窗口。bot-a报告“接入2506: WS connection closed”，bot-b报告“接入2494: WS connection closed”。两者相加不能直接当作成功会话计数，但与Gate在5000连接边界的日志一致。

Gate在22:27:02.507835及22:27:02.508342明确记录`connection allocate error: too many connection`。当前正式Network未覆盖最大连接数；Due原生WS默认`maxConnNum=5000`，连接管理器在计数超过上限后拒绝分配。此次暴露的是连接数配置门槛，不是6000会话运行时吞吐或CPU上限。

无正式发流窗口，不报告有效P99、供给率、完成率或最终Ack/零丢失通过。当前完整通过基线仍为[双发生器4000会话](cloud-private-control-20261201.md)。

## 收尾与证据

两台客户端退出1；Gate、Login、Game退出0；依赖Compose受控退出130。所有宿主无强杀。五机临时控制公钥均已撤销，控制宿主临时私钥已删除；检查无残留验收进程及依赖容器。

原始证据：`/private/tmp/txbench-cloud-20261201/private-control-6000-evidence/run`。下载归档SHA256：`d583e510ca599eb0d95525be0c57f62a977407a94c69dd6af0b00323600b2e45`，与云端一致，归档不含临时私钥。[精简证据](cloud-6000-preparation-20261201.json)记录失败、退出与密钥撤销结果。

## 下一步

先通过Due原生`etc.network.ws.server.maxConnNum`配置入口显式设置足以容纳目标会话数的连接上限，并将其纳入部署取证；不修改Due fork、不放宽性能阈值。配置接线核对完成后，再补验同一6000会话负载；本轮尚未执行补验，不继续提高会话数。未修改业务代码，未提交Git。
