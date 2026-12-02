"""跨机工具的离线契约，不创建云资源或发业务请求。"""
import importlib.util
from pathlib import Path
import tempfile
import unittest


def load(name):
    spec = importlib.util.spec_from_file_location(name, Path(__file__).parents[1] / 'tools' / (name + '.py'))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class CloudTest(unittest.TestCase):
    def test_inventory_requires_exact_shard_coverage(self):
        c = load('cloud')
        inventory = {'hosts': [{'id': 'bot', 'ssh': 'u@h', 'role': 'bot', 'privateIP': '10.0.0.1', 'shards': ['a'], 'procs': 4},
                              {'id': 'gate', 'ssh': 'u@g', 'role': 'gate', 'privateIP': '10.0.0.2', 'procs': 6},
                              {'id': 'game', 'ssh': 'u@n', 'role': 'game', 'privateIP': '10.0.0.3', 'procs': 6},
                              {'id': 'deps', 'ssh': 'u@d', 'role': 'deps', 'privateIP': '10.0.0.4'}]}
        c.validate(inventory, [{'ID': 'a'}])
        inventory['hosts'][0]['shards'] = ['a', 'a']
        with self.assertRaises(ValueError): c.validate(inventory, [{'ID': 'a'}])

    def test_control_preserves_ssh_error_without_retry(self):
        import json, subprocess
        from unittest.mock import patch
        c=load('cloud')
        with tempfile.TemporaryDirectory() as d:
            log=Path(d)/'control.jsonl'
            failure=subprocess.CalledProcessError(255,['ssh'],stderr='kex_exchange_identification: Connection reset by peer')
            with patch.object(c.subprocess,'run',side_effect=failure) as run:
                with self.assertRaisesRegex(RuntimeError,'Connection reset by peer'):
                    c.control({'identityFile':'key','_controlLog':str(log)}, {'id':'bot-b','ssh':'root@host'}, '/tmp/close.json', {})
            self.assertEqual(run.call_count,1)
            row=json.loads(log.read_text())
            self.assertEqual(row['status'],'failed')
            self.assertIn('255',row['error'])
            self.assertIn('Connection reset by peer',row['error'])

    def test_worker_rejects_changed_package(self):
        w = load('cloud_worker')
        with tempfile.TemporaryDirectory() as d:
            p = Path(d); (p / 'server').write_text('changed')
            with self.assertRaises(ValueError): w.verify(p, {'server': '0' * 64})



