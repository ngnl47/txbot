#!/usr/bin/env python3
"""远端一次性监管：独立于 SSH 的总期限、进程组回收和系统工具取证。"""
import argparse
import base64
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import signal
import socket
import resource
import subprocess
import time
import urllib.request


def write(path, value):
    tmp = path.with_suffix('.tmp')
    tmp.write_text(json.dumps(value, ensure_ascii=False, indent=2) + '\n')
    tmp.replace(path)


def verify(root, files):
    for name, digest in files.items():
        if hashlib.sha256((root / name).read_bytes()).hexdigest() != digest:
            raise ValueError('包摘要不符：' + name)


def verify_build(files, build):
    if files.get('txbench') != build['ClientSHA256'] or files.get('server') != build['ServerSHA256']:
        raise ValueError('实际程序与运行清单构建身份不符')


def command(args):
    p = subprocess.run(args, capture_output=True, text=True, timeout=15)
    return {'argv': args, 'exitCode': p.returncode, 'stdout': p.stdout, 'stderr': p.stderr}


def preflight():
    commands = [['uname', '-a'], ['lscpu'], ['free', '-b'], ['df', '-h', '.'],
                ['chronyc', 'tracking'], ['chronyc', 'waitsync', '1', '0.005'],
                ['pidstat', '-V'], ['sar', '-V'], ['vmstat', '-V']]
    rows = [command(c) for c in commands]
    if any(r['exitCode'] != 0 for r in rows):
        raise RuntimeError('系统工具或校时未通过：' + json.dumps(rows))
    return rows


def stop_all(processes, grace):
    def alive(p):
        p.poll()
        try: os.killpg(p.pid, 0); return True
        except ProcessLookupError: return False
    forced = []
    for p in processes:
        try: os.killpg(p.pid, signal.SIGTERM)
        except ProcessLookupError: pass
    end = time.monotonic() + grace
    while any(alive(p) for p in processes) and time.monotonic() < end:
        time.sleep(.05)
    for p in processes:
        if alive(p):
            forced.append(p.pid)
            try: os.killpg(p.pid, signal.SIGKILL)
            except ProcessLookupError: pass
        p.wait()
    return forced


def registry_ready(spec):
    if spec['role'] == 'deps':
        for port in (6379, 27017, 2379, 4222):
            with socket.create_connection((spec['dependencyIP'], port), timeout=1): pass
        r = command(['docker','compose','-f','compose.json','exec','-T','mongo','mongosh','--quiet',spec['database'],'--eval',
                     'db.users.createIndex({accountId:1},{unique:true}); db.users.createIndex({platform:1,platformUId:1},{unique:true,name:"platform_user"}); db.roles.createIndex({roleId:1},{unique:true});'])
        return r['exitCode'] == 0
    prefix = (spec['discovery'] + '/instances/').encode()
    body = {k: base64.b64encode(v).decode() for k, v in [('key', prefix), ('range_end', prefix[:-1] + bytes([prefix[-1] + 1]))]}
    req = urllib.request.Request('http://' + spec['etcd'] + '/v3/kv/range', json.dumps(body).encode(), headers={'Content-Type': 'application/json'})
    with urllib.request.urlopen(req, timeout=2) as r:
        records = [json.loads(base64.b64decode(k['value'])) for k in json.load(r).get('kvs', [])]
    return all(any(r['endpoint'] == endpoint and r['status'] == 'running' for r in records) for endpoint in spec['endpoints'])


def wait_command_dependencies(spec, item, processes, deadline, stopped):
    endpoints=item.get('waitEndpoints', [])
    if not endpoints: return
    probe=dict(spec, endpoints=endpoints)
    while time.monotonic()<deadline:
        if stopped() or any(p.poll() is not None for p in processes):
            raise RuntimeError('等待Login前置Gate时进程已停止')
        try:
            if registry_ready(probe): return
        except (OSError, ValueError): pass
        time.sleep(.1)
    raise TimeoutError('Login前置Gate发现超时')


