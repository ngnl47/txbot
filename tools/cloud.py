#!/usr/bin/env python3
"""一次性跨机编排。prepare 只生成部署目录；run 才通过严格 SSH 执行。"""
import argparse
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
import hashlib
import json
import math
from pathlib import Path
import shlex
import shutil
import subprocess
import tarfile
import time
import re


ROOT = Path(__file__).resolve().parents[1]


def write(path, value):
    path.write_text(json.dumps(value, ensure_ascii=False, indent=2) + '\n')


def validate(inventory, shards):
    hosts = inventory['hosts']
    roles = [h['role'] for h in hosts]
    if any(roles.count(r) != 1 for r in ('game', 'deps')) or not roles.count('bot') or not roles.count('gate'):
        raise ValueError('需要至少一个 Gate、一个 Game、一个依赖宿主及至少一个 bot 宿主')
    login_host(inventory)
    ids = [h['id'] for h in hosts]
    if len(set(ids)) != len(ids): raise ValueError('重复宿主 ID')
    for h in hosts:
        if not re.fullmatch(r'[a-zA-Z0-9_-]+', h['id']) or h['ssh'].startswith('-') or h['role'] not in ('bot', 'gate', 'game', 'deps'):
            raise ValueError('无效宿主声明')
        if h['role'] != 'deps' and h.get('procs', 0) <= 0: raise ValueError('必须显式指定 P')
    assigned = [s for h in hosts for s in h.get('shards', [])]
    if any(not re.fullmatch(r'[a-zA-Z0-9_-]+', s) for s in assigned): raise ValueError('分片 ID 必须可安全用于文件名')
    if sorted(assigned) != sorted(s['ID'] for s in shards) or len(set(assigned)) != len(assigned):
        raise ValueError('分片必须完整且只属于一个宿主')
    if any(h.get('shards') and h['role'] != 'bot' for h in hosts): raise ValueError('业务宿主不能启动发生器')


def login_host(inventory):
    gates=[h for h in inventory['hosts'] if h['role']=='gate']
    selected=inventory.get('loginHost')
    if selected is None and len(gates)==1: return gates[0]
    for gate in gates:
        if gate['id']==selected: return gate
    raise ValueError('多Gate必须用loginHost指定唯一Login所在的Gate宿主')


def ssh(inventory, host, argv, check=True):
    try:
        return subprocess.run(['ssh', '-i', inventory['identityFile'], '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes', '-o', 'ConnectTimeout=10', host['ssh'], shlex.join(argv)], capture_output=True, text=True, timeout=25, check=check)
    except subprocess.CalledProcessError as e:
        # 保留传输层诊断，不重试可能已执行的远端控制操作。
        raise RuntimeError(f"SSH {host['id']} ({host['ssh']}) exit={e.returncode}: {(e.stderr or '').strip()}") from e


def copy(inventory, host, local, remote, download=False):
    source, target = str(local), host['ssh'] + ':' + remote
    if download: source, target = target, source
    subprocess.run(['scp', '-i', inventory['identityFile'], '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes', '-o', 'ConnectTimeout=10', source, target], check=True, timeout=300)


def control(inventory, host, path, value, result=None):
    # 小控制文件不走允许等待300秒的SCP；原子发布及取证在同一次25秒SSH内完成。
    script = '''import json,sys,time
from pathlib import Path
p=Path(sys.argv[1]); tmp=p.with_suffix('.tmp')
tmp.write_text(sys.argv[2]); tmp.replace(p)
if sys.argv[3]:
    result=Path(sys.argv[3]); end=time.monotonic()+8
    while not result.exists():
        if time.monotonic()>=end: raise TimeoutError('取证文件超时')
        time.sleep(.05)
    print(result.read_text())
'''
    event={'host':host['id'],'file':str(path),'start':datetime.now(timezone.utc).isoformat()}
    started=time.monotonic()
    try:
        response=ssh(inventory,host,['python3','-c',script,str(path),json.dumps(value,ensure_ascii=False),str(result) if result else ''])
        row=json.loads(response.stdout) if result else None
        event['status']='passed'
        return row
    except Exception as e:
        event.update(status='failed',error=str(e)); raise
    finally:
        event['seconds']=time.monotonic()-started
        if inventory.get('_controlLog'):
            with Path(inventory['_controlLog']).open('a') as f: f.write(json.dumps(event,ensure_ascii=False)+'\n')


