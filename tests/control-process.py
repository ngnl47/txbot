#!/usr/bin/env python3
"""外部脚本持有一个 txbot 进程，分步驱动正式大厅与 SID 回放；不是发生器。"""
import argparse
import json
from pathlib import Path
import queue
import signal
import subprocess
import threading
import time


def require(condition, message):
    if not condition:
        raise AssertionError(message)


def check_frames(batch, room_id, role_id, executed, expected=None):
    require(batch["roomId"] == room_id, "收到其他房间帧")
    require(all(i["roleID"] == role_id for f in batch["frames"] for i in (f.get("inputs") or [])), "单成员房间收到其他玩家输入")
    last = executed
    found = False
    for frame in batch["frames"]:
        require(frame["number"] == last + 1, "连续消费缺帧")
        last = frame["number"]
        if expected is not None:
            for item in frame.get("inputs") or []:
                if item["roleID"] != role_id:
                    continue
                if any(c["commandID"] == expected["commands"][0]["commandID"] for c in (item.get("commands") or [])):
                    require(frame["number"] == expected["targetFrame"], "操作封入错误目标帧")
                if frame["number"] == expected["targetFrame"]:
                    require(all(item[key] == expected[key] for key in ("inputSeq", "moveX", "moveY", "commands")), "输入序号或原始载荷不符")
                    found = True
            require(frame["number"] < expected["targetFrame"] or found, "目标帧没有接纳输入")
    return last, found


def check_expiry(room, sent_ms, received_ms, ended_ms, old_rooms, seconds=60):
    require(room["roomId"] not in old_rooms, "新宿主复用了旧房间ID")
    require(sent_ms + seconds * 1000 <= room["battleEndsAt"] <= received_ms + seconds * 1000, "房间未按指定时长从实际开战计时")
    # 同机有限验收的观察容差，不是生产响应时延保证。
    require(room["battleEndsAt"] <= ended_ms <= room["battleEndsAt"] + 5_000, "房间未在原截止附近结束")


def check_automatic_start(prepared, started):
    require(prepared["map"]["prepareSeconds"] == 2 and prepared["prepareEndsAt"] - prepared["createdAt"] == 2000, "未应用指定的2秒准备期")
    require(started["roomId"] == prepared["roomId"] and started["stage"] == "fighting", "自动开战房间或阶段不符")
    require(started["members"] == prepared["members"] and len(started["members"]) == 1, "单人不足额开战成员不符")
    require(prepared["prepareEndsAt"] <= started["battleStartsAt"] <= prepared["prepareEndsAt"] + 1000, "未在准备期截止附近自动开战")
    require(started["battleEndsAt"] - started["battleStartsAt"] == prepared["map"]["battleSeconds"] * 1000, "自动开战未使用房间快照时长")


def wait_no_current(read):
    # 退出关联由房间低频 Tick 清理；只观察 Current，不重投 Create/Leave。
    deadline = time.monotonic() + 5
    while True:
        require(time.monotonic() < deadline, "房间关联未在有限等待内清理")
        current = read(deadline)
        require(time.monotonic() < deadline, "房间关联结果超出清理等待期限")
        if current["status"] == "none":
            return
        time.sleep(min(0.1, deadline - time.monotonic()))


def check_failure(result):
    require(not result["ok"], "预期操作失败")
    require(result["error"]["code"] == "operation_failed", f"工具或消费进度错误不能代替预期操作失败：{result}")


def check_drain_failure(result, ended, receive, deadline):
    check_failure(result)
    # 关闭先拒绝新业务，再排水通知；拒绝不代表最终状态已经到达。
    while not ended():
        require(time.monotonic() < deadline, "排水拒绝后未收到最终状态")
        receive(deadline)
        require(time.monotonic() < deadline, "最终状态超出排水等待期限")


def battle_step(send, wait, deadline, op, player, **fields):
    require(time.monotonic() < deadline, f"整轮追帧超时，待执行 {op}")
    result = wait(send(op, player, **fields), ok=None, deadline=deadline)
    require(time.monotonic() < deadline, f"整轮追帧超时，已返回 {op}")
    return result


