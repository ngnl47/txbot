#!/usr/bin/env python3
"""正式 Login/Gate/Game 的单次有限验收，依赖与进程均隔离。"""
from contextlib import ExitStack
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from datetime import datetime, timezone, timedelta

ROOT = Path(__file__).resolve().parents[1]
SERVER = ROOT.parent / "txgame/server"
sys.path.insert(0, str(SERVER / "cmd/internal/deploytest"))
from due_dual import dependencies, allocate_addresses, render_assets, members, wait_for, require, stop_process
from due_evidence import sha256, file_manifest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--scenario", choices=("lobby", "replay", "restart", "control", "traffic", "sharded", "battle", "battle-resume"), default="lobby")
    parser.add_argument("--sessions", type=int, default=4, help="sharded 场景的总会话数")
    parser.add_argument("--seconds", type=int, default=2, help="sharded 场景的正式窗口秒数")
    parser.add_argument("--shards", type=int, default=2, help="sharded 场景的独立进程数")
    args = parser.parse_args()
    if args.sessions <= 0 or args.seconds <= 0 or not 1 <= args.shards <= args.sessions:
        parser.error("需要正会话数、正秒数，且 1 <= shards <= sessions")
    if args.scenario != "sharded" and (args.sessions, args.seconds, args.shards) != (4, 2, 2):
        parser.error("sessions/seconds/shards 仅用于 sharded 场景")
    run = Path(tempfile.mkdtemp(prefix="txbot-" + args.scenario + "-"))
    print(run, flush=True)
    evidence = {"status": "failed", "kind": "formal-source-entry", "scenario": args.scenario, "containers": {}, "processes": {}}
    evidence["driversSHA256"] = {p.name: sha256(p) for p in (Path(__file__), ROOT / "tests/control-process.py")}
    env = dict(os.environ, GOCACHE="/private/tmp/tx-go-build")
    if args.scenario in ("traffic", "sharded"):
        env["TXBENCH_PING_EXTRA_DOWN_COUNT"] = "alternate"
        evidence["buildTags"] = ["txbench"]
        evidence["extraDownCount"] = "alternate"
    client_name = "txbench" if args.scenario in ("traffic", "sharded") else "txbot"
    evidence["clientEntry"] = "cmd/" + client_name
    try:
        # 摘要包含工作区实际源码，不以 HEAD 代表未提交构建。私钥仅留在临时资产中。
        evidence["goVersion"] = subprocess.check_output(["go", "version"], text=True).strip()
        evidence["source"] = {}
        for repo in ("tx", "txgame", "txbot", "due-for-tx"):
            root = ROOT.parent / repo
            names = subprocess.check_output(["git", "ls-files", "-co", "--exclude-standard", "-z"], cwd=root).decode().split("\0")
            paths = {root / name for name in names if name and ((root / name).suffix == ".go" or (root / name).name in ("go.mod", "go.sum")) and (root / name).is_file()}
            evidence["source"][repo] = file_manifest(root, paths)
        for name, cwd, target in (("server", SERVER, "./cmd/server"), (client_name, ROOT, "./cmd/" + client_name)):
            subprocess.run(["go", "build"] + (["-tags", "txbench"] if name == "server" and args.scenario in ("traffic", "sharded") else []) + ["-o", str(run / name), target], cwd=cwd, env=env, check=True)
            evidence[name + "SHA256"] = sha256(run / name)
        if args.scenario == "restart":
            subprocess.run(["go", "test", "-c", "-o", str(run / "restart.test"), "./internal/app"], cwd=ROOT, env=env, check=True)
            evidence["restartTestSHA256"] = sha256(run / "restart.test")
        with ExitStack() as stack:
            resources = dependencies(stack, evidence, "txbot_t1a")
            addresses = allocate_addresses()
            discovery = "/txbot/t1a/discovery"
            render_assets(run, addresses, resources, "transports", discovery, "txbot_t1a")
            if args.scenario in ("battle", "battle-resume"):
                private = subprocess.check_output(["openssl", "genpkey", "-algorithm", "RSA", "-pkeyopt", "rsa_keygen_bits:2048"], stderr=subprocess.DEVNULL, text=True)
                public = subprocess.check_output(["openssl", "pkey", "-pubout"], input=private, text=True)
                (run / "battle.yml").write_text("publicKey: |\n" + "".join("  " + line + "\n" for line in public.splitlines()))
                addresses["pvp-b"] = addresses["game-b"]
                for asset in ("a", "b"):
                    app_path = run / f"assets-{asset}/debug/app.yml"
                    text = app_path.read_text()
                    require("    kcp: null" in text, "missing optional KCP configuration")
                    text = text.replace("    kcp: null", "    kcp:\n      address: 127.0.0.1:0\n      timeout: 5s\n      privateKey: |\n" + "".join("        " + line + "\n" for line in private.splitlines()))
                    app_path.write_text(text)
            evidence["assets"] = file_manifest(run, (p for folder in ("assets-a", "assets-b") for p in (run / folder).rglob("*") if p.is_file()))
            evidence["businessConfig"] = file_manifest(SERVER / "gen/config/json", (SERVER / "gen/config/json").rglob("*.json"))
            processes = {}
            services = [("game", "game"), ("gate", "gate-a"), ("login", "login")]
            if args.scenario in ("battle", "battle-resume"):
                services.insert(0, ("pvp", "pvp"))
            def start(service, slot, name=None, assets="a"):
                name = name or service
                log = stack.enter_context((run / (name + ".log")).open("w"))
                proc = subprocess.Popen([str(run / "server"), "--services", service, "--env", "debug", "--assets-root", str(run / ("assets-" + assets))], cwd=run, env=dict(env, TXGAME_RPC_LISTEN=addresses[slot], TXGAME_INSTANCE_ENDPOINT=addresses[slot]), stdout=log, stderr=subprocess.STDOUT)
                processes[name] = proc
                evidence["processes"][name] = {"pid": proc.pid}
                def stop(proc=proc, name=name):
                    code = stop_process(proc)
                    evidence["processes"][name]["exitCode"] = code
                    require(code == 0, f"{name} exit {code}")
                stack.callback(stop)
                def ready(proc=proc, slot=slot, service=service):
                    require(proc.poll() is None, f"{service} exited early")
                    return any(m["endpoint"] == addresses[slot] and m["status"] == "running" for m in members(resources["etcd"][1], discovery))
                wait_for(service + " not ready", ready)
                return proc
            for service, slot in services:
                start(service, slot)
            evidence["clients"] = {}
            if args.scenario == "restart":
                log = stack.enter_context((run / "restart-client.log").open("w"))
                client = subprocess.Popen([str(run / "restart.test"), "-test.run=^TestGateRestartRelogin$", "-test.v", "-test.timeout=80s"], cwd=run, env=dict(env, TXBOT_RESTART_DIR=str(run), TXBOT_LOGIN_URL="http://" + addresses["http"]), stdout=log, stderr=subprocess.STDOUT)
                # 编排异常时仍回收客户端；成功路径提前等待并核验退出码。
                stack.callback(lambda: stop_process(client) if client.poll() is None else None)
                def restart_ready():
                    require(client.poll() is None, "restart client exited before barrier")
                    return (run / "restart-ready").exists()
                wait_for("restart client barrier missing", restart_ready)
                code = stop_process(processes["gate"])
                evidence["processes"]["gate"]["exitCode"] = code
                require(code == 0, f"old Gate exit {code}")
                gate_log = stack.enter_context((run / "gate-restarted.log").open("w"))
                gate = subprocess.Popen([str(run / "server"), "--services", "gate", "--env", "debug", "--assets-root", str(run / "assets-a")], cwd=run, env=dict(env, TXGAME_RPC_LISTEN=addresses["gate-a"], TXGAME_INSTANCE_ENDPOINT=addresses["gate-a"]), stdout=gate_log, stderr=subprocess.STDOUT)
                evidence["processes"]["gate-restarted"] = {"pid": gate.pid}
                def stop_gate():
                    code = stop_process(gate)
                    evidence["processes"]["gate-restarted"]["exitCode"] = code
                    require(code == 0, f"restarted Gate exit {code}")
                stack.callback(stop_gate)
                def gate_ready():
                    require(gate.poll() is None, "restarted Gate exited early")
                    return any(m["endpoint"] == addresses["gate-a"] and m["status"] == "running" for m in members(resources["etcd"][1], discovery))
                wait_for("restarted Gate not ready", gate_ready)
                (run / "restart-done").write_text("ready")
                code = client.wait(timeout=70)
                evidence["clients"]["restart"] = {"exitCode": code}
                require(code == 0, "restart client failed; see restart-client.log")
            if args.scenario in ("control", "battle-resume"):
                result = subprocess.run([sys.executable, str(ROOT / "tests/control-process.py"), "--client", str(run / "txbot"), "--login", "http://" + addresses["http"], "--output", str(run / "control")] + (["--battle-config", str(run / "battle.yml")] if args.scenario == "battle-resume" else []), capture_output=True, text=True, timeout=90)
                (run / "control.log").write_text(result.stdout + result.stderr)
                evidence["clients"]["control"] = {"exitCode": result.returncode}
                if (run / "control/result.json").exists():
                    evidence["clients"]["control"]["result"] = json.loads((run / "control/result.json").read_text())
                require(result.returncode == 0, "控制进程验收失败，见 control.log")
            if args.scenario == "sharded":
                shards, first = [], 0
                for i in range(args.shards):
                    count = args.sessions // args.shards + (i < args.sessions % args.shards)
                    shards.append({"ID": f"client-{i}", "First": first, "Count": count})
                    first += count
                evidence["profile"] = {"sessions": args.sessions, "seconds": args.seconds, "shards": args.shards, "upRate": 20, "downRate": 50, "gomaxprocsEnv": env.get("GOMAXPROCS", "auto")}
                manifest = {"Version": 1, "RunID": run.name, "AccountPrefix": "debug:" + run.name, "LoginURL": "http://" + addresses["http"], "ServerID": 1001, "Start": (datetime.now(timezone.utc) + timedelta(seconds=10)).isoformat(), "Sessions": args.sessions, "Seconds": args.seconds, "UpRate": 20, "DownRate": 50, "MaxPending": 8, "TimeoutMS": 10000, "CleanupMS": 10000, "BufferBytes": 1 << 20, "Build": {"ClientSHA256": evidence["txbenchSHA256"], "ServerSHA256": evidence["serverSHA256"], "Scenario": "txbench-alternate-v1"}, "Shards": shards}
                path = run / "run.json"
                path.write_text(json.dumps(manifest))
                result = subprocess.run([sys.executable, str(ROOT / "tests/bench-processes.py"), "--manifest", str(path), "--client", str(run / "txbench"), "--server-package", str(run / "server"), "--output", str(run / "shards")], capture_output=True, text=True, timeout=args.seconds + 70)
                (run / "sharded.log").write_text(result.stdout + result.stderr)
                evidence["clients"]["sharded"] = {"exitCode": result.returncode}
                if (run / "shards/evidence.json").exists():
                    evidence["clients"]["sharded"]["orchestration"] = json.loads((run / "shards/evidence.json").read_text())
                if (run / "shards/summary.json").exists():
                    evidence["clients"]["sharded"]["summary"] = json.loads((run / "shards/summary.json").read_text())
                require(result.returncode == 0, "分片验收失败，见 sharded.log")
            for phase in (() if args.scenario in ("restart", "sharded", "control", "battle-resume") else (("new-account", "existing-account") if args.scenario == "lobby" else ("new-account",))):
                command = [str(run / client_name)]
                if args.scenario in ("traffic", "sharded"):
                    command += ["run"]
                else:
                    command += ["--scenario", args.scenario, "--peer-credential", "debug:txbot-t1b-peer"]
                if args.scenario == "battle":
                    command += ["--battle-config", str(run / "battle.yml")]
                command += ["--login", "http://" + addresses["http"], "--credential", "debug:txbot-t1a", "--server", "1001"]
                result = subprocess.run(command, cwd=run, env=env, capture_output=True, text=True, timeout=90)
                (run / (phase + ".log")).write_text(result.stdout + result.stderr)
                evidence["clients"][phase] = {"exitCode": result.returncode}
                records = [json.loads(line) for line in result.stdout.splitlines() if line.startswith('{')]
                report = next(x for x in records if "steps" in x)
                evidence["clients"][phase]["result"] = report
                require(result.returncode == 0, f"txbot failed; see {phase}.log")
                require(report["status"] == "passed", "client reported failure")
                if args.scenario != "traffic":
                    require(("CreateRole" in report["steps"]) == (phase == "new-account"), "角色创建分支错误")
            if args.scenario == "battle":
                # 同一对普通二进制，两个配置地图及两种指定阵营；不建立新运行器。
                for map_id, team in ((1001, 2), (1002, 1)):
                    phase = f"pair-{map_id}-{team}"
                    result = subprocess.run([str(run / "txbot"), "--scenario", "battle-pair", "--battle-map", str(map_id), "--peer-team", str(team), "--battle-config", str(run / "battle.yml"), "--login", "http://" + addresses["http"], "--credential", "debug:" + phase + "-owner", "--peer-credential", "debug:" + phase + "-peer", "--server", "1001"], cwd=run, env=env, capture_output=True, text=True, timeout=90)
                    (run / (phase + ".log")).write_text(result.stdout + result.stderr)
                    evidence["clients"][phase] = {"exitCode": result.returncode, "mapID": map_id, "peerTeam": team}
                    records = [json.loads(line) for line in result.stdout.splitlines() if line.startswith('{')]
                    report = next((x for x in records if "steps" in x), None)
                    evidence["clients"][phase]["result"] = report
                    require(result.returncode == 0 and report is not None and report["status"] == "passed", f"双玩家验收失败，见{phase}.log")
                phases = run / "battle-phases"
                phases.mkdir()
                control_log = stack.enter_context((run / "control.log").open("w"))
                control = subprocess.Popen([sys.executable, str(ROOT / "tests/control-process.py"), "--client", str(run / "txbot"), "--login", "http://" + addresses["http"], "--output", str(run / "control"), "--battle-config", str(run / "battle.yml"), "--battle-phases", str(phases)], stdout=control_log, stderr=subprocess.STDOUT)
                def finish_control():
                    code = stop_process(control) if control.poll() is None else control.returncode
                    evidence["clients"]["control"] = {"exitCode": code}
                    if (run / "control/result.json").exists():
                        evidence["clients"]["control"]["result"] = json.loads((run / "control/result.json").read_text())
                stack.callback(finish_control)
                def phase_ready():
                    require(control.poll() is None, "KCP控制验收提前退出，见control.log")
                    return (phases / "a-ready.json").exists()
                wait_for("A宿主房间未就绪", phase_ready)
                evidence["topologyA"] = members(resources["etcd"][1], discovery)
                start("pvp", "pvp-b", name="pvp-b", assets="b")
                evidence["topologyAB"] = members(resources["etcd"][1], discovery)
                code = stop_process(processes["pvp"])
                evidence["processes"]["pvp"]["exitCode"] = code
                require(code == 0, f"Pvp A排水退出失败 {code}")
                def retired():
                    current = members(resources["etcd"][1], discovery)
                    return current if all(m["endpoint"] != addresses["pvp"] for m in current) else None
                evidence["topologyB"] = wait_for("A宿主退出登记未移除", retired)
                require(any(m["endpoint"] == addresses["pvp-b"] and m["status"] == "running" for m in evidence["topologyB"]), "B宿主未保持运行")
                marker = phases / "a-stopped.json"
                marker.with_suffix(".tmp").write_text(json.dumps({"exitCode": code}))
                marker.with_suffix(".tmp").replace(marker)
                # 包含真实60秒自然到期，非每步请求的超时放宽。
                code = control.wait(timeout=100)
                require(code == 0, "KCP双宿主控制验收失败，见control.log")
        evidence["status"] = "passed"
    except BaseException as error:
        evidence["error"] = str(error)
        raise
    finally:
        (run / "evidence.json").write_text(json.dumps(evidence, ensure_ascii=False, indent=2) + "\n")


if __name__ == "__main__":
    main()