def upload_package(inventory, host, archive, target):
    # 内网预分发只作为缓存；摘要不一致时仍走原上传和后续核验。
    digest = hashlib.sha256(archive.read_bytes()).hexdigest()
    cache = '/tmp/txbench-cache/' + digest + '.tar.gz'
    existing = ssh(inventory, host, ['sha256sum', cache], check=False)
    if existing.returncode == 0 and existing.stdout.split()[0] == digest:
        ssh(inventory, host, ['cp', cache, target])
    else:
        copy(inventory, host, archive, target)


def prepare(inventory, bundle, output, sessions, seconds, preparation, down_rate=50):
    if down_rate not in (20,50): raise ValueError("down_rate必须是20或50")
    if sessions <= 0 or seconds <= 0 or preparation < 30: raise ValueError('无效窗口或准备期限')
    package = json.loads((bundle / 'package.json').read_text())
    if package['platform'] != 'linux/amd64': raise ValueError('需要 Linux amd64 包')
    for name, digest in package['files'].items():
        if hashlib.sha256((bundle / name).read_bytes()).hexdigest() != digest: raise ValueError('本地包摘要不符：' + name)
    names = [s for h in inventory['hosts'] for s in h.get('shards', [])]
    if not names or sessions < len(names): raise ValueError('会话数少于分片数')
    shards, first = [], 0
    for i, name in enumerate(names):
        count = sessions // len(names) + int(i < sessions % len(names))
        shards.append({'ID': name, 'First': first, 'Count': count}); first += count
    validate(inventory, shards)
    output.mkdir(parents=True, exist_ok=False)
    hosts = {h['role']: h for h in inventory['hosts'] if h['role'] != 'bot'}
    login=login_host(inventory)
    gate, game, deps = login['privateIP'], hosts['game']['privateIP'], hosts['deps']['privateIP']
    gate_endpoints=[h['privateIP']+':9200' for h in inventory['hosts'] if h['role']=='gate']
    if sessions % len(gate_endpoints): raise ValueError('会话数必须能均分到Gate')
    run_id = 'txbench-' + datetime.now(timezone.utc).strftime('%Y%m%dT%H%M%S')
    # Start 在 run 上传完成后冻结；prepare 的清单不能直接执行。
    manifest = {'Version': 1, 'RunID': run_id, 'AccountPrefix': 'debug:' + run_id, 'LoginURL': 'http://' + gate + ':9102', 'ServerID': 1001, 'Sessions': sessions, 'Seconds': seconds, 'UpRate': 20, 'DownRate': down_rate, 'MaxPending': 8, 'TimeoutMS': 10000, 'CleanupMS': 10000, 'BufferBytes': 1048576, 'Build': {'ClientSHA256': package['files']['txbench'], 'ServerSHA256': package['files']['server'], 'Scenario': 'txbench-pong-v1' if down_rate==20 else 'txbench-alternate-v1'}, 'Shards': shards}
    write(output / 'manifest-template.json', manifest)
    write(output / 'inventory.json', inventory)
    write(output / 'deployment.json', {'preparationSeconds': preparation, 'rampInterval': '25ms', 'runID': run_id})
    archive = output / 'package.tar.gz'
    with tarfile.open(archive, 'w:gz') as tar:
        for p in bundle.iterdir(): tar.add(p, arcname=p.name)
    for host in inventory['hosts']:
        d = output / host['id']; d.mkdir()
        assets = d / 'run-assets' / 'debug'; shutil.copytree(bundle / 'assets/debug', assets)
        replacements = {
            'app.yml': {'127.0.0.1:2379': deps + ':2379', '/txgame/debug/discovery': '/' + run_id + '/discovery', '127.0.0.1:9102': gate + ':9102', '127.0.0.1:9000': host['privateIP'] + ':9000', 'ip: {rate: 10, burst: 20}': 'ip: {rate: 2000, burst: 2000}', 'level: debug': 'level: info'},
            'redis-alias.yml': {'127.0.0.1:6379': deps + ':6379'},
            'mongodb-alias.yml': {'127.0.0.1:27017/txgame': deps + ':27017/' + run_id.replace('-', '_')},
        }
        for name, pairs in replacements.items():
            p = assets / name; text = p.read_text()
            for a, b in pairs.items():
                if a not in text: raise ValueError('模板不匹配：' + a)
                text = text.replace(a, b)
            p.write_text(text)
        remote = '/tmp/' + run_id + '/' + host['id']
        commands, endpoints, metrics = [], [], []
        common = {'TXBENCH_PING_EXTRA_DOWN_COUNT': '' if down_rate==20 else 'alternate', 'GOMAXPROCS': str(host.get('procs', 1))}
        services={'gate':['gate'], 'game':['game']}.get(host['role'], [])
        if host['id']==login['id']: services=services+['login']
        for service in services:
            port = 9201 if service == 'login' else 9200
            endpoint = host['privateIP'] + ':' + str(port)
            env = dict(common, TXGAME_RPC_LISTEN=endpoint, TXGAME_INSTANCE_ENDPOINT=endpoint, TX_METRICS_LISTEN='127.0.0.1:' + str(port + 100))
            if service == 'login': env['GOMAXPROCS'] = '1'
            commands.append({'id': service, 'argv': ['./server', '--services', service, '--env', 'debug', '--assets-root', 'run-assets'], 'env': env, **({'waitEndpoints':gate_endpoints} if service=='login' else {})})
            endpoints.append(endpoint); metrics.append('http://127.0.0.1:' + str(port + 100) + '/metrics')
        for shard in host.get('shards', []):
            commands.append({'id': shard, 'argv': ['./txbench', 'run', '--manifest', 'run.json', '--shard', shard, '--ready-file', shard + '.ready.json', '--release-file', 'release.json', '--result-file', shard + '.result.json', '--ramp-interval', '25ms', '--evidence-barrier'], 'env': common})
        if host['role'] == 'deps':
            # 隔离宿主专用于本轮依赖；只绑定内网，无持久卷，不清理既有资源。
            project = run_id.lower()
            compose = {'name': project, 'services': {}}
            for name, image, port, cmd in [('redis', 'redis:8.8', 6379, ['redis-server', '--save', '', '--appendonly', 'no']), ('mongo', 'mongo:8.0', 27017, []), ('etcd', 'quay.io/coreos/etcd:v3.5.15', 2379, ['/usr/local/bin/etcd', '--listen-client-urls=http://0.0.0.0:2379', '--advertise-client-urls=http://' + deps + ':2379']), ('nats', 'nats:2.14.6-alpine', 4222, [])]:
                compose['services'][name] = {'image': image, 'ports': [deps + ':' + str(port) + ':' + str(port)]}
                if cmd: compose['services'][name]['command'] = cmd
            write(d / 'compose.json', compose)
            commands.append({'id': 'dependencies', 'argv': ['docker', 'compose', '-f', 'compose.json', 'up', '--pull', 'never', '--abort-on-container-exit'], 'env': {}})
        spec = {'role': host['role'], 'commands': commands, 'endpoints': endpoints, 'metrics': metrics, 'etcd': deps + ':2379', 'discovery': '/' + run_id + '/discovery', 'dependencyIP': deps, 'database': run_id.replace('-', '_'), 'graceSeconds': 45, 'remoteDirectory': remote}
        spec['configFiles']={str(f.relative_to(d)):hashlib.sha256(f.read_bytes()).hexdigest() for f in (d/'run-assets').rglob('*') if f.is_file()}
        if (d/'compose.json').exists(): spec['configFiles']['compose.json']=hashlib.sha256((d/'compose.json').read_bytes()).hexdigest()
        write(d / 'spec-template.json', spec)
        with tarfile.open(d / 'config.tar.gz', 'w:gz') as tar:
            tar.add(d / 'run-assets', arcname='run-assets')
            if (d / 'compose.json').exists(): tar.add(d / 'compose.json', arcname='compose.json')
    return manifest