class WorkerLifecycleTest(unittest.TestCase):
    def fixture(self, directory, argv, deadline_seconds=3):
        import json
        from datetime import datetime, timedelta, timezone
        root = Path(directory)
        (root/'package.json').write_text(json.dumps({'files': {}}))
        return root, {'role':'bot', 'deadline':(datetime.now(timezone.utc)+timedelta(seconds=deadline_seconds)).isoformat(), 'commands':[{'id':'a','argv':argv,'env':{}}], 'graceSeconds':.1}

    def test_exit_and_deadline_are_observed(self):
        import sys
        w=load('cloud_worker')
        for argv, seconds, expected in [([sys.executable,'-c','pass'],3,'passed'),
                                        ([sys.executable,'-c','raise SystemExit(7)'],3,'failed'),
                                        ([sys.executable,'-c','import signal,time; signal.signal(signal.SIGTERM,signal.SIG_IGN); time.sleep(60)'],.3,'failed')]:
            with tempfile.TemporaryDirectory() as d:
                root,spec=self.fixture(d,argv,seconds)
                result=w.supervise(root,spec,collect=False)
                self.assertEqual(result['status'],expected)
                self.assertIsNotNone(result['processes'][0]['exitCode'])
                self.assertTrue((root/'host-result.json').exists())
                if seconds<1: self.assertEqual(len(result['forcedPIDs']),1)

    def test_prepare_has_separate_hosts_and_config_identity(self):
        import json,hashlib
        c=load('cloud')
        with tempfile.TemporaryDirectory() as d:
            root=Path(d); bundle=root/'bundle'; bundle.mkdir()
            assets=bundle/'assets/debug';assets.mkdir(parents=True)
            (assets/'app.yml').write_text('127.0.0.1:2379 /txgame/debug/discovery 127.0.0.1:9102 127.0.0.1:9000 ip: {rate: 10, burst: 20} level: debug')
            (assets/'redis-alias.yml').write_text('127.0.0.1:6379')
            (assets/'mongodb-alias.yml').write_text('127.0.0.1:27017/txgame')
            for n in ('txbench','server'): (bundle/n).write_text(n)
            files={str(f.relative_to(bundle)):hashlib.sha256(f.read_bytes()).hexdigest() for f in bundle.rglob('*') if f.is_file()}
            (bundle/'package.json').write_text(json.dumps({'platform':'linux/amd64','files':files}))
            hosts=[{'id':r,'role':r,'ssh':'u@'+r,'privateIP':'10.0.0.'+str(i+1),'procs':4} for i,r in enumerate(['bot','gate','game','deps'])]
            hosts[0]['shards']=['a','b']
            m=c.prepare({'hosts':hosts},bundle,root/'out',21,30,180)
            self.assertEqual([s['Count'] for s in m['Shards']],[11,10])
            spec=json.loads((root/'out/bot/spec-template.json').read_text())
            self.assertEqual([x['id'] for x in spec['commands']],['a','b'])
            self.assertTrue(all('--evidence-barrier' in x['argv'] for x in spec['commands']))
            self.assertNotIn('Start',m)
            gate=json.loads((root/'out/gate/spec-template.json').read_text())
            self.assertEqual([x['id'] for x in gate['commands']],['gate','login'])
            hosts.append(dict(hosts[1],id='gate-b',privateIP='10.0.0.5'))
            dual={'hosts':hosts,'loginHost':'gate'}
            c.prepare(dual,bundle,root/'dual',20,30,180)
            a=json.loads((root/'dual/gate/spec-template.json').read_text())
            b=json.loads((root/'dual/gate-b/spec-template.json').read_text())
            self.assertEqual([x['id'] for x in a['commands']],['gate','login'])
            self.assertEqual([x['id'] for x in b['commands']],['gate'])
            self.assertEqual(a['commands'][1]['waitEndpoints'],['10.0.0.2:9200','10.0.0.5:9200'])
            self.assertIn('10.0.0.5:9000',(root/'dual/gate-b/run-assets/debug/app.yml').read_text())
            self.assertEqual(json.loads((root/'dual/manifest-template.json').read_text())['LoginURL'],'http://10.0.0.2:9102')

            pong=c.prepare(dual,bundle,root/'pong',20,30,180,down_rate=20)
            self.assertEqual(pong['DownRate'],20)
            self.assertEqual(pong['Build']['Scenario'],'txbench-pong-v1')
            spec=json.loads((root/'pong/game/spec-template.json').read_text())
            self.assertEqual(spec['commands'][0]['env']['TXBENCH_PING_EXTRA_DOWN_COUNT'],'')
            self.assertTrue(gate['configFiles'])
            self.assertIn('10.0.0.4:2379',(root/'out/game/run-assets/debug/app.yml').read_text())

class ReviewRegressionTest(unittest.TestCase):
    def test_two_shards_finish_at_different_times(self):
        import sys
        w=load('cloud_worker')
        with tempfile.TemporaryDirectory() as d:
            root,spec=WorkerLifecycleTest().fixture(d,[sys.executable,'-c','import time;time.sleep(.1)'])
            spec['commands'].append({'id':'b','argv':[sys.executable,'-c','import time;time.sleep(.4)'],'env':{}})
            result=w.supervise(root,spec,collect=False)
            self.assertEqual(result['status'],'passed',result)

    def test_hosts_finish_at_different_times(self):
        import time
        c=load('cloud'); calls=0
        def read(h,name):
            nonlocal calls
            if h['id']=='a': return {'status':'passed'}
            calls+=1
            return None if calls<3 else {'status':'passed'}
        rows=c.wait_files([{'id':'a'},{'id':'b'}],'host-result.json',time.monotonic()+4,read)
        self.assertEqual(len(rows),2)

    def test_package_must_match_run_build(self):
        w=load('cloud_worker')
        with self.assertRaises(ValueError):
            w.verify_build({'txbench':'a','server':'b'},{'ClientSHA256':'a','ServerSHA256':'different'})



