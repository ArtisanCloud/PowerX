"""Exercise the real release files and transaction logic, never a live service."""
from contextlib import redirect_stderr, redirect_stdout
import fcntl
import hashlib
import io
import json
import os
from pathlib import Path
import shlex
import shutil
import subprocess
import tempfile
import unittest
from unittest.mock import patch, Mock

import home_dev as dev


def digest(data):
    return hashlib.sha256(data).hexdigest()


class Registry:
    """Fake the CLI boundary including generation, delivery and replay semantics."""
    def __init__(self, case, svc):
        self.svc = svc
        self.case = case
        self.calls = []
        self.rows = {}
        self.failures = {}
        self.events = {}
        self.generation = 0
        self.refs = dict(current=None, previous=None, protected=[])
        dev.CLIENT_DIR.mkdir(mode=0o700, exist_ok=True)
        dev.save(dev.client_path(svc), dict(token='never-log'))
        self.run = subprocess.run
        case.enterContext(patch.object(subprocess, 'run', self.invoke))

    def changes(self):
        return [r for r in self.calls if r['action'] != 'status']

    def register(self, version, *, linked=True):
        name = version['name']
        origin = str(dev.BUILD/('artifacts-' + name[-8:]))
        self.rows[name] = dict(job_id=version['job_id'], tool_id=version['tool_id'],
                               resource_id=digest(name.encode())[:32], revision=version['upload_sha256'],
                               released=1, derived_from=None, transferred=2 if linked else None, removed=None,
                               release=name if linked else None, origin=origin,
                               path=str(dev.release(self.svc, name)) if linked else origin)
        return self.rows[name]

    def invoke(self, args, **kw):
        if args[0] != dev.RESOURCE_CLI or args[-1] != str(dev.client_path(self.svc)):
            return self.run(args, **kw)
        self.case.assertEqual(args[1:], ['artifact', '--client', str(dev.client_path(self.svc))])
        req = json.loads(kw['input'])
        self.calls.append(req)
        action = req['action']
        if action != 'status':
            self.case.assertFalse(dev.PENDING.exists())
            with (dev.ROOT/'.switch.lock').open('rb') as lock:
                fcntl.flock(lock, fcntl.LOCK_SH | fcntl.LOCK_NB)
        root = dev.ROOT/'dev'/self.svc/'releases'
        result = dict(version=1, action=action, project='PowerX', instance='dev', component=self.svc,
                      generation=self.generation, references=self.refs)
        faults = self.failures.get(action, [])
        fault = faults.pop(0) if faults else None
        if fault == 'denied':
            return subprocess.CompletedProcess(args, 125, b'never-log', b'never-log')
        if action == 'status':
            result['root'] = str(root)
            if fault == 'wrong-root':
                result['root'] += '/other'
            if fault == 'wrong-project':
                result['project'] = 'powerx'
            if fault == 'wrong-instance':
                result['instance'] = 'default'
            for key in ('job_id', 'release'):
                if key in req:
                    result['artifacts'] = [v for v in self.rows.values() if v[key] == req[key]]
        elif req['request_id'] in self.events:
            previous, ack = self.events[req['request_id']]
            self.case.assertEqual(req, previous)
            result = dict(ack, replayed=True)
        else:
            if fault == 'conflict':
                self.generation += 1
            if req['generation'] != self.generation:
                return subprocess.CompletedProcess(args, 125, b'', 'xdocker-resource: 登记已变化，请查询后重新核对\n'.encode())
            if action == 'sync':
                self.refs, slots = dev.snapshot(self.svc)
                for v in (slots.get('current'), slots.get('previous')):
                    if v and v.get('job_id') and v['name'] not in self.rows and fault != 'unlinked':
                        self.register(v)
                result.update(references=self.refs, evidence=dict(linked=[]))
            else:
                self.case.assertIn(action, ('removed', 'core-reconcile'))
                if action == 'core-reconcile':
                    self.case.assertEqual(req['update'], req['cleanup'])
                    tx = dev.read(dev.ARCHIVE/req['update']/'switch.json')
                    self.case.assertIn(tx['result'], ('unchanged', 'restored'))
                    self.case.assertEqual(tx['cleanup'], 'removed')
                    self.case.assertEqual(tx['cleanup_target'], tx['candidate'])
                    name = tx['candidate']['name']
                else:
                    name = req['release']
                    self.case.assertTrue(self.rows[name]['transferred'])
                row = self.rows[name]
                for key in ('resource_id', 'revision', 'job_id', 'tool_id'):
                    self.case.assertEqual(req[key], row[key])
                self.case.assertFalse(os.path.lexists(root/name))
                self.case.assertNotIn(name, [self.refs['current'], self.refs['previous'], *self.refs['protected']])
                row.update(transferred=2, removed=3, release=name, path=str(root/name))
                result.update(row)
            self.generation += 1
            result.update(generation=self.generation, request_id=req['request_id'], replayed=False, at=3)
            self.events[req['request_id']] = req, result
        if fault == 'timeout':
            raise subprocess.TimeoutExpired(args, 12)
        return subprocess.CompletedProcess(args, 0, dev.encoded(result), b'')


def make_layout(base, project):
    """A real private directory with a marker and an independent deployment record."""
    root = base/'runtime'/project
    name = 'default' if project == 'powerx' else 'powerx-home'
    instance = base/'standalone'/project/'instances'/name
    instance.mkdir(parents=True)
    dev.save(instance/'instance.json', dict(app='powerx', project=project, enabled=True))
    root.mkdir(mode=0o700, parents=True)
    for file, text in [('home_dev.py', ''), ('instance.path', str(instance) + '\n'), ('.switch.lock', '')]:
        (root/file).write_text(text)
        (root/file).chmod(0o600)
    return root, instance