def read_remote(inv, host, path):
    r = ssh(inv, host, ['cat', path], check=False)
    return json.loads(r.stdout) if r.returncode == 0 else None


def wait_files(group, filename, deadline, read):
    while time.monotonic() < deadline:
        values = [read(h, filename) for h in group]
        if all(v is not None for v in values): return values
        for h,value in zip(group,values):
            if value is not None or filename=='host-result.json': continue
            done = read(h, 'host-result.json')
            if done is not None: raise RuntimeError('宿主提前结束：' + h['id'] + ' ' + json.dumps(done))
        time.sleep(1)
    raise TimeoutError('等待 ' + filename + ' 超时')

# 只读取正式 SID 邮箱真实调用指标，不使用已退役 RPC/Agent 队列的恒零计数。
MAILBOX_KEYS = ('tx_msgq_sessions', 'tx_msgq_backlog_messages', 'tx_msgq_backlog_bytes',
                'tx_msgq_downlink_published_total{kind="session"}',
                'tx_msgq_downlink_publish_errors_total{kind="session"}',
                'tx_msgq_replay_reclaimed_sessions_total')

def mailbox_metrics(text):
    values = {}
    for line in text.splitlines():
        if not line or line.startswith('#'): continue
        fields = line.split()
        if fields[0] in MAILBOX_KEYS:
            value = float(fields[1])
            if fields[0] in values or not math.isfinite(value) or value < 0 or not value.is_integer():
                raise ValueError('非法邮箱指标：' + fields[0])
            values[fields[0]] = int(value)
    if set(values) != set(MAILBOX_KEYS): raise ValueError('邮箱指标缺失，不能视为零')
    return values


