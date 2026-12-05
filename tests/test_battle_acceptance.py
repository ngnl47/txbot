"""有限战斗验收的反例：错误身份或输入载荷不能推进消费确认。"""
import importlib.util
from pathlib import Path
import unittest
from copy import deepcopy
from unittest.mock import Mock, patch

spec = importlib.util.spec_from_file_location("control_process", Path(__file__).with_name("control-process.py"))
control = importlib.util.module_from_spec(spec)
spec.loader.exec_module(control)


class BattleAcceptance(unittest.TestCase):
    def test_recovery_commands_share_deadline_even_when_results_succeed(self):
        send = Mock(return_value="1")
        wait = Mock(return_value={"ok": True})
        with patch.object(control.time, "monotonic", side_effect=[1, 2, 3, 5, 6]):
            control.battle_step(send, wait, 5, "battle.status", "p1")
            with self.assertRaisesRegex(AssertionError, "已返回"):
                control.battle_step(send, wait, 5, "battle.catchup", "p1")
            with self.assertRaisesRegex(AssertionError, "待执行"):
                control.battle_step(send, wait, 5, "battle.confirm", "p1")
        self.assertEqual(send.call_count, 2)
        self.assertEqual([c.kwargs["deadline"] for c in wait.call_args_list], [5, 5])

    def test_exact_room_role_and_input(self):
        expected = {"targetFrame": 12, "inputSeq": 3, "moveX": 1, "moveY": 0, "commands": [{"commandID": 7, "code": 9}]}
        value = {"roomId": 70, "frames": [{"number": 11, "inputs": []}, {"number": 12, "inputs": [{"roleID": 47, **{k: v for k, v in expected.items() if k != "targetFrame"}}]}]}
        self.assertEqual(control.check_frames(value, 70, 47, 10, expected), (12, True))
        for kind in ("room", "role", "gap", "code", "missing"):
            with self.subTest(kind=kind):
                bad = deepcopy(value)
                if kind == "room": bad["roomId"] = 71
                if kind == "role": bad["frames"][1]["inputs"][0]["roleID"] = 48
                if kind == "gap": bad["frames"][0]["number"] = 10
                if kind == "code": bad["frames"][1]["inputs"][0]["commands"][0]["code"] = 8
                if kind == "missing": bad["frames"][1]["inputs"] = []
                with self.assertRaises(AssertionError):
                    control.check_frames(bad, 70, 47, 10, expected)
    def test_expiry_cannot_accept_changed_ttl_or_reused_room(self):
        room = {"roomId": 80, "battleEndsAt": 61000}
        control.check_expiry(room, 1000, 1010, 61050, [70, 71])
        for value, observed, old in [({"roomId":80,"battleEndsAt":6000},6050,[]), (room,81000,[]), (room,61050,[80])]:
            with self.subTest(room=value, observed=observed, old=old):
                with self.assertRaises(AssertionError):
                    control.check_expiry(value, 1000, 1010, observed, old)

    def test_automatic_start_uses_configured_duration_with_one_member(self):
        prepared = {"roomId": 90, "stage": "preparing", "createdAt": -1000, "prepareEndsAt": 1000,
                    "map": {"prepareSeconds": 2, "battleSeconds": 3}, "members": [{"roleID": 47}]}
        started = {**prepared, "stage": "fighting", "battleStartsAt": 1050, "battleEndsAt": 4050}
        control.check_automatic_start(prepared, started)
        control.check_expiry(started, 1050, 1050, 4100, [80], seconds=3)
        for changed in ({"battleStartsAt": 900, "battleEndsAt": 3900},
                        {"battleEndsAt": 61050}, {"roomId": 91}, {"members": []}):
            with self.subTest(changed=changed), self.assertRaises(AssertionError):
                control.check_automatic_start(prepared, {**started, **changed})

    def test_wait_for_current_cleanup_is_bounded_and_read_only(self):
        read = Mock(side_effect=[{"status": "unavailable"}, {"status": "none"}])
        with patch.object(control.time, "sleep"):
            control.wait_no_current(read)
        self.assertEqual(read.call_count, 2)
        with patch.object(control.time, "monotonic", side_effect=[0, 6]):
            with self.assertRaises(AssertionError):
                control.wait_no_current(lambda deadline: {"status": "unavailable"})

    def test_expected_failure_excludes_tool_and_progress_failures(self):
        control.check_failure({"ok":False,"error":{"code":"operation_failed"}})
        for code in ("deadline_exceeded","invalid_command","busy","frame_buffer","frame_progress"):
            with self.subTest(code=code), self.assertRaises(AssertionError):
                control.check_failure({"ok":False,"error":{"code":code}})

    def test_drain_rejection_still_requires_final_notification(self):
        seen = []
        rejected = {"ok": False, "error": {"code": "operation_failed"}}
        control.check_drain_failure(rejected, lambda: bool(seen), lambda deadline: seen.append("ended"), control.time.monotonic() + 1)
        self.assertEqual(seen, ["ended"])
        with self.assertRaises(AssertionError):
            control.check_drain_failure(rejected, lambda: False, lambda deadline: None, 0)
        with self.assertRaises(AssertionError):
            control.check_drain_failure({"ok": False, "error": {"code": "deadline_exceeded"}}, lambda: True, lambda deadline: None, 0)

    def test_late_success_cannot_pass_cleanup_or_drain_deadline(self):
        now = [0]
        def late_read(deadline):
            now[0] = 6
            return {"status": "none"}
        with self.subTest(kind="late"), patch.object(control.time, "monotonic", side_effect=lambda: now[0]):
            with self.assertRaises(AssertionError):
                control.wait_no_current(late_read)
        now[0] = 0
        seen = []
        def late_receive(deadline):
            now[0] = 6
            seen.append("ended")
        with self.subTest(kind="late"), patch.object(control.time, "monotonic", side_effect=lambda: now[0]):
            with self.assertRaises(AssertionError):
                control.check_drain_failure({"ok": False, "error": {"code": "operation_failed"}}, lambda: bool(seen), late_receive, 5)

    def test_automatic_start_rejects_wrong_preparation_deadline(self):
        prepared = {"roomId": 90, "stage": "preparing", "createdAt": 1000, "prepareEndsAt": 2000,
                    "map": {"prepareSeconds": 2, "battleSeconds": 3}, "members": [{"roleID": 47}]}
        started = {**prepared, "stage": "fighting", "battleStartsAt": 2050, "battleEndsAt": 5050}
        with self.assertRaises(AssertionError):
            control.check_automatic_start(prepared, started)

    def test_resume_requires_real_gap_and_history_consumption(self):
        before = {"generation":1,"executedFrame":10}
        restored = {"generation":2,"executedFrame":10,"recoveryFrame":14,"inputReady":False}
        caught = {"generation":2,"executedFrame":14,"inputReady":True}
        control.check_resume(before,restored,caught,1)
        for changed, pulls in [({**restored,"recoveryFrame":10},1),(restored,0)]:
            with self.subTest(restored=changed,pulls=pulls), self.assertRaises(AssertionError):
                control.check_resume(before,changed,caught,pulls)


