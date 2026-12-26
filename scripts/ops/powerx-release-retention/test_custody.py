import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import archive
import remote


class Custody(unittest.TestCase):
    def setUp(self):
        d = tempfile.TemporaryDirectory()
        self.addCleanup(d.cleanup)
        self.base = Path(d.name).resolve()
        self.releases = self.base/'releases'
        self.old, self.previous, self.current = (
            'prod-20261201-1423', 'prod-20261221-112000-abcd1234', 'prod-20261223-1445')
        self.plan = dict(current=self.current, previous=self.previous, protected=[], retire=[self.old, 'replace-1'],
                         plugin_id='example.plugin', installed='3.0', rollback_version='2.0',
                         rollback_dir='replace-2')
        for name in (self.current, self.previous, self.old):
            folder = self.releases/name
            (folder/'backend').mkdir(parents=True)
            (folder/'web-admin/.output').mkdir(parents=True)
            (folder/'backend/powerx').write_text('example')
            (folder/'manifest.txt').touch()
        (self.base/'backend').symlink_to(self.releases/self.current/'backend')
        self.backups = self.base/'plugins/.powerx-install-backups'
        for root, version in [(self.backups/'replace-1/previous', '1.0'),
                              (self.backups/'replace-2/previous', '2.0'),
                              (self.base/'plugins/installed/example.plugin/3.0', '3.0')]:
            root.mkdir(parents=True)
            (root/'plugin.yaml').write_text('id: example.plugin\nversion: '+version+'\n')
        os.utime(self.backups/'replace-1',(1,1))

    def select(self, k='core'):
        return remote.select(self.base,k,self.plan,'prod')

    def test_protection(self):
        self.assertEqual(self.select(),[self.releases/self.old])
        self.plan['protected']=[self.old]
        self.assertFalse(self.select())
        self.plan['protected']=[]
        (self.releases/self.old/'backend/storage').mkdir()
        self.assertFalse(self.select())
        (self.base/'backend').unlink()
        self.assertRaises(RuntimeError,self.select)

    def test_plugin(self):
        self.assertEqual(self.select('plugin'),[self.backups/'replace-1'])
        self.plan['installed']='2.0'
        self.assertRaises(RuntimeError,self.select,'plugin')
        self.plan['installed']='3.0'
        (self.backups/'replace-1/recovery.json').touch()
        for kind in ('core','plugin'):
            self.assertRaises(RuntimeError,self.select,kind)

    def test_other_plugin(self):
        (self.backups/'replace-1/previous/plugin.yaml').write_text('id: another\nversion: 1.0')
        self.assertFalse(self.select('plugin'))

    def test_live_link(self):
        p=self.releases/self.old
        (self.releases/self.previous/'dependency').symlink_to(p/'backend')
        self.assertRaises(RuntimeError,remote.link_guard,self.base,[str(p)])

    def test_archive(self):
        roots=self.select()
        rows=remote.inspect(roots,True)
        tar=self.base/'old.tar.zst'
        with tar.open('wb') as f:
            subprocess.run(['tar','--numeric-owner','-I','zstd','-cf','-','-C','/',str(roots[0]).lstrip('/')],stdout=f,check=True)
        self.assertEqual(len(archive.verify(tar,rows)),64)
        (roots[0]/'backend/powerx').write_text('changed')
        self.assertRaises(ValueError,archive.verify,tar,remote.inspect(roots,True))

    def test_only_binaries(self):
        root = self.releases/self.old
        (root/'backend/logs').mkdir()
        (root/'backend/logs/audit.log').write_text('keep')
        (root/'backend/etc').mkdir()
        (root/'backend/etc/config.yaml').touch()
        (root/'ops').symlink_to(self.releases/self.current/'web-admin')
        self.assertEqual(remote.artifacts('core',self.select()),
                         [root/'backend/powerx', root/'web-admin/.output'])

    def test_rollback_loss(self):
        (self.releases/self.previous/'backend/powerx').unlink()
        self.assertRaises(RuntimeError,self.select)

    def test_staged_recheck(self):
        root = self.releases/self.old
        rows = remote.inspect([root], True)
        staged = self.base/'stage'
        root.rename(staged)
        remote.verify_staged([(root, staged)], rows)
        (staged/'backend/powerx').write_bytes(b'changed')
        self.assertRaises(RuntimeError, remote.verify_staged, [(root, staged)], rows)
        (staged/'unexpected').touch()
        self.assertRaises(RuntimeError, remote.verify_staged, [(root, staged)], rows)

    def test_explicit_retirement_only(self):
        self.plan['retire'] = []
        self.assertFalse(self.select())
        self.assertFalse(self.select('plugin'))
        self.plan['retire'] = ['replace-1']
        (self.backups/'replace-1/previous/storage').mkdir()
        self.assertFalse(self.select('plugin'))

    def test_acceptance_record(self):
        path = self.base/'accepted'
        path.write_text(json.dumps(dict(business_verified=True, rollback_verified=True, retention=self.plan)))
        self.plan.update(evidence=str(path), evidence_sha256=hashlib.sha256(path.read_bytes()).hexdigest())
        remote.check_acceptance(self.plan, self.base)
        self.plan['protected'] = [self.old]
        self.assertRaises(RuntimeError, remote.check_acceptance, self.plan, self.base)
        self.plan['protected'] = []
        path.write_bytes(b'tampered')
        self.assertRaises(RuntimeError, remote.check_acceptance, self.plan, self.base)

    def test_acceptance_command(self):
        with tempfile.TemporaryDirectory(dir=self.base) as d:
            folder = Path(d)
            with self.assertRaises(subprocess.CalledProcessError):
                archive.accept(folder, 'core-dev', ['false'])
            self.assertRaises(ValueError, archive.accept, folder, 'core-dev', ['true'])
            archive.accept(folder, 'core-dev', ['sh', '-c', 'printf %s "$POWERX_ACCEPTANCE_GROUP" > "$POWERX_ACCEPTANCE_OUTPUT"'])
            self.assertEqual((folder/'accepted.json').read_text(), 'core-dev')
            self.assertRaises(ValueError, archive.accept, folder, 'core-dev', ['true'])

    def test_after_acceptance(self):
        self.plan.update(accepted=True, environment='prod')
        plans = {'core-prod': self.plan}
        with patch.object(archive, 'call', return_value={'roots':['/example']}) as rpc, \
             patch.object(archive, 'archive_one') as apply:
            archive.process(self.base, plans, 'core-prod', 'after-acceptance')
            rpc.assert_called_once_with('plan', 'core-prod', {'plan': self.plan})
            apply.assert_called_once_with(self.base, plans, 'core-prod', ['/example'])
            archive.persist(self.base/'core-prod.receipt.json', {'retired_roots':['/example']})
            archive.process(self.base, plans, 'core-prod', 'after-acceptance')
            self.assertEqual(apply.call_count, 1)
            self.plan['current'] = 'changed'
            self.assertRaises(ValueError, archive.process, self.base, plans, 'core-prod', 'after-acceptance')

    def test_block_unaccepted(self):
        with patch.object(archive, 'call') as rpc:
            for ok, env in [(False, 'prod'), (True, 'dev')]:
                self.plan.update(accepted=ok, environment=env)
                self.assertRaises(ValueError, archive.process, self.base, {'core-prod':self.plan},
                                  'core-prod', 'after-acceptance')
            rpc.assert_not_called()


if __name__=='__main__':
    unittest.main()