def check_resume(before, restored, caught_up, pulls):
    require(restored["generation"] > before["generation"], "重连未切换代际")
    require(restored["executedFrame"] == before["executedFrame"], "重连丢失原执行进度")
    require(restored["recoveryFrame"] > before["executedFrame"] and not restored["inputReady"], "重连没有产生待补帧区间")
    require(pulls > 0, "重连未显式拉取历史")
    require(caught_up["generation"] == restored["generation"] and caught_up["executedFrame"] > restored["executedFrame"] and caught_up["inputReady"], "恢复未完成")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--client", required=True)
    parser.add_argument("--login", required=True)
    parser.add_argument("--output", required=True)
    parser.add_argument("--battle-config")
    parser.add_argument("--battle-phases", help="E验收的本机宿主阶段目录")
    args = parser.parse_args()
    if args.battle_phases and not args.battle_config:
        parser.error("battle-phases需要battle-config")
    def terminate(signum, _frame):
        # 由外部编排中止时也执行finally，回收本脚本持有的txbot。
        raise SystemExit(128 + signum)
    signal.signal(signal.SIGTERM, terminate)
    target = Path(args.output)
    target.mkdir(parents=True, exist_ok=True)
    evidence = {"status": "failed", "steps": [], "messages": []}
    with (target / "stderr.log").open("w") as log:
        child = subprocess.Popen([args.client, "--run-mode", "stdio", "--login", args.login] + (["--battle-config", args.battle_config] if args.battle_config else []), stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=log, text=True, bufsize=1)
        inbox = queue.Queue(maxsize=512)

        def read():
            try:
                for line in child.stdout:
                    inbox.put(json.loads(line), timeout=5)
            except BaseException as error:
                inbox.put(error, timeout=5)
            finally:
                inbox.put(None, timeout=5)

        reader = threading.Thread(target=read, daemon=True)
        reader.start()
        events, results = [], {}
        ordinal = 0

        def send(op, player=None, **fields):
            nonlocal ordinal
            ordinal += 1
            command = {"id": str(ordinal), "op": op, **fields}
            if player is not None:
                command["player"] = player
            child.stdin.write(json.dumps(command) + "\n")
            child.stdin.flush()
            return command["id"]

        def consume(deadline=None):
            remaining = 15 if deadline is None else min(15, deadline - time.monotonic())
            require(remaining > 0, "结果观察超时")
            message = inbox.get(timeout=remaining)
            require(deadline is None or time.monotonic() < deadline, "结果到达时已超出观察期限")
            require(isinstance(message, dict), f"stdout 非协议记录或提前结束：{message}")
            raw = json.dumps(message)
            require("recoveryCredential" not in raw and '"ticket"' not in raw and "debug:control" not in raw, "控制结果泄露凭据")
            evidence["messages"].append(message)
            if message["type"] == "event":
                events.append(message)
            else:
                require(message["type"] == "result", "未知输出类型")
                results[message["id"]] = message

        def wait(identity, ok=True, deadline=None):
            while identity not in results:
                consume(deadline)
            result = results.pop(identity)
            if ok is None:
                return result
            require(result["ok"] == ok, f"指令结果错误：{result}")
            return result.get("data")

        def call(player, name, *, deadline=None, **body):
            return wait(send("player.call", player, command=name, args=body), deadline=deadline)

        def reject(op, player, **fields):
            result = wait(send(op, player, **fields), ok=None)
            check_failure(result)
            # 当前公开错误只表示操作失败，不据此推断服务端的具体拒绝原因。
            evidence.setdefault("expectedFailures", []).append({"op": op, "player": player, "error": result["error"]})

        try:
            first = send("player.login", "p1", credential="debug:control-a")
            second = send("player.login", "p2", credential="debug:control-b")
            p1, p2 = wait(first), wait(second)
            require(p1["roleId"] != p2["roleId"], "两个玩家角色相同")
            evidence["steps"].append("单进程独立登录两个玩家，stdout 仅协议")
            require(call("p1", "Bag_Get")["items"] is not None, "背包未返回")
            call("p1", "Rank_GetServerRank")
            # 同玩家连续输入的生命周期操作必须按输入顺序执行。
            topic = "control-topic"
            subscribe = send("player.call", "p1", command="System_SubscribeNotify", args={"roleId": p1["roleId"], "topic": topic})
            ping = send("player.call", "p1", command="System_Ping", args={"probeID": 11})
            wait(subscribe)
            require(wait(ping)["probeID"] == 11, "请求关联错误")
            published = call("p2", "System_PublishNotify", roleId=p1["roleId"], topic=topic, content="control-online", num=1)
            require(published["delivered"] == 1, "在线通知未接纳")
            call("p1", "System_Ping", probeID=12)
            require(any(e["player"] == "p1" and e["data"].get("content") == "control-online" for e in events), "主动通知未输出")
            evidence["steps"].append("生成请求、连续指令、主动 event 与结果关联")
            before = wait(send("player.status", "p1"))
            wait(send("player.disconnect", "p1"))
            for number in range(1, 4):
                require(call("p2", "System_PublishNotify", roleId=p1["roleId"], content="control-offline", num=number)["delivered"] == 1, "离线通知未接纳")
            restored = wait(send("player.restore", "p1"))
            require(restored["sessionId"] == before["sessionId"], "恢复更换 SID")
            call("p1", "System_Ping", probeID=13)
            replay = [e for e in events if e["player"] == "p1" and e["data"].get("content") == "control-offline"]
            require([e["data"]["num"] for e in replay] == [1, 2, 3], "离线消息缺失或重复")
            require([e["sequence"] for e in replay] == list(range(before["ack"] + 1, before["ack"] + 4)), "最后 Ack 后的序号不连续")
            ack = wait(send("player.ack", "p1"))
            require(ack["ack"] >= before["ack"] + 4, "恢复后的累计 Ack 未推进")
            evidence["steps"].append("原 SID 与最后 Ack 恢复三条离线通知；恢复后继续请求与确认")
            if args.battle_config:
                sid = wait(send("player.status", "p1"))["sessionId"]
                room = call("p1", "FightRoom_Create", mapID=1001)["state"]["roomId"]
                wait(send("battle.enter", "p1", args={"roomId": room}))
                call("p1", "FightRoom_StartFight", roomId=room)
                wait(send("battle.probe", "p1"))
                roles = {"p1": p1["roleId"], "p2": p2["roleId"]}
                catchup_count = 0
                def ended(player, room_id):
                    return any(e["channel"] == "battle" and e["player"] == player and e["name"] == "FightRoom_State" and e["data"]["roomId"] == room_id and e["data"]["ended"] for e in events)
                def consume_battle(expected=None, player="p1", room_id=room, until_end=False, deadline=None, live_only=False):
                    nonlocal catchup_count
                    if deadline is None:
                        deadline = time.monotonic() + (65 if until_end else 15)
                    def step(op, ok=True, **fields):
                        result = battle_step(send, wait, deadline, op, player, **fields)
                        if ok is None:
                            return result
                        require(result["ok"], f"{op} 失败：{result}")
                        return result.get("data")
                    while True:
                        if until_end and ended(player, room_id):
                            return
                        progress = step("battle.status")
                        if not until_end and expected is None and progress["inputReady"]:
                            return
                        if expected is None and not until_end and not progress["watermarkFresh"]:
                            step("battle.probe")
                            if step("battle.status")["inputReady"]:
                                return
                        result = step("battle.frames", ok=None)
                        if not result["ok"] and result["error"]["code"] == "frame_gap":
                            require(not live_only, "操作广播缺失，不能用历史响应替代")
                            step("battle.catchup")
                            catchup_count += 1
                            continue
                        if not result["ok"] and until_end:
                            check_drain_failure(result, lambda: ended(player, room_id), consume, min(deadline, time.monotonic() + 5))
                            return
                        require(result["ok"], f"读帧失败：{result}")
                        batch = result["data"]
                        last, found = check_frames(batch, room_id, roles[player], progress["executedFrame"], expected)
                        confirmed = step("battle.confirm", args={"generation": batch["generation"], "executedFrame": last}, ok=None)
                        if not confirmed["ok"] and until_end:
                            check_drain_failure(confirmed, lambda: ended(player, room_id), consume, min(deadline, time.monotonic() + 5))
                            return
                        require(confirmed["ok"], f"确认执行进度失败：{confirmed}")
                        if expected is not None and found:
                            return
                consume_battle()
                timing = wait(send("battle.probe", "p1"))
                require(timing["networkRTTMicros"] >= 0 and timing["serverProcessingMicros"] >= 0, "探测时间分类错误")
                def battle_input(code, player="p1", room_id=room, live_only=False):
                    wait(send("battle.probe", player))
                    consume_battle(player=player, room_id=room_id)
                    req = wait(send("battle.input", player, args={"moveX": 1, "commands": [code]}))
                    consume_battle(req, player, room_id, live_only=live_only)
                    return req
                first_input = battle_input(9)
                before_resume = wait(send("battle.status", "p1"))
                wait(send("battle.disconnect", "p1"))
                # 主动跨过多个50ms封帧周期，确保验收到真实的重连追帧。
                time.sleep(0.5)
                # 大厅物理断开后仍能 Resume，验证真实入口只依赖此前领取的凭据。
                wait(send("player.disconnect", "p1"))
                deadline = time.monotonic() + 15
                wait(send("battle.resume", "p1", args={"roomId": room}), deadline=deadline)
                def recovery_step(op):
                    result = battle_step(send, wait, deadline, op, "p1")
                    require(result["ok"], f"{op} 失败：{result}")
                    return result["data"]
                restored_progress = recovery_step("battle.status")
                executed = before_resume["executedFrame"]
                require(executed < restored_progress["recoveryFrame"] <= executed + 32, "断线缺口不在一次补帧可覆盖范围")
                # 一次历史响应最多32帧。确认前 V 越过 E+32，超出部分只能来自实时广播。
                while recovery_step("battle.status")["sealedFrame"] <= executed + 32:
                    time.sleep(0.02)
                merged = recovery_step("battle.catchup")
                require(merged["generation"] == restored_progress["generation"] and
                        merged["executedFrame"] == executed and merged["receivedFrame"] > executed + 32,
                        f"首次确认前未合流实时帧：{merged}")
                pulls_before = catchup_count
                consume_battle(deadline=deadline)
                caught_up = recovery_step("battle.status")
                check_resume(before_resume, restored_progress, caught_up, 1 + catchup_count - pulls_before)
                evidence["resumeProgress"] = {"before": before_resume, "restored": restored_progress, "beforeConfirm": merged, "caughtUp": caught_up, "historyPulls": 1 + catchup_count - pulls_before}
                second_input = battle_input(10, live_only=True)
                evidence["resumeProgress"]["broadcastInput"] = second_input
                wait(send("player.restore", "p1"))
                require(second_input["inputSeq"] == 1 and second_input["commands"][0]["commandID"] > first_input["commands"][0]["commandID"], "重连进度混淆")
                wait(send("battle.leave", "p1"))
                reject("battle.input", "p1", args={})
                call("p1", "System_Ping", probeID=32)
                require(wait(send("player.status", "p1"))["sessionId"] == sid, "战斗改变大厅 SID")
                evidence["steps"].append("玩家 API：KCP Connect/Probe/Input/Resume/Catchup/Progress/Leave，连续帧显式消费，旧新会话隔离，大厅 SID 保留")
                wait_no_current(lambda deadline: call("p1", "FightRoom_Current", deadline=deadline))
                # 使用已有逐房覆盖字段，有限验证自动开战；不修改地图源和正式时长。
                automatic = call("p1", "FightRoom_Create", mapID=1002, options={"prepareSeconds": 2, "battleSeconds": 3, "allowUnderfilledStart": True, "allowOwnerStart": False})["state"]
                require(automatic["map"]["mapID"] == 1002 and automatic["map"]["playerCount"] == 4, "第二张地图快照不符")
                require(automatic["stage"] == "preparing", "自动场景未经历准备期")
                auto_id = automatic["roomId"]
                wait(send("battle.enter", "p1", args={"roomId": auto_id}))
                # 只等待服务端阶段通知；不发送 StartFight，也不以失败请求轮询开战。
                while True:
                    fighting = next((e["data"] for e in events if e["channel"] == "battle" and e["player"] == "p1" and e["name"] == "FightRoom_State" and e["data"]["roomId"] == auto_id and e["data"]["stage"] == "fighting"), None)
                    if fighting is not None:
                        break
                    consume()
                check_automatic_start(automatic, fighting)
                battle_input(18, room_id=auto_id)
                consume_battle(room_id=auto_id, until_end=True)
                observed = time.time_ns() // 1_000_000
                check_expiry(fighting, fighting["battleStartsAt"], fighting["battleStartsAt"], observed, [room], seconds=3)
                wait_no_current(lambda deadline: call("p1", "FightRoom_Current", deadline=deadline))
                evidence["automaticRoom"] = {"prepared": automatic, "started": fighting, "endedObservedAt": observed}
                evidence["steps"].append("map1002单人不足额到期自动开战，房间覆盖2秒准备/3秒战斗，持续消费至结束")
                if args.battle_phases:
                    phases = Path(args.battle_phases)
                    phases.mkdir(parents=True, exist_ok=True)
                    rooms = {player: call(player, "FightRoom_Create", mapID=1001)["state"]["roomId"] for player in roles}
                    require(rooms["p1"] != rooms["p2"], "两个玩家共享房间ID")
                    for player, room_id in rooms.items():
                        wait(send("battle.enter", player, args={"roomId": room_id}))
                        call(player, "FightRoom_StartFight", roomId=room_id)
                        wait(send("battle.probe", player))
                        consume_battle(player=player, room_id=room_id)
                        battle_input(21 if player == "p1" else 22, player, room_id)
                    # 不属于该房间的玩家拿不到新凭据；失败不能破坏自己的连接。
                    reject("battle.enter", "p1", args={"roomId": rooms["p2"]})
                    battle_input(23, "p1", rooms["p1"])
                    evidence["hostARooms"] = rooms
                    evidence["steps"].append("A宿主：两个玩家各自房间输入隔离，跨玩家入房拒绝后原连接可用")
                    marker = phases / "a-ready.json"
                    marker.with_suffix(".tmp").write_text(json.dumps(rooms))
                    marker.with_suffix(".tmp").replace(marker)
                    # stdout读取线程始终运行；两玩家继续消费，等待编排关闭A。
                    deadline = time.monotonic() + 35
                    while not all(ended(player, rid) for player, rid in rooms.items()):
                        require(time.monotonic() < deadline, "A宿主排水未收到两个房间最终状态")
                        for player, rid in rooms.items():
                            if not ended(player, rid):
                                result = wait(send("battle.frames", player), ok=None)
                                if result["ok"]:
                                    progress = wait(send("battle.status", player))
                                    last, _ = check_frames(result["data"], rid, roles[player], progress["executedFrame"])
                                    confirm = wait(send("battle.confirm", player, args={"generation": result["data"]["generation"], "executedFrame": last}), ok=None)
                                    if not confirm["ok"]:
                                        check_drain_failure(confirm, lambda: ended(player, rid), consume, deadline)
                                else:
                                    check_drain_failure(result, lambda: ended(player, rid), consume, deadline)
                    while not (phases / "a-stopped.json").exists():
                        require(time.monotonic() < deadline, "A进程退出确认缺失")
                        time.sleep(0.05)
                    for player, rid in rooms.items():
                        reject("battle.resume", player, args={"roomId": rid})
                    evidence["steps"].append("A正常排水收到最终状态；B存活时旧房间恢复被拒绝")
                    next_room = call("p2", "FightRoom_Create", mapID=1001)["state"]
                    rid = next_room["roomId"]
                    wait(send("battle.enter", "p2", args={"roomId": rid}))
                    start_sent_at = time.time_ns() // 1_000_000
                    next_room = call("p2", "FightRoom_StartFight", roomId=rid)["state"]
                    start_received_at = time.time_ns() // 1_000_000
                    wait(send("battle.probe", "p2"))
                    consume_battle(player="p2", room_id=rid)
                    battle_input(31, "p2", rid)
                    # 持续显式消费，不能靠堵塞读端制造邮箱溢出来证明自然到期。
                    consume_battle(player="p2", room_id=rid, until_end=True)
                    ended_at = time.time_ns() // 1_000_000
                    check_expiry(next_room, start_sent_at, start_received_at, ended_at, rooms.values())
                    reject("battle.input", "p2", args={})
                    reject("battle.resume", "p2", args={"roomId": rid})
                    evidence["hostBRoom"] = {**next_room, "startSentAt": start_sent_at, "startReceivedAt": start_received_at, "endedObservedAt": ended_at}
                    evidence["steps"].append("B宿主：新房可操作，持续消费至原60秒截止；结束后输入与恢复拒绝")
                    for player in roles:
                        call(player, "System_Ping", probeID=40)
                        wait(send("player.ack", player))
                    require(wait(send("player.status", "p1"))["sessionId"] == sid, "宿主交接改变大厅SID")
                    evidence["steps"].append("Pvp宿主退出与房间结束后，大厅请求和累计Ack继续可用")
            wait(send("player.release", "p1"))
            require(call("p2", "System_Ping", probeID=14)["probeID"] == 14, "释放玩家影响共享连接")
            wait(send("unknown"), ok=False)
            wait(send("player.status", "p2"))
            evidence["steps"].append("释放单玩家不影响另一玩家；错误指令后继续操作")
            child.stdin.close()
            require(child.wait(timeout=15) == 0, "EOF 未正常退出")
            reader.join(timeout=5)
            require(not reader.is_alive(), "stdout 未结束")
            require("Client" in (target / "stderr.log").read_text(), "Due 日志未导向 stderr")
            evidence["steps"].append("保留玩家时 stdin EOF 正常关闭；日志进入 stderr")
            evidence["status"] = "passed"
        except BaseException as error:
            evidence["error"] = str(error)
            raise
        finally:
            if child.poll() is None:
                child.terminate()
                try:
                    child.wait(timeout=15)
                except subprocess.TimeoutExpired:
                    child.kill()
                    child.wait()
            evidence["exitCode"] = child.returncode
            child.stdout.close()
            (target / "result.json").write_text(json.dumps(evidence, ensure_ascii=False, indent=2) + "\n")
    print(json.dumps({"status": evidence["status"], "steps": evidence["steps"]}, ensure_ascii=False))


if __name__ == "__main__":
    main()