class ProcessCleanup(unittest.TestCase):
    def test_control_termination_reaps_owned_client(self):
        import os
        import signal
        import subprocess
        import sys
        import tempfile
        import time
        with tempfile.TemporaryDirectory(prefix="txbot-control-stop-") as directory:
            root = Path(directory)
            client = root / "client"
            pidfile = root / "pid"
            client.write_text("#!/usr/bin/env python3\nimport os,time\nfrom pathlib import Path\nPath(" + repr(str(pidfile)) + ").write_text(str(os.getpid()))\nwhile True: time.sleep(1)\n")
            client.chmod(0o700)
            with (root / "log").open("w") as log:
                process = subprocess.Popen([sys.executable, str(Path(__file__).with_name("control-process.py")), "--client", str(client), "--login", "http://127.0.0.1:1", "--output", str(root / "out")], stdout=log, stderr=log)
                pid = None
                try:
                    deadline = time.monotonic() + 5
                    while not pidfile.exists():
                        self.assertIsNone(process.poll())
                        self.assertLess(time.monotonic(), deadline)
                        time.sleep(0.01)
                    pid = int(pidfile.read_text())
                    process.terminate()
                    self.assertNotEqual(process.wait(timeout=5), 0)
                    with self.assertRaises(ProcessLookupError):
                        os.kill(pid, 0)
                finally:
                    if process.poll() is None:
                        process.kill()
                        process.wait()
                    if pid is not None:
                        try: os.kill(pid, signal.SIGTERM)
                        except ProcessLookupError: pass


if __name__ == "__main__":
    unittest.main()