def check_server_evidence(before, after, sessions, expected):
    if before[MAILBOX_KEYS[0]] != sessions or after[MAILBOX_KEYS[0]] != sessions:
        raise ValueError('活动 SID 数不符，不能以会话清理代替 Ack 裁剪')
    if after[MAILBOX_KEYS[1]] or after[MAILBOX_KEYS[2]]: raise ValueError('最后 Ack 尚未裁剪归零')
    if any(before[k] or after[k] for k in MAILBOX_KEYS[4:]): raise ValueError('邮箱发布失败或水位回收')
    if after[MAILBOX_KEYS[3]] - before[MAILBOX_KEYS[3]] != expected:
        raise ValueError('邮箱接纳量与已发请求预期下行不闭合')


def gate_totals(gates, rows, sessions):
    if set(rows)!={h['id'] for h in gates}: raise ValueError('Gate取证缺失')
    if sessions % len(gates): raise ValueError('会话数不能均分Gate')
    for row in rows.values():
        if set(row)!=set(MAILBOX_KEYS): raise ValueError('Gate指标缺失')
        if row[MAILBOX_KEYS[0]]!=sessions//len(gates): raise ValueError('Gate活动SID未均分')
    return {k:sum(row[k] for row in rows.values()) for k in MAILBOX_KEYS}


def check_gate_evidence(gates, before, after, sessions, expected):
    a=gate_totals(gates,before,sessions);b=gate_totals(gates,after,sessions)
    for gid in before:
        if after[gid][MAILBOX_KEYS[3]]<before[gid][MAILBOX_KEYS[3]]: raise ValueError('Gate发布计数回退')
    check_server_evidence(a,b,sessions,expected)