class HomeSwitchTest(unittest.TestCase):
    project = 'powerx-home'

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name).resolve()
        root, self.instance = make_layout(self.base, self.project)
        self.enterContext(patch.object(dev, 'RUNTIME', self.base/'runtime'))
        self.enterContext(patch.object(dev, 'STANDALONE', self.base/'standalone'))
        for name, path in dict(ROOT=root, STATE=root/'versions.json', PENDING=root/'pending.json',
                               BUILD=self.base/'build', ARCHIVE=self.base/'archive', CLIENT_DIR=self.base/'clients').items():
            self.enterContext(patch.object(dev, name, path))
        dev.BUILD.mkdir()
        dev.ARCHIVE.mkdir()
        self.enterContext(patch.object(dev, 'HOST', 'home-pc-ubuntu'))
        self.enterContext(patch.object(dev.socket, 'gethostname', return_value='home-pc-ubuntu'))
        self.enterContext(patch.object(dev.shutil, 'disk_usage', return_value=Mock(free=50*1024**3)))
        self.enterContext(patch.object(dev, 'inspect_instance', return_value={
            s: {'Id': s} for s in dev.COMPONENTS}))
        self.healthy = self.enterContext(patch.object(dev, 'healthy'))
        self.plugins = self.enterContext(patch.object(dev, 'plugin_health', return_value={}))
        self.unused = self.enterContext(patch.object(dev, 'unreferenced', return_value=True))
        self.docker = []
        run = dev.run

        def command(*args, **kw):
            if args[0] == 'sha256sum':
                return run(*args, **kw)
            self.assertIn(args[:2], [('docker', 'exec'), ('docker', 'restart')])
            self.docker.append(args)
            return ''

        self.enterContext(patch.object(dev, 'run', side_effect=command))
        self.enterContext(redirect_stdout(io.StringIO()))
        self.enterContext(patch.object(dev, 'RESOURCE_CLI', str(root/'mock-resource')))
        state = {}
        for svc in dev.COMPONENTS:
            src, target, version = dev.prepare(svc, *self.build(1, svc))
            target.parent.mkdir(parents=True)
            src.rename(target)
            (target.parent.parent/'current').symlink_to('releases/' + target.name)
            state[svc] = dict(current=version, previous=None)
        dev.save(dev.STATE, state)

    def build(self, i, svc='backend', *, same_as=None):
        suffix = f'{i:08x}'
        path = dev.BUILD / ('artifacts-' + suffix)
        path.mkdir(mode=0o700)
        sha = digest(str(same_as or i).encode())
        rev = 'working@' + '1'*40
        label = f'dev-{sha[:12]}-{suffix}'
        (path/'source.txt').write_text(f'{sha}\n{rev}\n{label}\n')
        if svc == 'backend':
            binary = path/'powerx'
            binary.write_bytes(b'\x7fELF\x02\x01' + b'\0'*12 + b'\x3e\0'
                               + label.encode() + b'\0' + rev.encode() + b'\0')
            binary.chmod(0o700)
            target = dict(os='linux', arch='amd64')
            asset = dict(path='powerx', kind='binary')
            manifest = path/'powerx.build.json'
        else:
            (path/'.output/server').mkdir(parents=True)
            (path/'.output/server/index.mjs').write_text('export default {}')
            binary = path/'.output/public/_nuxt/a.js'
            binary.parent.mkdir(parents=True)
            binary.write_text('console.log(1)')
            target = dict(os='any', arch='any')
            asset = dict(path='_nuxt/a.js', kind='public_asset')
            manifest = path/'.output/public/.well-known/powerx.json'
            manifest.parent.mkdir()
        asset.update(size=binary.stat().st_size, sha256=dev.file_sha(binary))
        data = dict(schema='powerx.build-fingerprint/v1', product='powerx', component=svc,
                    source_commit=rev, release_id=label, target=target, artifacts=[asset])
        body = json.dumps(data, sort_keys=True, separators=(',', ':'))
        data['build_id'] = digest((data['schema'] + '\n' + body).encode())
        dev.save(manifest, data)
        files = [p for p in path.rglob('*') if p.is_file()]
        sums = path/'SHA256SUMS'
        sums.write_text(''.join(f'{dev.file_sha(p)}  {p.relative_to(path)}\n' for p in files))
        items = [dict(path=str(p.relative_to(path)), size=p.stat().st_size,
                      sha256=dev.file_sha(p)) for p in files + [sums]]
        job = f'{i:032x}'
        dev.save(path/dev.RECEIPT, dict(project='PowerX', scope=svc, kind='build', layout='short',
                 uid=os.getuid(), hostname='home-pc-ubuntu', job_id=job, tool_id='job.'+suffix,
                 destination=str(path), workspace=str(dev.BUILD/('job.'+suffix)), artifacts=items,
                 revision=rev, branch='develop', sha256=sha))
        return str(path), dev.file_sha(sums), job

    def invoke(self, *args):
        original = os.umask(0o077)
        try:
            dev.main(list(args), plugins_sha256=digest(dev.encoded({})))
        finally:
            os.umask(original)

    def update(self, i, svc='backend', **kw):
        self.invoke('update', svc, dev.file_sha(dev.STATE), *self.build(i, svc, **kw))

    def releases(self, svc='backend'):
        return sorted(p.name[-8:] for p in (dev.ROOT/'dev'/svc/'releases').iterdir())

    def restarts(self):
        return [a[-1] for a in self.docker if a[1] == 'restart']

    def test_plugin_change_during_build_blocks_before_staging(self):
        self.plugins.return_value = {'crm': {'version': '1', 'revision': 'changed'}}
        with self.assertRaisesRegex(RuntimeError, 'Plugins changed during build'):
            self.update(2)
        self.assertFalse(dev.PENDING.exists())
        self.assertEqual(self.restarts(), [])

    def test_plugin_change_after_restart_blocks_commit_and_preserves_snapshot(self):
        with patch.object(dev.time, 'monotonic', side_effect=[0, 99, 100, 199]):
            self.plugins.side_effect = [{}, {}, {'crm': {}}, {'crm': {}}]
            with self.assertRaisesRegex(RuntimeError, 'Plugins changed'):
                self.update(2)
        self.assertEqual(dev.read(dev.PENDING)['plugins'], {})
        self.assertEqual(dev.read(dev.STATE)['backend']['current']['job_id'], f'{1:032x}')
        self.plugins.side_effect = None
        self.invoke('recover')
        self.assertFalse(dev.PENDING.exists())

    def test_status_read_only_checks_both_slots_without_containers(self):
        self.update(2)
        before = {p: p.stat().st_mtime_ns for p in dev.ROOT.rglob('*')}
        self.docker.clear()
        with redirect_stdout(io.StringIO()) as out:
            self.invoke('status', '--json')
        report = json.loads(out.getvalue())
        self.assertEqual(report['backend']['current']['job_id'], f'{2:032x}')
        self.assertEqual(report['backend']['previous']['tool_id'], 'job.00000001')
        self.assertEqual(before, {p: p.stat().st_mtime_ns for p in dev.ROOT.rglob('*')})
        self.assertEqual(self.restarts(), [])

    def test_three_updates_and_rollback(self):
        for i in (2, 3, 4):
            self.update(i)
        self.assertEqual(self.releases(), ['00000003', '00000004'])
        self.invoke('rollback', 'backend', dev.file_sha(dev.STATE))
        result = dev.read(dev.STATE)['backend']
        self.assertEqual(result['current']['job_id'], f'{3:032x}')
        self.assertEqual(result['previous']['job_id'], f'{4:032x}')
        self.assertEqual(self.restarts(), ['backend'] * 4)
        self.assertEqual(len(list(dev.ARCHIVE.glob('*/switch.json'))), 4)
        self.assertFalse(dev.PENDING.exists())
        self.assertFalse(list(dev.ROOT.glob('artifact-*')))
        self.invoke('sync', 'backend')
        self.assertFalse(list(dev.ROOT.glob('artifact-*')))

    def test_no_change_does_not_overwrite_rollback(self):
        self.update(2)
        state = dev.STATE.read_bytes()
        self.update(3, same_as=2)
        self.assertEqual(dev.STATE.read_bytes(), state)
        self.assertEqual(self.releases(), ['00000001', '00000002'])
        self.assertEqual(self.restarts(), ['backend'])

    def test_sync_rollback_pins_and_no_status_side_effects(self):
        cli = Registry(self, 'backend')
        self.invoke('status')
        self.assertFalse(cli.calls)
        args = self.build(2)
        version = dev.prepare('backend', *args)[2]
        rid = digest(version['name'].encode())[:32]
        self.invoke('update', 'backend', dev.file_sha(dev.STATE), *args, rid)
        slots = dev.read(dev.STATE)['backend']
        self.assertEqual(slots['current']['resource_id'], rid)
        first, second = slots['previous']['name'], slots['current']['name']
        self.assertEqual(cli.refs, dict(current=second, previous=first, protected=[]))
        self.invoke('rollback', 'backend', dev.file_sha(dev.STATE))
        self.assertEqual(cli.refs, dict(current=first, previous=second, protected=[]))
        dev.save(dev.ROOT/'protected.json', dict(backend=[second]))
        self.invoke('sync', 'backend')
        self.assertEqual(cli.refs['protected'], [second])
        self.update(3)
        self.assertTrue((dev.ROOT/'dev/backend/releases'/second).is_dir())
        self.assertEqual([r['action'] for r in cli.changes()], ['sync']*4)
        self.assertEqual(self.restarts(), ['backend']*3)

    def test_sync_multistep_restore_confirms_only_retired(self):
        cli = Registry(self, 'web-admin')
        args = self.rehearsal()
        self.invoke(*args)
        self.assertEqual([r['job_id'] for r in cli.changes() if r['action'] == 'removed'],
                         [f'{i:032x}' for i in (3, 5, 4)])
        self.assertEqual(dev.file_sha(dev.STATE), args[3])
        self.assertEqual(cli.refs['current'][-8:], '00000002')
        self.assertEqual(cli.refs['previous'][-8:], '00000001')

    def test_ambiguous_job_kept_for_review(self):
        cli = Registry(self, 'backend')
        args = self.build(2, same_as=1)
        v = dev.prepare('backend', *args)[2]
        row = cli.register(v, linked=False)
        cli.rows['another'] = dict(row, resource_id='f'*32)
        with self.assertRaisesRegex(RuntimeError, 'Retry only'):
            self.invoke('update', 'backend', dev.file_sha(dev.STATE), *args)
        self.assertEqual([r['action'] for r in cli.changes()], ['sync'])
        self.assertTrue(dev.release('backend', v['name']).is_dir())
        self.assertEqual(dev.read(next(dev.ARCHIVE.glob('*/switch.json')))['cleanup'], 'retained-artifact-review')
        self.assertEqual(self.restarts(), [])

    def test_same_archive_candidate_replay(self):
        cli = Registry(self, 'backend')
        args = self.build(2, same_as=1)
        v = dev.prepare('backend', *args)[2]
        row = cli.register(v, linked=False)
        cli.rows['another'] = dict(row, resource_id='f'*32, origin=row['origin']+'-unrelated')
        cli.failures['core-reconcile'] = ['timeout']
        with self.assertRaisesRegex(RuntimeError, 'Retry only'):
            self.invoke('update', 'backend', dev.file_sha(dev.STATE), *args)
        with patch.object(dev, 'retire', side_effect=AssertionError):
            self.invoke('sync', 'backend')
        first, replay = [r for r in cli.changes() if r['action'] == 'core-reconcile']
        self.assertEqual(first, replay)
        self.assertEqual(self.restarts(), [])

    def test_sync_after_health_failure_preserves_error(self):
        cli = Registry(self, 'web-admin')
        args = self.build(2, 'web-admin')
        cli.register(dev.prepare('web-admin', *args)[2], linked=False)
        original = dev.run

        def reject(*args, **kwargs):
            if '--check' in args:
                raise RuntimeError('invalid admin')
            return original(*args, **kwargs)

        with patch.object(dev, 'run', side_effect=reject):
            with self.assertRaisesRegex(RuntimeError, 'invalid admin'):
                self.invoke('update', 'web-admin', dev.file_sha(dev.STATE), *args)
        self.assertEqual([r['action'] for r in cli.changes()], ['sync', 'core-reconcile'])
        self.assertEqual(self.restarts(), [])

    def test_retry_after_lost_removal_ack(self):
        cli = Registry(self, 'backend')
        self.update(2)
        cli.failures['removed'] = ['timeout']
        with self.assertRaisesRegex(RuntimeError, 'Retry only'):
            self.update(3)
        marker, = dev.reports('backend').iterdir()
        log = dev.ARCHIVE/marker.name/'artifact.json'
        request = dev.read(log)['request']
        self.assertEqual(request['action'], 'removed')
        self.assertFalse(dev.PENDING.exists())
        self.assertEqual(self.restarts(), ['backend']*2)
        calls = len(cli.calls)
        with redirect_stdout(io.StringIO()) as out:
            self.invoke('status', '--json')
        self.assertEqual(json.loads(out.getvalue())['backend']['artifact_pending'], 1)
        self.assertEqual(len(cli.calls), calls)
        dev.save(dev.ROOT/'protected.json', dict(backend=[cli.refs['current']]))
        with patch.object(dev, 'retire', side_effect=AssertionError), patch.object(dev, 'inspect_instance') as ins:
            self.invoke('sync', 'backend')
            ins.assert_not_called()
        self.assertEqual([r for r in cli.changes() if r['action'] == 'removed'], [request, request])
        self.assertEqual(dev.read(log)['result'], 'confirmed')
        self.assertFalse(marker.exists())
        self.assertEqual(cli.refs['protected'], [cli.refs['current']])
        self.assertEqual(self.restarts(), ['backend']*2)

    def test_missing_credentials_after_enrollment_do_not_drop_receipts(self):
        cli = Registry(self, 'backend')
        self.update(2)
        key = dev.client_path('backend')
        key.unlink()
        with self.assertRaisesRegex(RuntimeError, 'Retry only'):
            self.update(3)
        self.assertEqual(self.releases(), ['00000001', '00000002', '00000003'])
        dev.save(key, {})
        key.chmod(0o644)
        with self.assertRaisesRegex(RuntimeError, 'Retry only'):
            self.invoke('sync', 'backend')
        key.chmod(0o600)
        self.invoke('sync', 'backend')
        self.assertEqual([r['action'] for r in cli.changes()], ['sync', 'sync'])
        self.assertEqual(self.releases(), ['00000001', '00000002', '00000003'])

    def test_resource_mismatch_keeps_pending_without_restarting_again(self):
        cli = Registry(self, 'web-admin')
        args = self.build(2, 'web-admin')
        with self.assertRaisesRegex(RuntimeError, 'Retry only'):
            self.invoke('update', 'web-admin', dev.file_sha(dev.STATE), *args, 'a'*32)
        marker, = dev.reports('web-admin').iterdir()
        audit = dev.read(dev.ARCHIVE/marker.name/'artifact.json')
        self.assertIn('resource mismatch', audit['error'])
        self.assertEqual([r['action'] for r in cli.changes()], ['sync'])
        self.assertEqual(self.restarts(), ['web-admin'])

    def test_pending_switch_blocks_explicit_sync(self):
        cli = Registry(self, 'backend')
        dev.save(dev.PENDING, {})
        with self.assertRaisesRegex(RuntimeError, 'Interrupted'):
            self.invoke('sync', 'backend')
        self.assertFalse(cli.calls)
        self.assertFalse(list(dev.ARCHIVE.iterdir()))

    def test_generation_conflict_rechecks_and_stops(self):
        cli = Registry(self, 'backend')
        cli.failures['sync'] = ['conflict']
        self.update(2)
        first, retry = cli.changes()
        self.assertNotEqual(first['request_id'], retry['request_id'])
        self.assertEqual(retry['generation'], first['generation']+1)
        self.assertEqual([r['action'] for r in cli.calls[:4]], ['status', 'sync'] * 2)
        cli.failures['sync'] = ['conflict']*2
        with self.assertRaisesRegex(RuntimeError, 'Retry only'):
            self.invoke('sync', 'backend')
        self.assertEqual(len(cli.changes()), 4)
        self.invoke('sync', 'backend')
        self.assertEqual(self.restarts(), ['backend'])

    def test_denial_redacted_unlinked_and_changed_evidence(self):
        cli = Registry(self, 'backend')
        cli.failures['status'] = ['denied']
        with redirect_stderr(io.StringIO()) as err, self.assertRaisesRegex(RuntimeError, 'Retry only'):
            self.update(2)
        marker, = dev.reports('backend').iterdir()
        log = dev.ARCHIVE/marker.name/'artifact.json'
        self.assertNotIn('never-log', log.read_text()+err.getvalue())
        cli.failures['sync'] = ['unlinked']
        with self.assertRaisesRegex(RuntimeError, 'Retry only'):
            self.invoke('sync', 'backend')
        self.assertIn('Unlinked', dev.read(log)['error'])
        (log.parent/'switch.json').write_text('{}')
        with self.assertRaisesRegex(RuntimeError, 'Retry only'):
            self.invoke('sync', 'backend')
        self.assertIn('receipt changed', dev.read(log)['error'])
        self.assertEqual(len(cli.changes()), 1)

    def test_recover_final_receipt_without_repeating_cleanup(self):
        cli = Registry(self, 'backend')
        self.update(2)
        with patch.object(dev, 'complete', side_effect=InterruptedError), self.assertRaises(InterruptedError):
            self.update(3)
        self.assertTrue(dev.PENDING.exists())
        with patch.object(dev, 'retire', side_effect=AssertionError):
            self.invoke('recover')
            self.invoke('recover')
        self.assertEqual([r['action'] for r in cli.changes()], ['sync', 'sync', 'removed'])
        self.assertEqual(self.restarts(), ['backend']*2)

    def test_admin_only(self):
        self.update(2, 'web-admin')
        self.assertEqual(self.restarts(), ['web-admin'])
        self.assertTrue(any('node' in a and '--check' in a for a in self.docker))
        self.assertEqual(self.releases(), ['00000001'])

    def rehearsal(self, count=3, *, legacy=False, svc='web-admin'):
        self.update(2, svc)
        state = dev.read(dev.STATE)
        slots = state[svc]
        if legacy:
            for slot, version in slots.items():
                slots[slot] = {k: version[k] for k in ('name', 'digest', 'id')}
            dev.save(dev.STATE, state)
        else:
            self.pins = dev.ROOT/'protected.json'
            dev.save(self.pins, {svc: [v['name'] for v in slots.values()]})
        baseline = dev.file_sha(dev.STATE)
        self.docker.clear()
        updates = []
        for i in range(3, 3 + count):
            before = set(dev.ARCHIVE.iterdir())
            self.update(i, svc)
            new, = set(dev.ARCHIVE.iterdir()) - before
            updates.append(new.name)
        return ['restore', svc, dev.file_sha(dev.STATE), baseline, *updates]

    def test_restore_backend_legacy_pair_after_one_update(self):
        args = self.rehearsal(1, legacy=True, svc='backend')
        ui = dev.read(dev.STATE)['web-admin']
        self.invoke(*args)
        self.assertEqual(dev.file_sha(dev.STATE), args[3])
        self.assertEqual(self.releases(), ['00000001', '00000002'])
        self.assertEqual(dev.read(dev.STATE)['web-admin'], ui)
        self.assertEqual(self.restarts(), ['backend', 'backend'])
        self.assertFalse(any('node' in a for a in self.docker))
        self.assertFalse(dev.PENDING.exists())

    def test_restore_backend_rejects_wrong_component_and_changed_ui(self):
        args = self.rehearsal(1, svc='backend')
        with self.assertRaisesRegex(RuntimeError, 'Unexpected update chain'):
            self.invoke('restore', 'web-admin', *args[2:])
        self.update(6, 'web-admin')
        args[2] = dev.file_sha(dev.STATE)
        with self.assertRaisesRegex(RuntimeError, 'baseline'):
            self.invoke(*args)
        self.assertEqual(dev.file_sha(dev.STATE), args[2])
        self.assertEqual(self.restarts(), ['backend', 'web-admin'])

    def test_restore_backend_failure_recovers_running_candidate_and_can_retry(self):
        args = self.rehearsal(1, svc='backend')

        def unavailable(svc, expected):
            if svc == 'backend' and (dev.ROOT/'dev/backend/current').resolve().name.endswith('00000002'):
                raise RuntimeError('plugin not ready')

        with patch.object(dev, 'healthy', side_effect=unavailable), \
             patch.object(dev.time, 'monotonic', side_effect=[0, 99, 100]):
            with self.assertRaisesRegex(RuntimeError, 'plugin not ready'):
                self.invoke(*args)
        self.assertEqual(dev.file_sha(dev.STATE), args[2])
        self.assertEqual(self.releases(), ['00000001', '00000002', '00000003'])
        self.assertFalse(dev.PENDING.exists())
        self.invoke(*args)
        self.assertEqual(dev.file_sha(dev.STATE), args[3])
        self.assertEqual(self.restarts(), ['backend'] * 4)

    def test_restore_exact_pair_after_three_updates(self):
        args = self.rehearsal()
        self.assertEqual(self.releases('web-admin'), ['00000001', '00000002', '00000004', '00000005'])
        self.invoke(*args)
        self.assertEqual(dev.file_sha(dev.STATE), args[3])
        self.assertEqual(self.releases('web-admin'), ['00000001', '00000002'])
        self.assertEqual(self.restarts(), ['web-admin'] * 4)
        receipts = [dev.read(p) for p in dev.ARCHIVE.glob('*/switch.json')]
        restored, = (r for r in receipts if r['action'] == 'restore')
        self.assertEqual((restored['cleanup'], restored['cleanup_previous']), ('removed', 'removed'))
        self.assertFalse(dev.PENDING.exists())

    def test_restore_after_one_update_preserves_original_previous(self):
        args = self.rehearsal(1)
        self.invoke(*args)
        self.assertEqual(dev.file_sha(dev.STATE), args[3])
        self.assertEqual(self.releases('web-admin'), ['00000001', '00000002'])

    def test_restore_legacy_pair_without_expanding_old_records(self):
        args = self.rehearsal(legacy=True)
        self.invoke(*args)
        self.assertEqual(dev.file_sha(dev.STATE), args[3])
        self.assertEqual(self.releases('web-admin'), ['00000001', '00000002'])

    def test_restore_rejects_intervening_backend_update(self):
        args = self.rehearsal()
        self.update(6)
        args[2] = dev.file_sha(dev.STATE)
        with self.assertRaisesRegex(RuntimeError, 'baseline'):
            self.invoke(*args)
        self.assertEqual(dev.file_sha(dev.STATE), args[2])
        self.assertEqual(self.restarts(), ['web-admin'] * 3 + ['backend'])

    def test_restore_rejects_wrong_state_chain_and_unsafe_receipts(self):
        args = self.rehearsal()
        for invalid in [args[:1] + ['backend'] + args[2:], args[:3] + ['0'*64] + args[4:],
                        args[:4] + args[4:][::-1], args[:-1], args + [args[-1]], args + ['../bad']]:
            with self.assertRaises(RuntimeError):
                self.invoke(*invalid)
        receipt = dev.ARCHIVE/args[4]/'switch.json'
        original = dev.read(receipt)
        dev.save(receipt, dict(original, result='rejected'))
        with self.assertRaisesRegex(RuntimeError, 'Unexpected update'):
            self.invoke(*args)
        dev.save(receipt, original)
        receipt.rename(receipt.with_suffix('.old'))
        receipt.symlink_to('switch.old')
        with self.assertRaisesRegex(RuntimeError, 'Unsafe restore'):
            self.invoke(*args)
        self.assertEqual(self.restarts(), ['web-admin'] * 3)
        self.assertEqual(dev.file_sha(dev.STATE), args[2])
        self.assertFalse(dev.PENDING.exists())

    def test_restore_verifies_inactive_original_before_restart(self):
        args = self.rehearsal()
        version = dev.read(dev.ARCHIVE/args[4]/'switch.json')['retire']
        (dev.release('web-admin', version['name'])/'source.txt').unlink()
        with self.assertRaisesRegex(RuntimeError, 'checksum'):
            self.invoke(*args)
        self.assertEqual(self.restarts(), ['web-admin'] * 3)
        self.assertEqual(dev.file_sha(dev.STATE), args[2])

    def test_failed_restore_keeps_baseline_for_retry(self):
        args = self.rehearsal(2)
        self.pins.unlink()
        with patch.object(dev, 'switch', side_effect=InterruptedError):
            with self.assertRaises(InterruptedError):
                self.invoke(*args)
        self.assertEqual(dev.file_sha(dev.STATE), args[2])
        self.assertEqual(self.releases('web-admin'), ['00000001', '00000002', '00000003', '00000004'])
        self.invoke(*args)
        self.assertEqual(dev.file_sha(dev.STATE), args[3])

    def test_interrupted_restore_retires_only_unused_candidates(self):
        args = self.rehearsal()
        with patch.object(dev, 'finish', side_effect=InterruptedError):
            with self.assertRaises(InterruptedError):
                self.invoke(*args)
        self.unused.side_effect = [False, True]
        self.invoke('recover')
        self.invoke('recover')
        self.assertEqual(dev.file_sha(dev.STATE), args[3])
        self.assertEqual(self.restarts(), ['web-admin'] * 4)
        self.assertEqual(self.releases('web-admin'), ['00000001', '00000002', '00000005'])

    def test_readback_failure_restores_previous_component(self):
        def check(svc, expected):
            if svc == 'backend' and (dev.ROOT/'dev/backend/current').resolve().name.endswith('00000002'):
                raise RuntimeError('bad health')

        self.healthy.side_effect = check
        before = dev.STATE.read_bytes()
        with patch.object(dev.time, 'monotonic', side_effect=[0, 99, 100]):
            with self.assertRaisesRegex(RuntimeError, 'bad health'):
                self.update(2)
        self.assertEqual(self.restarts(), ['backend', 'backend'])
        self.assertEqual(self.releases(), ['00000001'])
        self.assertEqual(before, dev.STATE.read_bytes())
        self.assertFalse(dev.PENDING.exists())
        self.assertEqual(dev.read(next(dev.ARCHIVE.glob('*/switch.json')))['result'], 'restored')

    def test_interrupted_switch_and_failed_recovery_can_retry(self):
        with patch.object(dev, 'healthy', side_effect=[None, None, RuntimeError('bad'), RuntimeError('bad')]), \
             patch.object(dev.time, 'monotonic', side_effect=[0, 99, 100, 199]):
            with self.assertRaises(RuntimeError):
                self.update(2)
        self.assertTrue(dev.PENDING.exists())
        with self.assertRaisesRegex(RuntimeError, 'Interrupted'):
            self.invoke('status')
        self.invoke('recover')
        self.invoke('recover')
        self.assertEqual(self.releases(), ['00000001'])
        self.assertFalse(dev.PENDING.exists())

    def test_interruption_after_commit_keeps_accepted_version(self):
        with patch.object(dev, 'finish', side_effect=InterruptedError):
            with self.assertRaises(InterruptedError):
                self.update(2)
        self.invoke('recover')
        self.assertEqual(self.restarts(), ['backend'])
        self.assertEqual(dev.read(dev.STATE)['backend']['current']['job_id'], f'{2:032x}')
        self.assertEqual(self.releases(), ['00000001', '00000002'])

    def test_stale_request_and_disk_pressure(self):
        with self.assertRaisesRegex(RuntimeError, 'changed during build'):
            self.invoke('update', 'backend', '0'*64, *self.build(2))
        dev.shutil.disk_usage.return_value.free = 1024
        with self.assertRaisesRegex(RuntimeError, 'Insufficient space'):
            self.update(3)
        self.assertEqual(self.restarts(), [])
        self.assertEqual(self.releases(), ['00000001'])

    def test_protected_and_referenced_versions_are_kept(self):
        state = dev.read(dev.STATE)
        state['backend']['protected'] = [state['backend']['current']['name']]
        dev.save(dev.STATE, state)
        for i in (2, 3):
            self.update(i)
        self.unused.return_value = False
        self.update(4)
        self.assertEqual(len(self.releases()), 4)
        self.assertEqual({dev.read(p)['cleanup'] for p in dev.ARCHIVE.glob('*/switch.json')},
                         {'none', 'retained-protected', 'retained-reference-check'})

    def test_bad_source_or_receipt_never_switches(self):
        for i, (field, wrong) in enumerate([('sha256', 'a'*64), ('scope', 'web-admin'),
                                           ('project', 'other'), ('job_id', 'f'*32),
                                           ('artifacts', []), ('destination', '/other')], 2):
            with self.subTest(field=field):
                args = self.build(i)
                receipt = Path(args[0])/dev.RECEIPT
                dev.save(receipt, dict(dev.read(receipt), **{field: wrong}))
                with self.assertRaises(RuntimeError):
                    self.invoke('update', 'backend', dev.file_sha(dev.STATE), *args)
                self.assertTrue(receipt.exists())
        self.assertEqual(self.restarts(), [])

    def test_distinct_legacy_inputs_reported_but_not_rewritten(self):
        state = dev.read(dev.STATE)
        old = state['backend']['current']
        state['backend']['current'] = {k: old[k] for k in ('name', 'id', 'digest')}
        dev.save(dev.STATE, state)
        receipt = dev.release('backend', old['name'])/dev.RECEIPT
        dev.save(receipt, dict(dev.read(receipt), sha256='a'*64))
        with redirect_stdout(io.StringIO()) as out:
            self.invoke('status', '--json')
        self.assertEqual(json.loads(out.getvalue())['backend']['current']['provenance'],
                         'legacy-distinct-input')
        self.assertEqual(dev.read(receipt)['sha256'], 'a'*64)

    def test_bad_checksums_extra_files_and_external_links(self):
        for i, what in enumerate(('checksum', 'extra', 'symlink', 'hardlink'), 2):
            with self.subTest(what=what):
                args = self.build(i)
                src = Path(args[0])
                if what == 'checksum':
                    (src/'powerx').write_bytes(b'corrupt')
                elif what == 'extra':
                    (src/'private.env').touch()
                elif what == 'symlink':
                    (src/'link').symlink_to(dev.STATE)
                else:
                    os.link(dev.STATE, src/'link')
                with self.assertRaises((RuntimeError, subprocess.CalledProcessError)):
                    self.invoke('update', 'backend', dev.file_sha(dev.STATE), *args)
        self.assertEqual(self.restarts(), [])

    def test_changed_previous_version_and_missing_previous(self):
        with self.assertRaisesRegex(RuntimeError, 'No previous'):
            self.invoke('rollback', 'backend', dev.file_sha(dev.STATE))
        self.update(2)
        previous = dev.read(dev.STATE)['backend']['previous']
        (dev.release('backend', previous['name'])/'powerx').unlink()
        with self.assertRaises(RuntimeError):
            self.invoke('rollback', 'backend', dev.file_sha(dev.STATE))
        self.assertEqual(self.restarts(), ['backend'])


    def test_collision_does_not_overwrite_an_existing_release(self):
        args = self.build(2)
        _, target, _ = dev.prepare('backend', *args)
        target.mkdir()
        (target/'protected').write_text('keep')
        with self.assertRaisesRegex(RuntimeError, 'already exists'):
            self.invoke('update', 'backend', dev.file_sha(dev.STATE), *args)
        self.assertEqual((target/'protected').read_text(), 'keep')
        self.assertEqual(self.restarts(), [])

    def test_lock_and_interruption_before_rename(self):
        with (dev.ROOT/'.switch.lock').open('rb') as lock:
            dev.fcntl.flock(lock, dev.fcntl.LOCK_EX)
            with self.assertRaises(BlockingIOError):
                self.invoke('status')
        with patch.object(Path, 'rename', side_effect=InterruptedError):
            with self.assertRaises(InterruptedError):
                self.update(2)
        self.assertEqual(self.restarts(), [])
        self.assertEqual(self.releases(), ['00000001'])
        self.assertFalse(dev.PENDING.exists())

    def test_missing_job_and_changed_binary_rejected(self):
        args = self.build(2)
        with self.assertRaisesRegex(RuntimeError, 'Invalid job id'):
            self.invoke('update', 'backend', dev.file_sha(dev.STATE), *args[:2], '')
        path = Path(args[0])
        binary = path/'powerx'
        binary.write_bytes(binary.read_bytes().replace(b'working@', b'unknown@'))
        with self.assertRaisesRegex(RuntimeError, 'Embedded identity'):
            dev.verify_manifest(path, 'backend', {'powerx': dev.file_sha(binary)})
        self.assertEqual(self.restarts(), [])


    def test_runtime_rename_round_trip_keeps_artifacts_and_rollback_slots(self):
        # Rehearse directory changes on this case's synthetic files only. The
        # production switcher never creates or renames either runtime root.
        self.update(2)
        self.update(3, 'web-admin')
        clients = {svc: Registry(self, svc) for svc in dev.COMPONENTS}
        protected = dev.read(dev.STATE)['backend']['previous']['name']
        dev.save(dev.ROOT/'protected.json', {'backend': [protected]})
        for svc in clients:
            self.invoke('sync', svc)
        baseline = dev.STATE.read_bytes()
        client_stats = {svc: dev.client_path(svc).stat() for svc in clients}
        draft = dev.ROOT/'state/tmp/fixture'
        draft.parent.mkdir(parents=True)
        draft.write_bytes(b'preserve me')
        original = self.project
        alternate = 'powerx' if original == 'powerx-home' else 'powerx-home'

        def identity():
            paths = [dev.ROOT, dev.ROOT/'.switch.lock', dev.ROOT/'protected.json',
                     dev.ROOT/'state/tmp/fixture']
            for component in dev.COMPONENTS:
                releases = dev.ROOT/'dev'/component/'releases'
                paths.extend([dev.report_dir(component), releases, *releases.iterdir()])
            return {str(p.relative_to(dev.ROOT)): (p.stat().st_dev, p.stat().st_ino, p.stat().st_uid,
                                                  dev.file_sha(p) if p.is_file() else None) for p in paths}

        def associations():
            return {(svc, name): (r['resource_id'], r['origin'])
                    for svc, cli in clients.items() for name, r in cli.rows.items()}

        before = identity()
        expected = associations()
        self.assertEqual(len(expected), 4)
        self.docker.clear()
        for project in (alternate, original):
            new = dev.ROOT.rename(dev.RUNTIME/project)
            # No fallback to the other installation, even with an identical state digest.
            with self.assertRaisesRegex(RuntimeError, 'installed PowerX'):
                self.invoke('rollback', 'backend', digest(baseline))
            for name, path in dict(ROOT=new, STATE=new/'versions.json', PENDING=new/'pending.json').items():
                self.enterContext(patch.object(dev, name, path))
            with self.assertRaisesRegex(RuntimeError, 'instance path'):
                self.invoke('status')
            instance = self.instance.parent.parent.rename(dev.STANDALONE/project)/'instances'/self.instance.name
            self.instance = instance.rename(instance.parent/dev.INSTANCES[project])
            dev.save(self.instance/'instance.json', dict(app='powerx', project=project, enabled=True))
            (new/'instance.path').write_text(str(self.instance)+'\n')
            for svc, cli in clients.items():  # Simulate only XDocker's version path rebind.
                for name, row in cli.rows.items():
                    row['path'] = str(new/'dev'/svc/'releases'/name)
            self.invoke('status')
            self.assertEqual(identity(), before)
            self.assertEqual(dev.STATE.read_bytes(), baseline)
            for svc, cli in clients.items():
                self.assertTrue(os.path.samestat(client_stats[svc], dev.client_path(svc).stat()))
                self.invoke('sync', svc)
                self.assertEqual(cli.refs['protected'], [protected] if svc == 'backend' else [])
                self.assertFalse(list(dev.report_dir(svc).iterdir()))
                self.invoke('rollback', svc, dev.file_sha(dev.STATE))
                self.invoke('rollback', svc, dev.file_sha(dev.STATE))
                self.assertEqual(dev.STATE.read_bytes(), baseline)
            self.assertEqual(identity(), before)
            self.assertEqual(associations(), expected)
            self.assertFalse(dev.PENDING.exists())
        self.assertEqual(self.restarts(), ['backend', 'backend', 'web-admin', 'web-admin']*2)

    def test_installation_identity_and_status(self):
        with redirect_stdout(io.StringIO()) as out:
            self.invoke('status', '--json')
        info = json.loads(out.getvalue())
        self.assertEqual(info['runtime_root'], str(dev.ROOT))
        self.assertEqual(info['compose_project'], self.project)
        self.assertEqual(info['instance'], self.instance.name)
        self.assertEqual(dev.report_dir('backend'), dev.ROOT/'artifact-backend')
        self.assertEqual(dev.client_path('web-admin').name, 'artifact-PowerX-dev-web-admin.json')
        self.assertFalse(self.restarts())

    def test_conflicting_roots_block_every_operation_and_keep_evidence(self):
        other = 'powerx' if self.project == 'powerx-home' else 'powerx-home'
        alternate = dev.RUNTIME/other
        alternate.symlink_to(self.base/'missing')
        marker = dev.report_dir('backend')
        marker.mkdir(mode=0o700)
        (marker/'pending-proof').write_text('keep')
        before = dev.STATE.read_bytes()
        for args in [('status',), ('update', 'backend', '0'*64), ('rollback', 'web-admin', '0'*64),
                     ('restore', 'backend', '0'*64), ('recover',), ('sync', 'backend')]:
            with self.subTest(args=args), self.assertRaisesRegex(RuntimeError, 'exactly one PowerX'):
                self.invoke(*args)
        self.assertEqual(dev.STATE.read_bytes(), before)
        self.assertEqual((marker/'pending-proof').read_text(), 'keep')
        self.assertEqual(list(dev.ARCHIVE.iterdir()), [])
        self.assertFalse(self.restarts())

    def test_wrong_instance_does_not_touch_pending_or_report(self):
        dev.save(dev.PENDING, {'component': 'backend', 'not_a_real_tx': True})
        before = dev.PENDING.read_bytes()
        (dev.ROOT/'instance.path').write_text(str(self.instance.parent/'other'))
        with self.assertRaisesRegex(RuntimeError, 'instance path'):
            self.invoke('recover')
        self.assertEqual(dev.PENDING.read_bytes(), before)
        dev.PENDING.unlink()
        with self.assertRaisesRegex(RuntimeError, 'instance path'):
            self.invoke('sync', 'web-admin')
        self.assertFalse(dev.report_dir('web-admin').exists())
        self.assertFalse(self.restarts())

    def test_replay_rejects_rebound_client_before_writing(self):
        cli = Registry(self, 'backend')
        cli.failures['sync'] = ['timeout']
        with self.assertRaisesRegex(RuntimeError, 'Retry only'):
            self.update(2)
        marker, = dev.report_dir('backend').iterdir()
        original = marker.read_bytes()
        request = cli.changes()[0]
        cli.failures['status'] = ['wrong-root']
        with self.assertRaisesRegex(RuntimeError, 'Retry only'):
            self.invoke('sync', 'backend')
        self.assertEqual(cli.changes(), [request])
        self.assertEqual(marker.read_bytes(), original)
        self.invoke('sync', 'backend')
        self.assertEqual(cli.changes()[1], request)
        self.assertFalse(marker.exists())

    def test_manual_sync_stops_before_marking_a_stale_binding(self):
        cli = Registry(self, 'backend')
        folder = dev.report_dir('backend')
        folder.mkdir(mode=0o700)
        cli.failures['status'] = ['wrong-root']
        with self.assertRaisesRegex(RuntimeError, 'Wrong artifact root'):
            self.invoke('sync', 'backend')
        self.assertFalse(cli.changes())
        self.assertEqual(list(folder.iterdir()), [])
        self.assertEqual(list(dev.ARCHIVE.iterdir()), [])

    def test_rejects_an_unsafe_report_directory(self):
        folder = dev.report_dir('web-admin')
        folder.mkdir()
        folder.chmod(0o755)
        with self.assertRaisesRegex(RuntimeError, 'Unsafe artifact report'):
            self.invoke('status')
        folder.chmod(0o700)
        self.invoke('status')

    def test_wrong_artifact_scope_or_root_is_rejected(self):
        cli = Registry(self, 'backend')
        for wrong in ['wrong-project', 'wrong-instance', 'wrong-root']:
            cli.failures['status'] = [wrong]
            with self.subTest(wrong=wrong), self.assertRaisesRegex(RuntimeError, 'artifact'):
                dev.artifact_cli('backend', dict(action='status'))
        self.assertFalse(cli.changes())


