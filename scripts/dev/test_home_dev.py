"""Exercise the real release files and transaction logic, never a live service."""
from contextlib import redirect_stderr, redirect_stdout
import fcntl
import hashlib
import io
import json
import os
from pathlib import Path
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
        dev.CLIENT_DIR.mkdir(mode=0o700)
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
        if args[0] != dev.RESOURCE_CLI:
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


class HomeSwitchTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name).resolve()
        for name, path in dict(ROOT=root, STATE=root/'versions.json', PENDING=root/'pending.json',
                               BUILD=root/'build', ARCHIVE=root/'archive', CLIENT_DIR=root/'clients').items():
            self.enterContext(patch.object(dev, name, path))
        dev.BUILD.mkdir()
        dev.ARCHIVE.mkdir()
        (root/'.switch.lock').touch()
        self.enterContext(patch.object(dev.socket, 'gethostname', return_value='home-pc-ubuntu'))
        self.enterContext(patch.object(dev.shutil, 'disk_usage', return_value=Mock(free=50*1024**3)))
        self.enterContext(patch.object(dev, 'inspect_instance', return_value={
            s: {'Id': s} for s in dev.COMPONENTS}))
        self.healthy = self.enterContext(patch.object(dev, 'healthy'))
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
            dev.main(list(args))
        finally:
            os.umask(original)

    def update(self, i, svc='backend', **kw):
        self.invoke('update', svc, dev.file_sha(dev.STATE), *self.build(i, svc, **kw))

    def releases(self, svc='backend'):
        return sorted(p.name[-8:] for p in (dev.ROOT/'dev'/svc/'releases').iterdir())

    def restarts(self):
        return [a[-1] for a in self.docker if a[1] == 'restart']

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


class LauncherTest(unittest.TestCase):
    """Exercise the Home checkout and reject direct runs on other machines."""
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name)
        self.bin = self.home/'.local/bin'
        self.bin.mkdir(parents=True)
        self.root = Path(__file__).resolve().parents[2]
        self.calls = self.home/'calls'
        self.env = dict(HOME=str(self.home), PATH=f'{self.bin}:/usr/bin:/bin',
                        CORE=str(self.root), TOOL_SHA=dev.file_sha(self.root/'scripts/dev/home_dev.py'),
                        STATE='1'*64, SUM='2'*64, RESULT='0')
        self.stub('git', 'echo "$CORE"')
        self.stub('uname', 'echo Linux')
        self.stub('hostname', 'echo home-pc-ubuntu')
        self.stub('ssh', 'exit 77')
        self.stub('sha256sum', 'echo "$TOOL_SHA  $1"')
        self.stub('python3', 'echo "$@" >> "$HOME/calls"; echo "state_sha256 $STATE"')
        self.stub('systemd-run', 'echo "$@" >> "$HOME/calls"')
        self.stub('powerx-build', """
echo "$@" >> "$HOME/calls"
echo 'XDocker task {"project": "PowerX", "job_id": "0123456789abcdef0123456789abcdef"}'
if [ -n "$RESOURCE" ]; then echo "$RESOURCE" >&2; fi
echo 'Home artifacts: /data/runtime/home-build-1000/artifacts-0123abcd'
echo "$SUM  SHA256SUMS"
if [ -n "$DUP" ]; then echo 'Home artifacts: /data/runtime/home-build-1000/artifacts-aaaaaaaa'; fi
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
        return self.calls.read_text() if self.calls.exists() else ''

    def test_update_and_rollback(self):
        calls = self.launch('update', 'web-admin')
        self.assertEqual(calls.count('dev-web-build'), 1)
        self.assertIn('update web-admin ' + '1'*64 + ' /data/runtime/home-build-1000/artifacts-0123abcd '
                      + '2'*64 + ' 0123456789abcdef0123456789abcdef', calls)
        calls = self.launch('rollback', 'backend')
        self.assertIn('rollback backend ' + '1'*64, calls)
        self.assertNotIn('dev-build', calls)

    def test_rejects_direct_mac_and_unregistered_linux(self):
        self.stub('hostname', 'echo other-host')
        self.assertFalse(self.launch('update', 'web-admin', code=78))
        self.stub('uname', 'echo Darwin')
        self.stub('hostname', 'echo home-pc-ubuntu')
        self.assertFalse(self.launch('update', 'backend', code=78))

    def test_status_never_builds_or_schedules(self):
        calls = self.launch('status', '--json')
        self.assertEqual(calls.splitlines(), ['-IB /data/runtime/powerx-home/home_dev.py status --json'])
        self.assertFalse(self.launch('status', '--json;bad', code=2))
        self.env['TOOL_SHA'] = '0'*64
        self.assertFalse(self.launch('status', code=1))

    def test_artifact_sync_and_optional_resource(self):
        calls = self.launch('sync', 'web-admin')
        self.assertEqual(calls.splitlines(), ['-IB /data/runtime/powerx-home/home_dev.py sync web-admin'])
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
        self.assertIn('restore web-admin ' + '1'*64 + ' ' + 'b'*64 + ' ' + tx + ' ' + tx[:-1] + 'c', calls)
        self.assertNotIn('dev-web-build', calls)
        calls = self.launch('restore', 'backend', 'b'*64, tx)
        self.assertIn('restore backend ' + '1'*64 + ' ' + 'b'*64 + ' ' + tx, calls)
        self.assertNotIn('dev-build', calls)
        for args in [('postgres', 'b'*64, tx), ('web-admin', 'b'*63, tx),
                     ('web-admin', 'b'*64, tx + ';bad'), ('web-admin', 'b'*64)]:
            self.assertFalse(self.launch('restore', *args, code=2))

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