class PackageCacheTest(unittest.TestCase):
    def test_verified_cache_or_upload(self):
        from unittest.mock import patch
        from types import SimpleNamespace
        import hashlib
        c=load('cloud')
        with tempfile.TemporaryDirectory() as d:
            p=Path(d)/'package.tar.gz';p.write_bytes(b'package')
            digest=hashlib.sha256(b'package').hexdigest()
            for valid in [True,False]:
                with patch.object(c,'ssh',return_value=SimpleNamespace(returncode=0,stdout=(digest if valid else 'bad')+' file')) as ssh, patch.object(c,'copy') as copy:
                    c.upload_package({}, {}, p, '/tmp/run/package.tar.gz')
                    self.assertEqual(copy.call_count,0 if valid else 1)
                    if valid:self.assertEqual(ssh.call_args.args[2][0],'cp')


class LaunchAndStopTest(unittest.TestCase):
    def test_background_launch_releases_control_pipe(self):
        import subprocess
        import time
        c=load('cloud')
        with tempfile.TemporaryDirectory() as d:
            root=Path(d)
            (root/'cloud_worker.py').write_text('import time; time.sleep(1)')
            started=time.monotonic()
            subprocess.run(['sh','-c',c.launch_script(str(root))],capture_output=True,timeout=.5,check=True)
            self.assertLess(time.monotonic()-started,.5)
            time.sleep(1)

    def test_compose_controlled_stop_preserves_observed_code(self):
        import sys
        from unittest.mock import patch
        w=load('cloud_worker')
        for role,controlled,expected in [('deps',True,'passed'),('game',True,'failed'),('deps',False,'failed')]:
            with self.subTest(role=role,controlled=controlled),tempfile.TemporaryDirectory() as d:
                script='import signal,time;from pathlib import Path;signal.signal(signal.SIGTERM,lambda *_:exit(130));'
                script += "Path('stop').touch();time.sleep(5)" if controlled else 'exit(130)'
                root,spec=WorkerLifecycleTest().fixture(d,[sys.executable,'-c',script])
                spec['role']=role;spec['graceSeconds']=2
                with patch.object(w,'command',return_value={'exitCode':0}),patch.object(w,'registry_ready',return_value=True):result=w.supervise(root,spec,collect=False)
                self.assertEqual(result['status'],expected,result)
                self.assertEqual(result['processes'][0]['exitCode'],130)

class ControlFileTest(unittest.TestCase):
    def test_atomic_publish_and_snapshot_wait_use_one_ssh_without_scp(self):
        import json, subprocess, threading, time
        from unittest.mock import patch
        c=load('cloud')
        with tempfile.TemporaryDirectory() as d:
            root=Path(d); request=root/'capture.json'; result=root/'final.json'
            value={'phase': 'final', 'literal': "引号' $(false) `false`"}
            def worker():
                while not request.exists(): time.sleep(.005)
                self.assertEqual(json.loads(request.read_text()),value)
                time.sleep(.02)
                c.write(result,{'phase':'final','text':'metrics'})
            thread=threading.Thread(target=worker,daemon=True)
            def local_ssh(inv,host,argv):
                thread.start()
                return subprocess.run(argv,capture_output=True,text=True,check=True,timeout=10)
            with patch.object(c,'ssh',side_effect=local_ssh) as ssh,patch.object(c,'copy',side_effect=AssertionError('控制文件不应走SCP')):
                row=c.control({}, {'id':'gate'}, request, value, result)
            thread.join(1)
            self.assertEqual(row,{'phase':'final','text':'metrics'})
            self.assertEqual(ssh.call_count,1)
            self.assertFalse(request.with_suffix('.tmp').exists())

    def test_missing_snapshot_fails_and_permission_is_not_fabricated(self):
        import subprocess
        from unittest.mock import patch
        c=load('cloud')
        with tempfile.TemporaryDirectory() as d:
            root=Path(d)
            def local_ssh(inv,host,argv):
                return subprocess.run(argv,capture_output=True,text=True,check=True,timeout=10)
            with patch.object(c,'ssh',side_effect=local_ssh):
                with self.assertRaises(subprocess.CalledProcessError):
                    c.control({}, {'id':'gate'}, root/'capture.json', {'phase':'final'}, root/'missing.json')
            self.assertFalse((root/'missing.json').exists())