def supervise(root, spec, collect=True):
    result = {'status': 'failed', 'processes': [], 'problems': [], 'forcedPIDs': []}
    processes, samplers, logs = [], [], []
    stop = False
    previous = signal.getsignal(signal.SIGTERM)
    def interrupted(*_):
        nonlocal stop
        stop = True
    signal.signal(signal.SIGTERM, interrupted)
    # 只映射一次单调期限，SSH 消失后仍按本地期限回收。
    remaining = datetime.fromisoformat(spec['deadline']).timestamp() - time.time()
    end = time.monotonic() + max(0, remaining)
    def spawn(argv, env, filename):
        f = (root / filename).open('w'); logs.append(f)
        return subprocess.Popen(argv, cwd=root, env=dict(os.environ, **env), stdout=f, stderr=subprocess.STDOUT, start_new_session=True)
    try:
        if remaining <= 0: raise TimeoutError('监管启动已超期')
        files=json.loads((root / 'package.json').read_text())['files']
        verify(root, files)
        if collect: verify_build(files, json.loads((root/'run.json').read_text())['Build'])
        verify(root, spec.get('configFiles', {}))
        result['configFiles'] = spec.get('configFiles', {})
        result['openFileLimit'] = resource.getrlimit(resource.RLIMIT_NOFILE)
        if collect:
            result['cpuQuota'] = Path('/sys/fs/cgroup/cpu.max').read_text() if Path('/sys/fs/cgroup/cpu.max').exists() else 'unavailable'
            result['allowedCPUs'] = sorted(os.sched_getaffinity(0))
        if collect: result['preflight'] = preflight()
        for item in spec['commands']:
            wait_command_dependencies(spec,item,processes,end,lambda:stop or (root/'stop').exists())
            p = spawn(item['argv'], item.get('env', {}), item['id'] + '.log')
            processes.append(p)
            result['processes'].append({'id': item['id'], 'pid': p.pid, 'argv': item['argv'], 'env': item.get('env', {})})
        if collect:
            samplers.append(spawn(['pidstat', '-h', '-u', '-r', '-w', '-p', ','.join(str(p.pid) for p in processes), '1'], {}, 'pidstat.log'))
            samplers.append(spawn(['sar', '-n', 'DEV', '1'], {}, 'sar.log'))
            samplers.append(spawn(['vmstat', '1'], {}, 'vmstat.log'))
        if collect and spec['role']=='deps':
            samplers.append(spawn(['docker','stats','--format','{{json .}}'], {}, 'docker-stats.log'))
        if collect:
            for row in result['processes']:
                row['executable'] = os.readlink('/proc/' + str(row['pid']) + '/exe')
        write(root / 'started.json', result)
        ready = False
        next_metrics = 0
        captured = None
        while True:
            if stop or (root / 'stop').exists(): break
            if time.monotonic() >= end: raise TimeoutError('本机监管总期限到达')
            codes = [p.poll() for p in processes]
            if spec['role'] == 'bot':
                if any(c not in (None,0) for c in codes): raise RuntimeError('客户端非零退出')
                if all(c is not None for c in codes): break
            elif any(c is not None for c in codes): raise RuntimeError('子进程提前退出')
            if collect and any(p.poll() is not None for p in samplers): raise RuntimeError('系统取证进程提前退出')
            if not ready and spec['role'] != 'bot':
                try:
                    if registry_ready(spec):
                        write(root / 'service-ready.json', {'ready': True}); ready = True
                except (OSError, ValueError, subprocess.TimeoutExpired): pass
            request=root/'capture.json'
            if collect and spec['role']=='gate' and request.exists():
                phase=json.loads(request.read_text())['phase']
                if phase != captured:
                    snapshot={'phase':phase,'at':datetime.now(timezone.utc).isoformat()}
                    try:
                        with urllib.request.urlopen(spec['metrics'][0],timeout=2) as r: snapshot['text']=r.read().decode()
                    except Exception as e: snapshot['error']=str(e)
                    write(root/(phase+'.metrics.json'),snapshot)
                    captured=phase
            if collect and time.monotonic() >= next_metrics:
                for index, url in enumerate(spec.get('metrics', [])):
                    try:
                        with urllib.request.urlopen(url, timeout=1) as r:
                            with (root / f'metrics-{index}.log').open('a') as f:
                                f.write('# ' + datetime.now(timezone.utc).isoformat() + '\n' + r.read().decode() + '\n')
                    except OSError as e:
                        result['lastMetricsError'] = str(e)
                next_metrics = time.monotonic() + 5
            time.sleep(.1)
        if stop or (root / 'stop').exists():
            result['stopRequested'] = True
        else:
            result['status'] = 'passed'
    except BaseException as e:
        result['problems'].append(str(e))
    finally:
        result['forcedPIDs'] = stop_all(processes, spec.get('graceSeconds', 45))
        stop_all(samplers, 2)
        if spec['role']=='deps':
            try:
                result['dependencyCleanup']=command(['docker','compose','-f','compose.json','down','--timeout','10'])
                if result['dependencyCleanup']['exitCode']!=0: result['problems'].append('依赖回收失败')
            except Exception as e: result['problems'].append(str(e))
        for row, p in zip(result['processes'], processes): row['exitCode'] = p.returncode
        # Compose 收到受控停止可返回 130；保留原退出码，业务进程仍要求 0。
        stopped_codes = (0, 130) if spec['role'] == 'deps' else (0,)
        if result.get('stopRequested') and spec['role'] != 'bot' and not result['problems'] and not result['forcedPIDs'] and all(p.returncode in stopped_codes for p in processes):
            result['status'] = 'passed'
        if collect:
            try:
                result['clockEnd'] = command(['chronyc', 'tracking'])
                result['clockCheckEnd'] = command(['chronyc', 'waitsync', '1', '0.005'])
                if result['clockCheckEnd']['exitCode'] != 0: result['problems'].append('结束校时失败')
            except Exception as e: result['problems'].append(str(e))
        if result['problems'] or result['forcedPIDs']: result['status'] = 'failed'
        for f in logs: f.close()
        signal.signal(signal.SIGTERM, previous)
        write(root / 'host-result.json', result)
    return result


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--spec', required=True, type=Path)
    args = parser.parse_args()
    root = args.spec.resolve().parent
    result = supervise(root, json.loads(args.spec.read_text()))
    raise SystemExit(0 if result['status'] == 'passed' else 1)