class DefaultHomeSwitchTest(HomeSwitchTest):
    """Run the same slot, restore, interrupted transaction and reporting tests on both layouts."""
    project = 'powerx'


class PluginHealthTest(unittest.TestCase):
    def setUp(self):
        self.enterContext(patch.object(dev, 'containers', {'backend': {'Id': 'test'}}, create=True))
        self.enterContext(patch.object(dev, 'read', return_value={'base': 'v1'}))
        self.probe = self.enterContext(patch.object(dev, 'run'))
        self.grants = self.enterContext(patch.object(dev, 'enabled_plugins', return_value=['base', 'crm']))
        self.current = {k: dict(version='v1', revision=str(dev.uuid.uuid4())) for k in self.grants.return_value}
        self.seen = [['base', 'plugin'], ['base', 'node'], ['crm', 'Plugin'], ['crm', 'node']]

    def test_new_plugin_requires_grant_and_both_processes(self):
        self.probe.return_value = json.dumps([self.current, self.seen])
        self.assertEqual(dev.plugin_health(), self.current)
        self.grants.return_value = ['base']
        with self.assertRaisesRegex(RuntimeError, 'grants.*crm'):
            dev.plugin_health()
        self.grants.return_value = ['base', 'crm']
        for bad in (self.seen[:-1], self.seen + [['crm', 'plugin']], self.seen + [['other', 'node']]):
            self.probe.return_value = json.dumps([self.current, bad])
            with self.assertRaisesRegex(RuntimeError, 'plugin process'):
                dev.plugin_health()

    def test_missing_changed_or_invalid_registration(self):
        for changed in ({}, {'base': {'version': 'v2'}}):
            self.probe.return_value = json.dumps([changed, self.seen])
            with self.assertRaisesRegex(RuntimeError, 'registration changed.*base'):
                dev.plugin_health()
        self.probe.return_value = json.dumps([{'base': self.current['base']}, self.seen[:2]])
        with self.assertRaisesRegex(RuntimeError, 'grants.*crm'):
            dev.plugin_health()
        self.probe.return_value = json.dumps([self.current, self.seen])
        snapshot = dev.plugin_health()
        self.current['crm']['revision'] = str(dev.uuid.uuid4())
        self.probe.return_value = json.dumps([self.current, self.seen])
        with self.assertRaisesRegex(RuntimeError, 'Plugins changed'):
            dev.check_plugins(snapshot)


class LayoutTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name).resolve()
        self.enterContext(patch.object(dev, 'RUNTIME', self.base/'runtime'))
        self.enterContext(patch.object(dev, 'STANDALONE', self.base/'standalone'))

    def mount(self, project):
        root, instance = make_layout(self.base, project)
        self.enterContext(patch.object(dev, 'ROOT', root))
        self.assertEqual(dev.installed_tool(), root/'home_dev.py')
        self.assertEqual(dev.check_layout(), instance)
        return root, instance

    def test_no_root_or_both_roots(self):
        with self.assertRaisesRegex(RuntimeError, 'exactly one'):
            dev.installed_tool()
        self.mount('powerx')
        make_layout(self.base, 'powerx-home')
        with self.assertRaisesRegex(RuntimeError, 'exactly one'):
            dev.installed_tool()

    def test_redirects_and_second_instance_are_rejected(self):
        root, instance = self.mount('powerx')
        second = instance.parent/'test'
        second.mkdir()
        with self.assertRaisesRegex(RuntimeError, 'one PowerX instance'):
            dev.check_layout()
        second.rmdir()
        for src in [root/'home_dev.py', root/'instance.path', instance/'instance.json', instance, root]:
            actual = src.with_name('original')
            src.rename(actual)
            src.symlink_to(actual)
            try:
                with self.subTest(src=src), self.assertRaises(RuntimeError):
                    dev.check_layout()
            finally:
                src.unlink()
                actual.rename(src)
        root.chmod(0o755)
        with self.assertRaisesRegex(RuntimeError, 'Unsafe'):
            dev.installed_tool()

    def test_rejects_disabled_or_mismatched_registration(self):
        _, instance = self.mount('powerx')
        for key, value in [('enabled', False), ('project', 'powerx-home'), ('app', 'unrelated')]:
            record = dict(app='powerx', project='powerx', enabled=True)
            record[key] = value
            dev.save(instance/'instance.json', record)
            with self.subTest(key=key), self.assertRaisesRegex(RuntimeError, 'registration'):
                dev.check_layout()

    def inspect(self, project):
        root, instance = self.mount(project)
        compose = dev.STANDALONE/project/'apps/powerx/compose.yml'
        data = dev.STANDALONE/project/'data/instances'/instance.name
        services = ['backend', 'web-admin', 'gateway', 'postgres', 'redis']
        (root/'containers.lock').write_text(''.join(f'{s} id-{s}\n' for s in services))
        containers = []
        for svc in services:
            labels = {'com.docker.compose.project': project, 'com.docker.compose.service': svc,
                      'com.docker.compose.project.working_dir': str(instance),
                      'com.docker.compose.project.config_files': str(compose)}
            config = dict(Labels=labels, Env=['POWERX_ENV=dev', 'POWERX_UPGRADE_MODE=0'])
            host = dict(PortBindings={'80/tcp': [{'HostIp': '127.0.0.1', 'HostPort': '18084'}]})
            mounts = []
            if svc in dev.COMPONENTS:
                mounts.append(dict(Type='bind', Source=str(root/'dev'/svc), Destination='/opt/powerx-dev', RW=False))
            if svc == 'backend':
                mounts.append(dict(Type='bind', Source=str(root/'state/app/backend/logs'),
                                   Destination='/app/backend/logs', RW=True))
                mounts.append(dict(Type='bind', Source=str(instance/'config'), Destination='/etc/powerx', RW=True))
            if svc == 'postgres':
                mounts.append(dict(Type='bind', Source=str(data/'postgres'),
                                   Destination='/var/lib/postgresql/data', RW=True))
            containers.append(dict(Id='id-'+svc, Config=config, HostConfig=host, Mounts=mounts))

        def inspect(*args):
            if args[0] == 'sha256sum':
                self.assertEqual(args, ('sha256sum', '--quiet', '-c', 'files.lock'))
                return ''
            self.assertEqual(args, ('docker', 'inspect', *['id-'+s for s in services]))
            return json.dumps(containers)

        def pin():
            dev.save(root/'mounts.json', {svc: sorted([m['Source'], m['Destination'], m['RW']]
                                                      for m in c['Mounts'])
                                         for svc, c in zip(services, containers)})
        self.enterContext(patch.object(dev, 'run', side_effect=inspect))
        pin()
        self.assertEqual(set(dev.inspect_instance(instance)), set(services))
        backend = containers[0]
        labels = backend['Config']['Labels']
        other = 'powerx-home' if project == 'powerx' else 'powerx'
        for key in ['project', 'project.working_dir', 'project.config_files']:
            field = 'com.docker.compose.'+key
            saved = labels[field]
            labels[field] = other
            with self.subTest(field=field), self.assertRaisesRegex(RuntimeError, 'Wrong instance'):
                dev.inspect_instance(instance)
            labels[field] = saved
        for m, source in [(backend['Mounts'][1], dev.RUNTIME/other/'state/app/backend/logs'),
                          (backend['Mounts'][2], dev.STANDALONE/other/'instances/default/config'),
                          (containers[3]['Mounts'][0], data.parent/'wrong/postgres')]:
            saved = m['Source']
            m['Source'] = str(source)
            pin()  # Even matching pin files cannot authorize mixed roots.
            with self.subTest(source=source), self.assertRaisesRegex(RuntimeError, 'Foreign PowerX'):
                dev.inspect_instance(instance)
            m['Source'] = saved
        pin()
        backend['Mounts'][0]['RW'] = True
        with self.assertRaisesRegex(RuntimeError, 'Wrong mount'):
            dev.inspect_instance(instance)

    def test_legacy_compose(self):
        self.inspect('powerx-home')

    def test_default_compose(self):
        self.inspect('powerx')

    def test_recovery_unit_selects_only_a_single_installation(self):
        unit = Path(__file__).with_name('powerx-dev-recover.service').read_text()
        self.assertEqual(set(line for line in unit.splitlines() if line.startswith('ConditionPathExists=')),
                         {f'ConditionPathExists=|/data/runtime/{name}/pending.json' for name in dev.INSTANCES})
        command = unit.replace('\\\n', ' ').split('ExecStart=:', 1)[1].splitlines()[0]
        self.assertIn('/data/runtime/powerx-home', command)
        # systemd expands %% to a literal percent; the ':' prefix leaves shell variables alone.
        command = shlex.split(command.replace('%%', '%').replace('/data/runtime/', str(dev.RUNTIME)+'/'))
        self.assertEqual(command[:2], ['/bin/bash', '-euc'])

        def recover(code, root=None):
            proc = subprocess.run(command, text=True, capture_output=True, timeout=5)
            self.assertEqual(proc.returncode, code, proc.stderr)
            if root:
                self.assertEqual(json.loads(proc.stdout), [str(root/'home_dev.py'), 'recover'])
            else:
                self.assertEqual(proc.stdout, '')

        recover(78)
        root, _ = self.mount('powerx-home')
        (root/'home_dev.py').write_text('import json,sys\nprint(json.dumps(sys.argv))\n')
        dev.save(root/'pending.json', {'preserve': True})
        recover(0, root)
        new = root.rename(dev.RUNTIME/'powerx')
        recover(0, new)
        root.mkdir()
        recover(78)
        root.rmdir()
        new.rename(root)
        recover(0, root)
        self.assertEqual(dev.read(root/'pending.json'), {'preserve': True})
        (root/'home_dev.py').chmod(0o664)
        recover(78)
        (root/'home_dev.py').chmod(0o600)
        (root/'home_dev.py').rename(root/'unsafe')
        (root/'home_dev.py').symlink_to(root/'unsafe')
        recover(78)