def closed_counts(rows):
    if not rows: raise ValueError('缺少分片结算')
    for r in rows:
        if not r['AckSubmitted'] or r['Sent'] <= 0 or r['Completed'] != r['Sent'] or r['ExpectedDown'] != r['ReceivedDown'] or r['Invalid'] or r['Pending']:
            raise ValueError('已发请求未严格闭合，不能证明零丢失')
    return sum(r['ExpectedDown'] for r in rows)


def launch_script(directory):
    return 'cd ' + shlex.quote(directory) + ' || exit; nohup python3 cloud_worker.py --spec spec.json > supervisor.log 2>&1 < /dev/null &'


def stop_host(inv, host, directory):
    # 已退出就直接取证；未退出则在同次SSH内通知并短等，长排水仍沿用原60秒上界。
    deadline = time.monotonic() + 60
    script = """import sys,time
from pathlib import Path
root=Path(sys.argv[1]); result=root/'host-result.json'
if not result.exists(): (root/'stop').touch()
end=time.monotonic()+8
while not result.exists() and time.monotonic()<end: time.sleep(.05)
if result.exists(): print(result.read_text())
"""
    response = ssh(inv, host, ['python3', '-c', script, directory])
    if response.stdout.strip(): return json.loads(response.stdout)
    return wait_files([host], 'host-result.json', deadline,
                      lambda h, name: read_remote(inv, h, directory + '/' + name))[0]


def stop_hosts(inv, started, remote, evidence):
    # 阶段间保持依赖顺序，同阶段并行；未确认业务退出时保留存储依赖。
    business_unknown = False
    with ThreadPoolExecutor(max_workers=4) as pool:
        for role in ('bot', 'gate', 'game', 'deps'):
            group = [h for h in started if h['role'] == role and h['id'] not in evidence['hosts']]
            if role == 'deps' and business_unknown:
                for h in group: evidence['problems'].append(h['id'] + ': 业务进程退出未确认；依赖保留至自身监管期限')
                continue
            pending = [(h, pool.submit(stop_host, inv, h, remote(h))) for h in group]
            for h, future in pending:
                try:
                    result = future.result()
                    evidence['hosts'][h['id']] = result
                    if result['status'] != 'passed': evidence['problems'].append(h['id'] + ' 未正常结束')
                except Exception as e:
                    if role in ('gate', 'game'): business_unknown = True
                    evidence['problems'].append(h['id'] + ': ' + str(e))