class StopPhasesTest(unittest.TestCase):
    def test_remote_stop_reuses_result_or_waits_for_worker_in_one_ssh(self):
        import json, subprocess, threading, time
        from unittest.mock import patch
        c=load('cloud')
        for already_done in [True,False]:
            with self.subTest(already_done=already_done),tempfile.TemporaryDirectory() as d:
                root=Path(d); result={'status':'passed','processes':[{'exitCode':0}]}
                if already_done: c.write(root/'host-result.json',result)
                def worker():
                    end=time.monotonic()+2
                    while not (root/'stop').exists():
                        if time.monotonic()>end: return
                        time.sleep(.005)
                    c.write(root/'host-result.json',result)
                thread=threading.Thread(target=worker)
                if not already_done: thread.start()
                def local_ssh(inv,h,argv):
                    return subprocess.run(argv,capture_output=True,text=True,check=True,timeout=10)
                with patch.object(c,'ssh',side_effect=local_ssh) as ssh:
                    self.assertEqual(c.stop_host({}, {}, d),result)
                if not already_done: thread.join(2)
                self.assertEqual(ssh.call_count,1)
                self.assertEqual((root/'stop').exists(),not already_done)

    def test_long_drain_uses_remaining_deadline_and_propagates_timeout(self):
        from unittest.mock import patch
        from types import SimpleNamespace
        c=load('cloud')
        with patch.object(c.time,'monotonic',return_value=100),patch.object(c,'ssh',return_value=SimpleNamespace(stdout='')),patch.object(c,'wait_files',side_effect=TimeoutError('排水未结束')) as wait:
            with self.assertRaisesRegex(TimeoutError,'排水未结束'): c.stop_host({}, {}, '/tmp/test')
            self.assertEqual(wait.call_args.args[2],160)

    def test_completed_bots_are_reused_and_phase_order_is_preserved(self):
        from unittest.mock import patch
        c=load('cloud'); hosts=[{'id':r,'role':r} for r in ['bot','gate','game','deps']]
        done={'status':'passed'}; evidence={'hosts':{'bot':done},'problems':[]}; events=[]
        def stop(inv,h,d):
            events.append(h['id']); return done
        with patch.object(c,'stop_host',side_effect=stop,create=True):
            c.stop_hosts({},hosts,lambda h:'/tmp/'+h['id'],evidence)
        self.assertEqual(events,['gate','game','deps'])
        self.assertIs(evidence['hosts']['bot'],done)
        self.assertEqual(evidence['problems'],[])

    def test_same_phase_is_parallel_and_one_failure_does_not_skip_peers(self):
        import threading
        from unittest.mock import patch
        c=load('cloud'); barrier=threading.Barrier(2); events=[]
        hosts=[{'id':'a','role':'gate'},{'id':'b','role':'gate'},{'id':'game','role':'game'},{'id':'deps','role':'deps'}]
        evidence={'hosts':{},'problems':[]}
        def stop(inv,h,d):
            if h['role']=='gate':
                barrier.wait(timeout=1)
                events.append(h['id'])
                if h['id']=='a': raise TimeoutError('SSH退出确认超时')
            else:
                self.assertCountEqual(events,['a','b']); events.append(h['id'])
            return {'status':'passed'}
        with patch.object(c,'stop_host',side_effect=stop,create=True):
            c.stop_hosts({},hosts,lambda h:'/tmp/'+h['id'],evidence)
        self.assertEqual(set(evidence['hosts']),{'b','game'})
        self.assertNotIn('deps',events)
        self.assertTrue(any('a: SSH退出确认超时' in p for p in evidence['problems']))
        self.assertTrue(any('依赖保留' in p for p in evidence['problems']))

    def test_failed_but_confirmed_exit_keeps_failure_and_releases_dependencies(self):
        from unittest.mock import patch
        c=load('cloud'); hosts=[{'id':r,'role':r} for r in ['game','deps']]
        evidence={'hosts':{},'problems':[]}
        with patch.object(c,'stop_host',side_effect=[{'status':'failed','forcedPIDs':[1]},{'status':'passed'}],create=True):
            c.stop_hosts({},hosts,lambda h:'/tmp/'+h['id'],evidence)
        self.assertEqual(evidence['problems'],['game 未正常结束'])
        self.assertIn('deps',evidence['hosts'])