class LauncherTest(unittest.TestCase):
    """Exercise the Home checkout and reject direct runs on other machines."""
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name)
        self.bin = self.home/'.local/bin'
        self.bin.mkdir(parents=True)
        # Exercise real selector and checksum logic without touching either Home root.
        self.root = self.home/'checkout'
        source = Path(__file__).resolve().parent
        scripts = self.root/'scripts/dev'
        scripts.mkdir(parents=True)
        shutil.copyfile(source/'home.sh', scripts/'home.sh')
        self.tool_source = scripts/'home_dev.py'
        program = (source/'home_dev.py').read_text().replace(
            "Path('/data/runtime')", f"Path({str(self.home/'runtime')!r})").replace(
            "CLIENT_DIR = Path.home()/'.config/xdocker'", f"CLIENT_DIR = Path({str(self.home/'node')!r})")
        self.checkout = self.home/'tools'
        self.checkout.mkdir()
        self.node = self.home/'node'
        self.node.mkdir()
        self.build_root = self.home/'build root'
        self.build_root.mkdir(mode=0o700)
        self.client = dict(default='home', nodes={
            'home': dict(hostname=dev.socket.gethostname(), local=True, checkout=str(self.checkout)),
            'remote': dict(hostname='other', ssh='remote', checkout=str(self.checkout)),
        })
        dev.save(self.node/'build.json', self.client)
        dev.save(self.node/'build-node.json', {'state': str(self.home/'state'), 'runtime': str(self.build_root)})
        self.tool_source.write_text(program)
        self.runtime, self.instance = make_layout(self.home, 'powerx-home')
        self.tool = self.runtime/'home_dev.py'
        shutil.copyfile(self.tool_source, self.tool)
        self.calls = self.home/'calls'
        self.env = dict(HOME=str(self.home), PATH=f'{self.bin}:/usr/bin:/bin',
                        CORE=str(self.root),
                        STATE='1'*64, PLUGINS='3'*64, SUM='2'*64, RESULT='0')
        self.stub('git', 'echo "$CORE"')
        self.stub('uname', 'echo Linux')
        self.stub('hostname', 'echo ' + shlex.quote(dev.socket.gethostname()))
        self.stub('ssh', 'exit 77')
        self.stub('python3', 'echo "$@" >> "$HOME/calls"; echo "state_sha256 $STATE"; echo "plugins_sha256 $PLUGINS"')
        self.stub('systemd-run', 'echo "$@" >> "$HOME/calls"')
        self.stub('powerx-build', """
if [ -n "$RENAME_RUNTIME" ]; then mv "$HOME/runtime/powerx-home" "$HOME/runtime/powerx"; fi
echo "$@" >> "$HOME/calls"
echo 'XDocker task {"project": "PowerX", "job_id": "0123456789abcdef0123456789abcdef"}'
if [ -n "$RESOURCE" ]; then echo "$RESOURCE" >&2; fi
echo "XDocker artifacts: $HOME/build root/artifacts-0123abcd"
if [ -n "$LEGACY" ]; then echo "Home artifacts: $HOME/build root/artifacts-0123abcd"; fi
if [ -n "$DRIFT" ]; then mv "$HOME/node/build-node.json" "$HOME/node/away"; fi
echo "$SUM  SHA256SUMS"
if [ -n "$DUP" ]; then echo 'Home artifacts: /other/artifacts-aaaaaaaa'; fi
exit "$RESULT"
""")

    def stub(self, name, body):
        path = self.bin/name
        path.write_text('#!/bin/sh\n' + body + '\n')
        path.chmod(0o700)

    def launch(self, *args, code=0):
        self.calls.unlink(missing_ok=True)
        proc = subprocess.run(['bash', 'scripts/dev/home.sh', *args], env=self.env,
                              cwd=self.root, text=True, capture_output=True, timeout=10)
        self.assertEqual(proc.returncode, code, proc.stdout + proc.stderr)
        if not self.calls.exists():
            return ''
        return dev.re.sub(r' --binding [a-z0-9.-]+ [0-9a-f]{64}', '', self.calls.read_text())

    def test_target_lookup_and_drift(self):
        self.assertFalse(self.launch('--target', 'remote', 'status', code=1))
        self.assertFalse(self.launch('--target', 'missing', 'status', code=1))
        self.assertFalse(self.launch('--target', '../bad', 'status', code=2))
        self.client['nodes']['office'] = self.client['nodes'].pop('home')
        self.client['default'] = 'remote'
        dev.save(self.node/'build.json', self.client)
        self.assertFalse(self.launch('status', code=1))
        self.env['LEGACY'] = 'yes'
        calls = self.launch('--target', 'office', 'update', 'backend')
        self.assertIn('--target office dev-build', calls)
        self.assertIn('--unit=powerx-dev-switch', calls)
        self.env['DRIFT'] = 'yes'
        calls = self.launch('--target', 'office', 'update', 'backend', code=1)
        self.assertNotIn('--unit=', calls)

    def test_wrong_node_or_unsafe_configuration(self):
        self.client['nodes']['home']['hostname'] = 'other.invalid'
        dev.save(self.node/'build.json', self.client)
        self.assertFalse(self.launch('status', code=1))
        self.client['nodes']['home']['hostname'] = dev.socket.gethostname()
        dev.save(self.node/'build.json', self.client)
        (self.node/'build-node.json').chmod(0o666)
        self.assertFalse(self.launch('status', code=1))
        (self.node/'build-node.json').chmod(0o600)
        self.build_root.chmod(0o755)
        self.assertFalse(self.launch('status', code=1))

    def test_recovery_pins_unique_local_node(self):
        for attr in ['BUILD', 'TARGET', 'HOST', 'STANDALONE', 'RESOURCE_CLI']:
            self.enterContext(patch.object(dev, attr, None))
        self.enterContext(patch.object(dev, 'CLIENT_DIR', self.node))
        self.enterContext(patch.object(dev, 'PENDING', self.home/'pending.json'))
        self.client['default'] = 'remote'
        dev.save(self.node/'build.json', self.client)
        with patch.object(dev, 'main') as run:
            dev.dispatch(['recover'])
            run.assert_called_once_with(['recover'])
            self.assertEqual(dev.BUILD, self.build_root)
            self.assertEqual(dev.TARGET, 'home')
            self.assertEqual(dev.RESOURCE_CLI, str(self.checkout/'scripts/xdocker-resource'))
            with self.assertRaisesRegex(RuntimeError, 'target changed'):
                dev.dispatch(['--binding', 'home', 'stale', 'status'])
            self.client['nodes']['desk'] = self.client['nodes']['home']
            dev.save(self.node/'build.json', self.client)
            with self.assertRaisesRegex(RuntimeError, 'unique local'):
                dev.dispatch(['recover'])
            self.assertFalse(self.launch('--target', 'home', 'status', code=1))
            dev.save(dev.PENDING, dict(node=dev.binding()))
            (self.node/'build.json').unlink()
            (self.node/'build-node.json').unlink()
            dev.dispatch(['recover'])
            self.assertEqual(run.call_count, 2)
            dev.save(dev.PENDING, dict(node=dict(dev.binding(), hostname='wrong.invalid')))
            with self.assertRaisesRegex(RuntimeError, 'Wrong host'):
                dev.dispatch(['recover'])

    def test_dispatch_binds_plugin_snapshot_without_changing_restore_arguments(self):
        for attr in ['BUILD', 'TARGET', 'HOST', 'STANDALONE', 'RESOURCE_CLI']:
            self.enterContext(patch.object(dev, attr, None))
        self.enterContext(patch.object(dev, 'CLIENT_DIR', self.node))
        bound = ['--binding', 'home', dev.bind_target('home')]
        action = ['restore', 'backend', 'a'*64]
        baseline = ['b'*64, 'archive']
        with patch.object(dev, 'main') as run:
            with self.assertRaisesRegex(RuntimeError, 'Missing plugin snapshot'):
                dev.dispatch(bound + action + ['bad'] + baseline)
            run.assert_not_called()
            dev.dispatch(bound + action + ['c'*64] + baseline)
            run.assert_called_once_with(action + baseline, plugins_sha256='c'*64)

    def test_unsafe_installed_copy_is_not_executed(self):
        self.tool.chmod(0o644)
        self.assertFalse(self.launch('status', code=1))
        self.tool.unlink()
        self.tool.symlink_to(self.tool_source)
        self.assertFalse(self.launch('rollback', 'backend', code=1))

    def test_new_root_and_reverse_move(self):
        new = self.runtime.rename(self.home/'runtime/powerx')
        calls = self.launch('status', '--json')
        self.assertEqual(calls.splitlines(), [f'-IB {new}/home_dev.py status --json'])
        self.assertIn(f'{new}/home_dev.py rollback backend', self.launch('rollback', 'backend'))
        self.runtime.mkdir()
        self.assertFalse(self.launch('update', 'backend', code=1))
        self.runtime.rmdir()
        new.rename(self.runtime)
        self.assertIn(f'{self.tool} sync backend', self.launch('sync', 'backend'))

    def test_changed_runtime_during_build_does_not_switch(self):
        self.env['RENAME_RUNTIME'] = 'yes'
        calls = self.launch('update', 'backend', code=1)
        self.assertIn('dev-build', calls)
        self.assertNotIn('--unit=', calls)

    def test_update_and_rollback(self):
        calls = self.launch('update', 'web-admin')
        self.assertEqual(calls.count('dev-web-build'), 1)
        self.assertIn('update web-admin ' + '1'*64 + ' ' + '3'*64 + f' {self.build_root}/artifacts-0123abcd '
                      + '2'*64 + ' 0123456789abcdef0123456789abcdef', calls)
        calls = self.launch('rollback', 'backend')
        self.assertIn('rollback backend ' + '1'*64, calls)
        self.assertNotIn('dev-build', calls)

    def test_rejects_direct_mac_and_unregistered_linux(self):
        self.stub('hostname', 'echo other-host')
        self.assertFalse(self.launch('update', 'web-admin', code=78))
        self.stub('uname', 'echo Darwin')
        self.stub('hostname', 'echo ' + shlex.quote(dev.socket.gethostname()))
        self.assertFalse(self.launch('update', 'backend', code=78))

    def test_status_never_builds_or_schedules(self):
        calls = self.launch('status', '--json')
        self.assertEqual(calls.splitlines(), [f'-IB {self.tool} status --json'])
        self.assertFalse(self.launch('status', '--json;bad', code=2))
        self.tool.write_text('different installed version')
        self.assertFalse(self.launch('status', code=1))

    def test_artifact_sync_and_optional_resource(self):
        calls = self.launch('sync', 'web-admin')
        self.assertEqual(calls.splitlines(), [f'-IB {self.tool} sync web-admin'])
        self.assertFalse(self.launch('sync', 'backend;bad', code=2))
        key = 'XDocker artifact resource: ' + 'a'*32
        self.env['RESOURCE'] = key
        self.assertIn('0123456789abcdef0123456789abcdef ' + 'a'*32, self.launch('update', 'backend'))
        for invalid in (key + '\n' + key, key + ';bad', key[:-1]):
            self.env['RESOURCE'] = invalid
            self.assertNotIn('--unit=', self.launch('update', 'backend', code=1))

    def test_restore_arguments_never_start_a_build_or_pass_shell_text(self):
        tx = '20261220-120000-dev-' + 'a'*32
        calls = self.launch('restore', 'web-admin', 'b'*64, tx, tx[:-1] + 'c')
        self.assertIn('restore web-admin ' + '1'*64 + ' ' + '3'*64 + ' ' + 'b'*64 + ' ' + tx + ' ' + tx[:-1] + 'c', calls)
        self.assertNotIn('dev-web-build', calls)
        calls = self.launch('restore', 'backend', 'b'*64, tx)
        self.assertIn('restore backend ' + '1'*64 + ' ' + '3'*64 + ' ' + 'b'*64 + ' ' + tx, calls)
        self.assertNotIn('dev-build', calls)
        for args in [('postgres', 'b'*64, tx), ('web-admin', 'b'*63, tx),
                     ('web-admin', 'b'*64, tx + ';bad'), ('web-admin', 'b'*64)]:
            self.assertFalse(self.launch('restore', *args, code=2))

    def test_no_build_without_plugin_digest(self):
        self.env['PLUGINS'] = ''
        calls = self.launch('update', 'backend', code=1)
        self.assertNotIn('dev-build', calls)
        self.assertNotIn('--unit=', calls)

    def test_no_switch_after_build_failure_or_ambiguous_receipt(self):
        self.env['RESULT'] = '125'
        self.assertNotIn('--unit=', self.launch('update', 'backend', code=125))
        self.env.update(RESULT='0', DUP='yes')
        self.assertNotIn('--unit=', self.launch('update', 'backend', code=1))


class RetentionTest(unittest.TestCase):
    def test_open_files_mounts_and_unit_references_block_cleanup(self):
        path = Path('/private/version')
        clear = Mock(stdout='', stderr='', returncode=1)
        busy = Mock(stdout='123', stderr='', returncode=0)
        for probe, replies, expected in [
            (busy, [], False),
            (clear, ['id', '[{"Source":"/private/version/data"}]'], False),
            (clear, ['id', '[]', 'ExecStart=/private/version/app'], False),
            (clear, ['id', '[]', 'ExecStart=/other'], True),
        ]:
            with self.subTest(replies=replies), patch.object(dev.subprocess, 'run', return_value=probe), \
                 patch.object(dev, 'run', side_effect=replies):
                self.assertEqual(dev.unreferenced(path), expected)
