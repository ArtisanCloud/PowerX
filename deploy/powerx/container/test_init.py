import importlib.util
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
import yaml

ROOT=Path(__file__).resolve().parents[3]
spec=importlib.util.spec_from_file_location('container_init',Path(__file__).with_name('init.py'))
module=importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)

class InitTests(unittest.TestCase):
    def test_install_identity_is_explicit_and_independent_of_runtime(self):
        for identity in ('dev', 'test', 'staging', 'prod'):
            with self.subTest(identity=identity), tempfile.TemporaryDirectory() as temp, patch.dict(
                os.environ, {'DEPLOYMENT_ENV': identity, 'POWERX_ENV': 'dev'}, clear=True
            ):
                root = Path(temp)
                module.initialize(root/'config', root/'data', ROOT/'backend/etc/config_example.prod.yaml')
                path = root/'config/config.yaml'
                before = path.read_bytes()
                self.assertEqual(yaml.safe_load(before)['deployment']['env'], identity)
                os.environ['DEPLOYMENT_ENV'] = 'prod' if identity == 'dev' else 'dev'
                module.initialize(root/'config', root/'data')
                self.assertEqual(path.read_bytes(), before)

    def test_local_is_not_an_install_identity(self):
        with tempfile.TemporaryDirectory() as temp, patch.dict(os.environ, {'DEPLOYMENT_ENV': 'local'}, clear=True):
            root = Path(temp)
            with self.assertRaisesRegex(ValueError, 'DEPLOYMENT_ENV'):
                module.initialize(root/'config', root/'data')
            self.assertFalse((root/'config').exists())

    def test_development_mounts_require_explicit_overlay(self):
        directory = Path(__file__).parent
        services = yaml.safe_load((directory/'compose.yml').read_text())['services']
        overlay = yaml.safe_load((directory/'compose.dev.yml').read_text())['services']
        self.assertEqual(set(overlay), {'backend', 'web-admin'})
        for name, service in overlay.items():
            self.assertNotIn('command', services[name])
            self.assertNotIn('/opt/powerx-dev', str(services[name]))
            self.assertNotIn('image', service)
            self.assertNotIn('build', service)
            mount, = service['volumes']
            self.assertEqual(mount['source'], './dev/' + name)
            self.assertEqual(mount['target'], '/opt/powerx-dev')
            self.assertTrue(mount['read_only'])
            self.assertFalse(mount['bind']['create_host_path'])

    def test_secrets_are_unique_persistent_and_container_addresses_are_used(self):
        with tempfile.TemporaryDirectory() as temp, patch.dict(os.environ,{'PUBLIC_ORIGIN':'https://dev.example.com','DEPLOYMENT_ENV':'dev'}):
            root=Path(temp)
            module.initialize(root/'config',root/'data',ROOT/'backend/etc/config_example.prod.yaml')
            config=yaml.safe_load((root/'config/config.yaml').read_text())
            self.assertEqual(config['database']['host'],'postgres')
            self.assertEqual(config['queue']['redis']['addr'],'redis:6379')
            self.assertEqual(config['deployment']['env'],'dev')
            self.assertEqual(config['server']['write_timeout_seconds'],0)
            self.assertEqual(config['http_security']['web_admin_origins'],['https://dev.example.com'])
            self.assertEqual(config['storage']['local']['public_base_url'],'https://dev.example.com/media')
            self.assertEqual(config['plugin']['marketplace']['api_root'],'https://marketplace.artisan-cloud.com/api/v1')
            self.assertNotEqual(config['auth']['jwt_secret'],config['database']['password'])
            self.assertEqual(config['install']['status'],'uninstalled')
            self.assertTrue(config['install']['allow_without_db'])
            self.assertFalse((root/'config/initial-admin.json').exists())
            self.assertFalse((root/'config/setup.wizard.config.json').exists())
            self.assertFalse((root/'config/initialized').exists())
            original=(root/'config/config.yaml').read_bytes()
            module.initialize(root/'config',root/'data',ROOT/'backend/etc/config_example.prod.yaml')
            self.assertEqual((root/'config/config.yaml').read_bytes(),original)
            self.assertEqual((root/'config/config.yaml').stat().st_mode & 0o777,0o600)
            self.assertEqual((root/'config').stat().st_mode & 0o777,0o700)

            config['plugin']['marketplace']['api_root']='https://private.example/api/v1'
            (root/'config/config.yaml').write_text(yaml.safe_dump(config))
            customized=(root/'config/config.yaml').read_bytes()
            module.initialize(root/'config',root/'data',ROOT/'backend/etc/config_example.prod.yaml')
            self.assertEqual((root/'config/config.yaml').read_bytes(),customized)

    def test_incomplete_initialization_is_not_overwritten(self):
        with tempfile.TemporaryDirectory() as temp:
            root=Path(temp);(root/'config').mkdir();(root/'config/postgres-password').write_text('existing-secret')
            with self.assertRaises(ValueError):module.initialize(root/'config',root/'data',ROOT/'backend/etc/config_example.prod.yaml')
            self.assertEqual((root/'config/postgres-password').read_text(),'existing-secret')

if __name__=='__main__':unittest.main()