if __name__ == '__main__': unittest.main()

class MultiGateTest(unittest.TestCase):
    def test_gate_evidence_requires_each_gate_and_balance(self):
        c=load('cloud'); gates=[{'id':'a'},{'id':'b'}]
        def row(n,p=0):return dict(zip(c.MAILBOX_KEYS,[n,0,0,p,0,0]))
        before={'a':row(3,2),'b':row(3,2)}
        after={'a':row(3,12),'b':row(3,12)}
        c.check_gate_evidence(gates,before,after,6,20)
        for bad in [{'a':row(3,12)}, {'a':row(2,12),'b':row(4,12)}]:
            with self.assertRaises(ValueError):c.check_gate_evidence(gates,before,bad,6,20)
        after['b'][c.MAILBOX_KEYS[1]]=1
        with self.assertRaises(ValueError):c.check_gate_evidence(gates,before,after,6,20)

    def test_dual_gate_requires_explicit_login_host(self):
        c=load('cloud')
        hosts=[{'id':r,'role':r,'ssh':'root@'+r,'privateIP':'10.0.0.1','procs':4} for r in ['gate','game','deps','bot']]
        hosts[3]['shards']=['s'];hosts.append(dict(hosts[0],id='gate-b',privateIP='10.0.0.2'))
        inv={'hosts':hosts,'loginHost':'gate'}
        c.validate(inv,[{'ID':'s'}])
        inv['loginHost']='bot'
        with self.assertRaises(ValueError):c.validate(inv,[{'ID':'s'}])

    def test_login_waits_for_all_gate_endpoints_and_cancellation(self):
        from unittest.mock import patch, Mock
        w=load('cloud_worker'); item={'waitEndpoints':['a:9200','b:9200']}
        process=Mock();process.poll.return_value=None
        with patch.object(w,'registry_ready',side_effect=[False,True]) as ready, patch.object(w.time,'sleep'), patch.object(w.time,'monotonic',return_value=0):
            w.wait_command_dependencies({'role':'gate'},item,[process],10,lambda:False)
            self.assertEqual(ready.call_count,2)
            self.assertEqual(ready.call_args.args[0]['endpoints'],item['waitEndpoints'])
        with patch.object(w,'registry_ready') as ready,patch.object(w.time,'monotonic',return_value=0):
            with self.assertRaises(RuntimeError):w.wait_command_dependencies({'role':'gate'},item,[process],10,lambda:True)
            ready.assert_not_called()
        with patch.object(w.time,'monotonic',return_value=11):
            with self.assertRaises(TimeoutError):w.wait_command_dependencies({'role':'gate'},item,[process],10,lambda:False)
