#!/usr/bin/env python3
"""按清单在本机启动独立分片；复用文件屏障，不启动游戏服务。"""
import argparse
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import signal
import subprocess
import time


def atomic_json(path, value):
    temp = path.with_suffix(path.suffix + '.tmp')
    temp.write_text(json.dumps(value, ensure_ascii=False) + '\n')
    os.replace(temp, path)


def sha256(path):
    h = hashlib.sha256()
    with open(path, 'rb') as f:
        for data in iter(lambda: f.read(1 << 20), b''):
            h.update(data)
    return h.hexdigest()


def stop_all(processes):
    # 并行发终止信号，统一等待期限，避免每个进程依次耗尽超时。
    for p in processes:
        if p.poll() is None:
            p.terminate()
    deadline = time.monotonic() + 5
    while any(p.poll() is None for p in processes) and time.monotonic() < deadline:
        time.sleep(.02)
    forced = []
    for p in processes:
        if p.poll() is None:
            forced.append(p.pid)
            p.kill()
    for p in processes:
        p.wait()
    return forced


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--manifest', required=True, type=Path)
    parser.add_argument('--client', required=True, type=Path)
    parser.add_argument('--server-package', required=True, type=Path)
    parser.add_argument('--output', required=True, type=Path)
    args = parser.parse_args()
    manifest = json.loads(args.manifest.read_text())
    args.output.mkdir(parents=True, exist_ok=False)
    evidence = {'status': 'failed', 'clockScope': 'same-host', 'processes': [], 'problems': []}
    processes, logs, paths = [], [], []
    release_path = args.output / 'release.json'
    start = datetime.fromisoformat(manifest['Start'].replace('Z', '+00:00')).timestamp()
    # 固定本机单调等待基准；计量时长不使用后续变化的墙钟。
    start_mono = time.monotonic() + start - time.time()
    end_deadline = start_mono + manifest['Seconds'] + manifest['CleanupMS'] / 1000 + manifest['TimeoutMS'] / 1000 + 5
    previous = signal.getsignal(signal.SIGTERM)
    def interrupted(*_):
        raise InterruptedError('编排被终止')
    signal.signal(signal.SIGTERM, interrupted)
    try:
        if sha256(args.client) != manifest['Build']['ClientSHA256'] or sha256(args.server_package) != manifest['Build']['ServerSHA256']:
            raise RuntimeError('实际包摘要与清单不符')
        for i, shard in enumerate(manifest['Shards']):
            ready = args.output / f'{i}.ready.json'
            result = args.output / f'{i}.result.json'
            log = (args.output / f'{i}.log').open('w')
            logs.append(log)
            p = subprocess.Popen([str(args.client.resolve()), 'run', '--manifest', str(args.manifest.resolve()), '--shard', shard['ID'], '--ready-file', str(ready.resolve()), '--release-file', str(release_path.resolve()), '--result-file', str(result.resolve())], stdout=log, stderr=subprocess.STDOUT)
            processes.append(p)
            paths.append((ready, result))
            evidence['processes'].append({'shardID': shard['ID'], 'pid': p.pid})
        while not all(ready.exists() for ready, _ in paths):
            if any(p.poll() is not None for p in processes):
                raise RuntimeError('全部就绪前有分片退出')
            if time.monotonic() >= start_mono:
                raise TimeoutError('统一窗口前未全部就绪')
            time.sleep(.02)
        records = [json.loads(p.read_text()) for p, _ in paths]
        digest = records[0]['ManifestSHA256']
        for record, shard in zip(records, manifest['Shards']):
            if record['RunID'] != manifest['RunID'] or record['ManifestSHA256'] != digest or record['ShardID'] != shard['ID'] or record['Sessions'] != shard['Count']:
                raise RuntimeError('就绪身份与计划不符')
        if time.monotonic() >= start_mono:
            raise TimeoutError('不能迟到放行或顺延窗口')
        atomic_json(release_path, {'RunID': manifest['RunID'], 'ManifestSHA256': digest})
        evidence['releasedAt'] = datetime.now(timezone.utc).isoformat()
        while any(p.poll() is None for p in processes):
            if time.monotonic() >= end_deadline:
                raise TimeoutError('统计收尾和资源回收超过编排期限')
            if any(p.poll() not in (None, 0) for p in processes):
                raise RuntimeError('分片失败，停止其他分片且保留完整分母')
            time.sleep(.02)
    except BaseException as error:
        evidence['problems'].append(str(error))
    finally:
        signal.signal(signal.SIGTERM, previous)
        evidence['forcedPIDs'] = stop_all(processes)
        for log in logs:
            log.close()
        for record, p in zip(evidence['processes'], processes):
            record['exitCode'] = p.returncode
    # 保存原始结果；副本补入编排观察的实际退出码，不能把进程自报 0 当作实际退出。
    files = []
    for i, ((_, path), p) in enumerate(zip(paths, processes)):
        if path.exists():
            try:
                value = json.loads(path.read_text())
                value['ExitCode'] = p.returncode
                observed = args.output / f'{i}.observed.json'
                atomic_json(observed, value)
                files.append(str(observed))
            except (ValueError, OSError) as error:
                evidence['problems'].append(str(error))
    try:
        result = subprocess.run([str(args.client.resolve()), 'summarize', '--manifest', str(args.manifest.resolve()), *files], capture_output=True, text=True, timeout=15)
        (args.output / 'summary.json').write_text(result.stdout)
        (args.output / 'summary.stderr').write_text(result.stderr)
        evidence['summaryExitCode'] = result.returncode
        if result.returncode == 0 and not evidence['problems'] and not evidence['forcedPIDs']:
            evidence['status'] = 'passed'
    except (OSError, subprocess.TimeoutExpired) as error:
        evidence['problems'].append('汇总失败：' + str(error))
    atomic_json(args.output / 'evidence.json', evidence)
    print(json.dumps(evidence, ensure_ascii=False))
    return 0 if evidence['status'] == 'passed' else 1


if __name__ == '__main__':
    raise SystemExit(main())