def run(output):
    inv = json.loads((output / 'inventory.json').read_text())
    inv['_controlLog'] = str(output / 'control-events.jsonl')
    deployment = json.loads((output / 'deployment.json').read_text())
    manifest = json.loads((output / 'manifest-template.json').read_text())
    validate(inv, manifest['Shards'])
    hosts = inv['hosts']
    specs = {h['id']: json.loads((output / h['id'] / 'spec-template.json').read_text()) for h in hosts}
    evidence = {'status': 'failed', 'problems': [], 'hosts': {}, 'serverEvidence': {'status': 'unverified'}}
    started = []
    def remote(h): return specs[h['id']]['remoteDirectory']
    def upload(h):
        r = remote(h)
        ssh(inv, h, ['mkdir', '-p', str(Path(r).parent)])
        ssh(inv, h, ['mkdir', r])
        upload_package(inv, h, output / 'package.tar.gz', r + '/package.tar.gz')
        digest = hashlib.sha256((output / 'package.tar.gz').read_bytes()).hexdigest()
        actual = ssh(inv, h, ['sha256sum', r + '/package.tar.gz']).stdout.split()[0]
        if actual != digest: raise ValueError('上传摘要错误：' + h['id'])
        ssh(inv, h, ['tar', '-xzf', r + '/package.tar.gz', '-C', r])
        copy(inv, h, output / h['id'] / 'config.tar.gz', r + '/config.tar.gz')
        ssh(inv, h, ['tar', '-xzf', r + '/config.tar.gz', '-C', r])
    def launch(h):
        r = remote(h)
        copy(inv, h, output / h['id'] / 'spec.json', r + '/spec.json')
        copy(inv, h, output / 'run.json', r + '/run.json')
        started.append(h)
        # 输入和输出均脱离 SSH；监管进程自行执行总期限。
        script = launch_script(r)
        ssh(inv, h, ['sh', '-c', script])
    def wait(group, filename, deadline):
        return wait_files(group, filename, deadline, lambda h,f: read_remote(inv,h,remote(h)+'/'+f))
    def capture(gate, phase):
        request=output/'capture.json'
        write(request, {'phase':phase})
        row=control(inv,gate,remote(gate)+'/capture.json',{'phase':phase},remote(gate)+'/'+phase+'.metrics.json')
        if row.get('error'): raise ValueError(row['error'])
        return mailbox_metrics(row['text'])
    try:
        with ThreadPoolExecutor(max_workers=4) as pool: list(pool.map(upload, hosts))
        # 所有包上传后才冻结开始时间，部署准备与登录共用明确总预算。
        manifest['Start'] = (datetime.now(timezone.utc) + timedelta(seconds=deployment['preparationSeconds'])).isoformat()
        write(output / 'run.json', manifest)
        start = datetime.fromisoformat(manifest['Start']).timestamp()
        start_mono = time.monotonic() + start - time.time()
        for h in hosts:
            spec = specs[h['id']]
            spec['deadline'] = datetime.fromtimestamp(start + manifest['Seconds'] + (600 if h['role']=='deps' else 90), timezone.utc).isoformat()
            write(output / h['id'] / 'spec.json', spec)
        for role in ('deps', 'game', 'gate'):
            group = [h for h in hosts if h['role'] == role]
            for h in group: launch(h)
            wait(group, 'service-ready.json', start_mono)
        bots = [h for h in hosts if h['role'] == 'bot']
        for h in bots: launch(h)
        digest = None
        for h in bots:
            for sid in h['shards']:
                row = wait([h], sid + '.ready.json', start_mono)[0]
                shard = next(s for s in manifest['Shards'] if s['ID'] == sid)
                if row['RunID'] != manifest['RunID'] or row['ShardID'] != sid or row['Sessions'] != shard['Count']: raise ValueError('Ready 身份错误')
                if digest is not None and row['ManifestSHA256'] != digest: raise ValueError('分片清单不一致')
                digest = row['ManifestSHA256']
        gates=[h for h in hosts if h['role']=='gate']
        baseline={h['id']:capture(h,'baseline') for h in gates}
        evidence['gateMailboxBaseline']=baseline
        evidence['mailboxBaseline']=gate_totals(gates,baseline,manifest['Sessions'])
        write(output / 'release.json', {'RunID': manifest['RunID'], 'ManifestSHA256': digest})
        for h in bots:
            if time.monotonic() >= start_mono: raise TimeoutError('放行迟到')
            control(inv,h,remote(h)+'/release.json',{'RunID':manifest['RunID'],'ManifestSHA256':digest})
        settled=[]
        for h in bots:
            for sid in h['shards']:
                row=wait([h],sid+'.result.json.settled.json',start_mono+manifest['Seconds']+20)[0]
                if (row['RunID'],row['ManifestSHA256'],row['ShardID'])!=(manifest['RunID'],digest,sid):
                    raise ValueError('结算证据身份不符')
                settled.append(row)
        expected=closed_counts(settled)
        # 客户端仍保持连接，等待最后 Ack；每次保留独立原始采样。
        ack_deadline=time.monotonic()+15
        index=0
        while True:
            final={h['id']:capture(h,'final-'+str(index)) for h in gates};index+=1
            evidence['gateMailboxFinal']=final
            totals=gate_totals(gates,final,manifest['Sessions'])
            evidence['mailboxFinal']=totals
            if totals[MAILBOX_KEYS[1]]==0 and totals[MAILBOX_KEYS[2]]==0: break
            if time.monotonic()>=ack_deadline: raise TimeoutError('最后 Ack 取证超时')
            time.sleep(.2)
        check_gate_evidence(gates,baseline,final,manifest['Sessions'],expected)
        path='Ping→Pong' if manifest['DownRate']==20 else 'Ping/Notify→Pong'
        evidence['serverEvidence']={'status':'passed','scope':path+' 已发请求严格闭合及 SID 邮箱裁剪；非逐队列计数','settled':settled}
        for h in bots:
            for sid in h['shards']:
                control(inv,h,remote(h)+'/'+sid+'.result.json.close.json',{'RunID':manifest['RunID'],'ManifestSHA256':digest})
        results = wait(bots, 'host-result.json', start_mono + manifest['Seconds'] + 70)
        evidence['hosts'].update((h['id'], r) for h, r in zip(bots, results))
        if any(r['status'] != 'passed' for r in results): raise RuntimeError('发生器失败')
        evidence['status'] = 'passed'
    except BaseException as e:
        evidence['problems'].append(str(e))
    finally:
        stop_hosts(inv, started, remote, evidence)
        for h in started:
            try:
                r = remote(h)
                # 不回传程序、依赖数据或资产；只收集本轮证据。
                script = 'cd ' + shlex.quote(r) + ' && tar -czf evidence.tar.gz --exclude=package.json --exclude=compose.json *.json *.log'
                ssh(inv, h, ['sh', '-c', script])
                copy(inv, h, output / h['id'] / 'evidence.tar.gz', r + '/evidence.tar.gz', download=True)
                with tarfile.open(output / h['id'] / 'evidence.tar.gz') as tar: tar.extractall(output / h['id'] / 'evidence', filter='data')
            except Exception as e: evidence['problems'].append('收集 ' + h['id'] + ': ' + str(e))
        try:
            bot = next(h for h in started if h['role']=='bot')
            files=[]
            for h in [x for x in started if x['role']=='bot']:
                observed={p['id']:p['exitCode'] for p in evidence['hosts'].get(h['id'],{}).get('processes',[])}
                for sid in h['shards']:
                    source=output/h['id']/'evidence'/(sid+'.result.json')
                    if source.exists():
                        value=json.loads(source.read_text()); value['ExitCode']=observed.get(sid)
                        path=output/(sid+'.observed.json'); write(path,value)
                        target=remote(bot)+'/'+sid+'.observed.json'
                        copy(inv,bot,path,target); files.append(target)
            result=ssh(inv,bot,[remote(bot)+'/txbench','summarize','--manifest',remote(bot)+'/run.json',*files],check=False)
            (output/'summary.json').write_text(result.stdout)
            (output/'summary.stderr').write_text(result.stderr)
            if result.returncode!=0: evidence['problems'].append('分片汇总未通过')
        except Exception as e: evidence['problems'].append('汇总失败：'+str(e))
        if evidence['problems']: evidence['status'] = 'failed'
        write(output / 'cloud-result.json', evidence)
    return evidence


if __name__ == '__main__':
    p = argparse.ArgumentParser(description=__doc__)
    sub = p.add_subparsers(dest='action', required=True)
    a = sub.add_parser('prepare'); a.add_argument('--inventory', type=Path, required=True); a.add_argument('--bundle', type=Path, required=True); a.add_argument('--output', type=Path, required=True); a.add_argument('--sessions', type=int, default=2000); a.add_argument('--seconds', type=int, default=180); a.add_argument('--prepare-seconds', type=int, default=180); a.add_argument('--down-rate', type=int, choices=(20,50), default=50)
    a = sub.add_parser('run'); a.add_argument('--output', type=Path, required=True)
    args = p.parse_args()
    if args.action == 'prepare': prepare(json.loads(args.inventory.read_text()), args.bundle, args.output, args.sessions, args.seconds, args.prepare_seconds, args.down_rate)
    else:
        result = run(args.output)
        raise SystemExit(0 if result['status'] == 'passed' else 1)
