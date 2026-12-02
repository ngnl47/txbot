"""只验证本地进程收尾；不启动游戏服务或发流。"""
import importlib.util
from pathlib import Path
import subprocess
import sys
import unittest

spec = importlib.util.spec_from_file_location('bench_processes', Path(__file__).with_name('bench-processes.py'))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class ShutdownTest(unittest.TestCase):
    def test_normal_and_forced_exit(self):
        normal = subprocess.Popen([sys.executable, '-c', 'import time; time.sleep(60)'])
        stubborn = subprocess.Popen([sys.executable, '-c', 'import signal,time; signal.signal(signal.SIGTERM,signal.SIG_IGN); print("ready",flush=True); time.sleep(60)'], stdout=subprocess.PIPE, text=True)
        try:
            self.assertEqual(stubborn.stdout.readline().strip(), 'ready')
            forced = module.stop_all([normal, stubborn])
            self.assertEqual(forced, [stubborn.pid])
            self.assertNotEqual(normal.returncode, 0)
            self.assertNotEqual(stubborn.returncode, 0)
        finally:
            for p in (normal, stubborn):
                if p.poll() is None:
                    p.kill()
                p.wait()
            stubborn.stdout.close()


if __name__ == '__main__':
    unittest.main()
