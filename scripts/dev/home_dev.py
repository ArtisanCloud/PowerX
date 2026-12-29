"""Switch only the registered application processes of the local XDocker node."""
from contextlib import contextmanager
import fcntl
import hashlib
import json
import mmap
import os
from pathlib import Path
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.request
import uuid

# XDocker renames the original directory in place. Never select a root from
# caller input, a suffix, or discovery order. The executable pins this process
# (including systemd recovery) to the installation from which it was started.
RUNTIME = Path('/data/runtime')
STANDALONE = None
INSTANCES = {'powerx-home': 'powerx-home', 'powerx': 'default'}
ROOT = Path(__file__).absolute().parent
BUILD = None
TARGET = None
HOST = None
COMPONENTS = ('backend', 'web-admin')
BASE = 'http://127.0.0.1:18084'
STATE = ROOT / 'versions.json'
PENDING = ROOT / 'pending.json'
ARCHIVE = Path('/data/backups/migrations/PowerX')
CLIENT_DIR = Path.home()/'.config/xdocker'
RESOURCE_CLI = None
RECEIPT = '.xdocker-receipt.json'
SHA = r'[a-f0-9]{64}'
KEY = r'[a-f0-9]{32}'
RETIREMENTS = (('cleanup', 'cleanup_target'), ('cleanup_previous', 'retire_previous'))


def check(ok, reason):
    if not ok:
        raise RuntimeError(reason)


def node_config(name):
    path = CLIENT_DIR/name
    private_file(path, 'XDocker node config')
    check(path.stat().st_size <= 65536, 'Oversize node config')

    def unique(pairs):
        result = dict(pairs)
        check(len(result) == len(pairs), 'Duplicate node setting')
        return result

    data = json.loads(path.read_bytes(), object_pairs_hook=unique)
    check(isinstance(data, dict), 'Invalid XDocker node config')
    return data


def node_directory(value, private=False):
    check(isinstance(value, str) and not re.search(r'[\x00-\x1f{}]', value), 'Invalid node path')
    path = Path(value)
    check(path.is_absolute() and path != Path('/') and str(path) == value
          and path.resolve(strict=True) == path and path.is_dir(), 'Unsafe node directory')
    if private:
        check(path.stat().st_uid == os.getuid() and not path.stat().st_mode & 0o077,
              'Expected private node directory')
    return path


def binding():
    return dict(target=TARGET, hostname=HOST, checkout=str(STANDALONE.parent.parent), runtime=str(BUILD))


def set_binding(target, hostname, checkout, runtime):
    global TARGET, HOST, STANDALONE, RESOURCE_CLI, BUILD
    check(isinstance(target, str) and re.fullmatch(r'[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}', target),
          'Invalid development target')
    check(hostname == socket.gethostname(), 'Wrong host for registered target')
    checkout = node_directory(checkout)
    BUILD = node_directory(runtime, private=True)
    STANDALONE = checkout/'data/standalone'
    RESOURCE_CLI = str(checkout/'scripts/xdocker-resource')
    TARGET, HOST = target, hostname
    return hashlib.sha256(encoded(binding())).hexdigest()


def bind_target(requested='', recovery=False):
    """Use the registered local node, never an SSH builder, for component switches."""
    # Recovery follows the prepared transaction even if client configuration
    # has since changed or disappeared. check_layout still checks instance.path.
    if recovery and os.path.lexists(PENDING):
        private_file(PENDING, 'pending switch')
        saved = read(PENDING).get('node')
        if saved is not None:
            check(isinstance(saved, dict) and set(saved) == {'target', 'hostname', 'checkout', 'runtime'},
                  'Invalid recovery target')
            return set_binding(**saved)
    check('XDOCKER_BUILD_CONFIG' not in os.environ, 'Use registered XDocker client configuration')
    client = node_config('build.json')
    nodes = client.get('nodes')
    check(isinstance(nodes, dict) and client.get('default') in nodes, 'Invalid XDocker default')
    local = [key for key, item in nodes.items() if isinstance(item, dict)
             and item.get('local') is True and item.get('hostname') == socket.gethostname()]
    check(len(local) == 1, 'Expected a unique local node')
    selected = local[0] if recovery else requested or client['default']
    node = nodes.get(selected)
    check(isinstance(node, dict) and set(node) == {'hostname', 'local', 'checkout'}
          and node['local'] is True, 'Expected registered local XDocker target')
    policy = node_config('build-node.json')
    check(isinstance(policy.get('runtime'), str), 'Invalid XDocker build root')
    return set_binding(selected, node['hostname'], node['checkout'],
                       policy['runtime'].replace('{uid}', str(os.getuid())))


def installed_tool():
    """Resolve the unique installed switcher before running any of its code."""
    candidates = []
    for project in INSTANCES:
        path = RUNTIME/project
        try:
            path.lstat()  # A dangling link also makes the selection ambiguous.
        except FileNotFoundError:
            continue
        candidates.append(path)
    check(len(candidates) == 1, 'Expected exactly one PowerX runtime directory')
    root = candidates[0]
    check(root.is_dir() and root.resolve(strict=True) == root and root.stat().st_uid == os.getuid()
          and not root.stat().st_mode & 0o077, 'Unsafe PowerX runtime directory')
    tool = root/'home_dev.py'
    private_file(tool, 'installed switcher')
    return tool


def check_layout():
    check(installed_tool().parent == ROOT, 'PowerX runtime changed')
    marker = ROOT/'instance.path'
    private_file(marker, 'instance marker')
    instance = STANDALONE/ROOT.name/'instances'/INSTANCES[ROOT.name]
    check(marker.read_text().strip() == str(instance), 'Wrong PowerX instance path')
    record = instance/'instance.json'
    check(record.is_file() and record.resolve(strict=True) == record
          and list(instance.parent.iterdir()) == [instance], 'Expected one PowerX instance')
    registration = read(record)
    check(registration.get('app') == 'powerx' and registration.get('project') == ROOT.name
          and registration.get('enabled') is True, 'Wrong PowerX instance registration')
    return instance


def run(*args, cwd=None, timeout=30):
    return subprocess.check_output(args, cwd=ROOT if cwd is None else cwd, text=True, timeout=timeout).strip()


def read(path):
    return json.loads(path.read_text())


def encoded(value):
    return json.dumps(value, indent=2).encode()


def save(path, value):
    with tempfile.NamedTemporaryFile(mode='wb', dir=path.parent, delete=False) as f:
        tmp = Path(f.name)
        try:
            f.write(encoded(value))
            f.flush()
            os.fsync(f.fileno())
            tmp.replace(path)
            sync_dir(path.parent)
        finally:
            tmp.unlink(missing_ok=True)


def sync_dir(directory):
    fd = os.open(directory, os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


@contextmanager
def switch_lock(*, shared):
    # Re-check the chosen path *after* admission: a queued invocation can
    # otherwise straddle a root rename or lock replacement.
    path = ROOT/'.switch.lock'
    private_file(path, 'switch lock')
    with path.open('rb') as lock:
        fcntl.flock(lock, (fcntl.LOCK_SH if shared else fcntl.LOCK_EX) | fcntl.LOCK_NB)
        check(os.path.samestat(os.fstat(lock.fileno()), path.lstat()), 'Switch lock changed')
        instance = check_layout()
        private_file(STATE, 'version record')
        if os.path.lexists(PENDING):
            private_file(PENDING, 'pending switch')
        yield instance


def inspect_instance(instance):
    deployment = STANDALONE/ROOT.name
    compose = deployment/'apps/powerx/compose.yml'
    data = deployment/'data/instances'/instance.name
    run('sha256sum', '--quiet', '-c', 'files.lock')
    ids = [line.split()[1] for line in (ROOT / 'containers.lock').read_text().splitlines()]
    pins = read(ROOT/'mounts.json')
    containers = {}
    check(len(ids) == len(set(ids)) == 5, 'Expected five registered containers')
    for c in json.loads(run('docker', 'inspect', *ids)):
        labels = c['Config']['Labels']
        svc = labels['com.docker.compose.service']
        check(svc not in containers and labels['com.docker.compose.project'] == ROOT.name
              and labels['com.docker.compose.project.working_dir'] == str(instance)
              and labels['com.docker.compose.project.config_files'] == str(compose), 'Wrong instance')
        containers[svc] = c
        if svc in COMPONENTS:
            env = dict(v.split('=', 1) for v in c['Config']['Env'])
            check(env.get('POWERX_ENV') == 'dev' and env.get('POWERX_UPGRADE_MODE') == '0', 'Unsafe mode')
            mounts = {m['Destination']: m for m in c['Mounts']}
            dev = mounts['/opt/powerx-dev']
            check(dev['Type'] == 'bind' and not dev['RW'] and dev['Source'] == str(ROOT/'dev'/svc), 'Wrong mount')
        # Existing DB, CA, plugin and recovery mounts are deliberately preserved.
        # Match the complete source/destination list pinned during enrollment.
        actual = sorted([m['Source'], m['Destination'], m['RW']] for m in c['Mounts'])
        check(actual == pins[svc], 'Unexpected mount')
        # A regenerated lock file must not legitimize a mix of the two layouts.
        for source, _, _ in actual:
            path = Path(source)
            check(path.is_absolute() and '..' not in path.parts, 'Invalid mount source')
            if path.is_relative_to(RUNTIME):
                check(ROOT in path.parents, 'Foreign PowerX runtime mount')
            if path.is_relative_to(STANDALONE):
                check(instance in path.parents or data in path.parents, 'Foreign PowerX instance mount')
        if svc == 'gateway':
            check(c['HostConfig']['PortBindings']['80/tcp'] ==
                  [{'HostIp':'127.0.0.1', 'HostPort':'18084'}], 'Wrong gateway')
    check(set(containers) == {*COMPONENTS, 'gateway', 'postgres', 'redis'}, 'Incomplete registration')
    return containers


def release(svc, name):
    check(svc in COMPONENTS, 'Invalid component')
    parent = ROOT/'dev'/svc/'releases'
    path = parent/name
    check(re.fullmatch(r'(image-[a-f0-9]{12}|dev-[a-f0-9]{12}-[A-Za-z0-9]{8})', name)
          and not path.is_symlink() and path.resolve() == path, 'Invalid release path')
    return path


def manifest(path, svc):
    file = 'powerx.build.json' if svc == 'backend' else '.output/public/.well-known/powerx.json'
    return read(path/file)


def file_sha(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def inventory(path, digest):
    """Only admit regular files from the pinned manifest. Never follow a link."""
    check(path.resolve(strict=True) == path and path.is_dir() and path.stat().st_uid == os.getuid(),
          'Invalid release owner or path')
    files = set()
    for item in path.rglob('*'):
        check(not item.is_symlink() and item.stat().st_uid == os.getuid(), 'Unexpected link or owner')
        if not item.is_dir():
            check(item.is_file() and item.stat().st_nlink == 1, 'Unexpected file type')
            files.add(str(item.relative_to(path)))
    sums = path / 'SHA256SUMS'
    check(file_sha(sums) == digest, 'Checksum list changed')
    expected = {}
    for line in sums.read_text().splitlines():
        sha, sep, name = line.partition('  ')
        check(sep and re.fullmatch(SHA, sha) and name in files and name not in expected,
              'Invalid checksum entry')
        expected[name] = sha
    check(set(expected) == files - {'SHA256SUMS', RECEIPT}, 'Unlisted or missing file')
    run('sha256sum', '--quiet', '-c', 'SHA256SUMS', cwd=path)
    return expected


def verify_manifest(path, svc, files):
    info = manifest(path, svc)
    schema = 'powerx.build-fingerprint/v1'
    check(info['schema'] == schema and info['component'] == svc and info['product'] == 'powerx',
          'Incorrect component')
    # The v1 fingerprint uses strings and safe integers only. Match productinfo.CanonicalDigest.
    fields = ('schema', 'product', 'component', 'release_id', 'source_commit', 'target', 'artifacts')
    payload = {k: info[k] for k in fields}
    artifacts = sorted(info['artifacts'], key=lambda a: (a['kind'], a['path']))
    payload['artifacts'] = artifacts
    body = json.dumps(payload, ensure_ascii=False, sort_keys=True, separators=(',', ':'))
    check(hashlib.sha256((schema + '\n' + body).encode()).hexdigest() == info['build_id'],
          'Invalid build fingerprint')
    check(1 <= len(artifacts) <= 256, 'Invalid fingerprint assets')
    if svc == 'backend':
        check(info['target'] == {'os': 'linux', 'arch': 'amd64'} and len(artifacts) == 1 and
              artifacts[0]['path'] == 'powerx' and os.access(path/'powerx', os.X_OK),
              'Invalid backend executable')
        # Inspect the file without executing candidate code with host privileges.
        with (path/'powerx').open('rb') as stream:
            header = stream.read(20)
            check(header[:6] == b'\x7fELF\x02\x01' and header[18:20] == b'\x3e\x00', 'Invalid ELF target')
            # Core embeds both strings using Go linker -X. Never start the executable for status.
            if info['release_id'].startswith('dev-'):
                with mmap.mmap(stream.fileno(), 0, access=mmap.ACCESS_READ) as binary:
                    for key in ('release_id', 'source_commit'):
                        check(binary.find(info[key].encode() + b'\0') >= 0, 'Embedded identity mismatch')
    else:
        check('.output/server/index.mjs' in files, 'Missing Nitro server')
    for asset in artifacts:
        name = asset['path'] if svc == 'backend' else '.output/public/' + asset['path']
        check(asset['kind'] == ('binary' if svc == 'backend' else 'public_asset')
              and name in files and files[name] == asset['sha256']
              and (path/name).stat().st_size == asset['size'], 'Fingerprint asset mismatch')
    return info


def verify(path, svc, version, *, job_id=None):
    """The scheduler's upload and the actual build input are separate identities."""
    files = inventory(path, version['digest'])
    info = verify_manifest(path, svc, files)
    name = version['name']
    check(info['build_id'] == version.get('id', info['build_id']), 'Bad local release')
    result = dict(name=name, id=info['build_id'], digest=version['digest'])
    if name.startswith('image-'):
        check(job_id is None, 'Not a development build')
        return result
    if svc == 'backend':
        check(set(files) == {'powerx', 'powerx.build.json', 'source.txt'}, 'Unexpected backend file')
    else:
        check(all(f == 'source.txt' or f.startswith(('.output/', 'public/')) for f in files),
              'Unexpected management UI file')
    sha, rev, label = (path/'source.txt').read_text().splitlines()
    suffix = name[-8:]
    check(re.fullmatch(SHA, sha) and re.fullmatch('working@[0-9a-f]{40}', rev)
          and label == name == 'dev-' + sha[:12] + '-' + suffix
          and info['release_id'] == name and info['source_commit'] == rev, 'Incorrect job identity')
    result.update(source_sha256=sha, revision=rev)
    receipt = path / RECEIPT
    if job_id is None and 'receipt_sha256' not in version and not receipt.exists():
        return dict(result, provenance='legacy-no-receipt')
    data = read(receipt)
    receipt_hash = file_sha(receipt)
    check(data['project'] == 'PowerX' and data['kind'] == 'build' and data['scope'] == svc
          and data['layout'] == 'short' and data['uid'] == os.getuid()
          and data['hostname'] == HOST
          and data['tool_id'] == 'job.' + suffix and data['workspace'] == str(BUILD/('job.' + suffix))
          and data['destination'] == str(BUILD/('artifacts-' + suffix))
          and data['revision'] == rev and re.fullmatch(SHA, data['sha256'])
          and re.fullmatch('[a-f0-9]{32}', data['job_id']), 'Invalid XDocker receipt')
    expected = dict(files, SHA256SUMS=version['digest'])
    items = data['artifacts']
    check(len(items) == len(expected) and {a['path']: a['sha256'] for a in items} == expected
          and all((path/a['path']).stat().st_size == a['size'] for a in items),
          'XDocker artifact list mismatch')
    if job_id is not None or 'receipt_sha256' in version:
        check(data['job_id'] == (job_id or version['job_id'])
              and data['sha256'] == sha and version.get('receipt_sha256', receipt_hash) == receipt_hash,
              'Build source or XDocker job changed')
    result.update(job_id=data['job_id'], tool_id=data['tool_id'], branch=data['branch'],
                  receipt_sha256=receipt_hash, upload_sha256=data['sha256'],
                  provenance='matched' if data['sha256'] == sha else 'legacy-distinct-input')
    if 'resource_id' in version:
        check(re.fullmatch(KEY, version['resource_id']), 'Invalid artifact resource')
        result['resource_id'] = version['resource_id']
    return result


def api(uri):
    with urllib.request.urlopen(BASE + uri, timeout=4) as r:
        return json.load(r)


def enabled_plugins():
    # Read only plugin IDs from this instance. Never fetch credential values.
    return json.loads(run('docker', 'exec', containers['postgres']['Id'], 'sh', '-ec', """
exec psql -X -w -qAt -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" <<'SQL'
BEGIN READ ONLY;
SET LOCAL statement_timeout='3s';
SELECT coalesce(json_agg(DISTINCT plugin_id), '[]') FROM public.plugin_instance_configs
 WHERE deleted_at IS NULL AND key='auth.credentials' AND enabled AND status='enabled';
ROLLBACK;
SQL
""", timeout=8))


def plugin_health():
    # Core's local install API may have no asynchronous installation job.
    # Require active host grants, registry identity and both healthy processes.
    result = run('docker', 'exec', containers['backend']['Id'], 'python3', '-B', '-c', """
import json,pathlib,urllib.request
registry=json.load(open('/data/plugins/registry.json'))['plugins']
current={}
for key,record in registry.items():
    version=record.get('current')
    if not version:continue
    entry=record['versions'][version]
    manifest=entry['manifest']
    root='/data/plugins/installed/'+key+'/'+version
    if (entry['state']!='enabled' or not record.get('activation_id')
        or manifest['id']!=key or manifest['version']!=version or entry['paths']['root']!=root):
        raise SystemExit('Invalid or disabled plugin registration: '+key)
    current[key]=dict(version=version,revision=entry['revision'])
seen=[]
for proc in pathlib.Path('/proc').glob('[0-9]*'):
    try:
        kind=(proc/'comm').read_text().strip()
        if kind not in ('plugin','Plugin','node'):continue
        env=dict(item.split('=',1) for item in (proc/'environ').read_bytes().decode(errors='replace').split(chr(0)) if '=' in item)
        key=env.get('POWERX_PLUGIN_ID')
        if not key:continue
        if key not in current:raise SystemExit('Unregistered plugin process: '+key)
        version=current[key]['version']
        if kind=='node':
            script='/data/plugins/installed/'+key+'/'+version+'/web-admin/.output/server/index.mjs'
            if script.encode() not in (proc/'cmdline').read_bytes().split(bytes([0])):
                raise SystemExit('Wrong plugin admin version: '+key)
        elif env.get('POWERX_PLUGIN_VERSION')!=version:
            raise SystemExit('Wrong plugin backend version: '+key)
    except FileNotFoundError:continue
    url='http://127.0.0.1:'+str(int(env['PORT']))+('/healthz' if kind!='node' else '/')
    with urllib.request.urlopen(url,timeout=2) as response:
        if response.status==200:seen.append([key,kind])
print(json.dumps([current,sorted(seen)]))
""")
    current, seen = json.loads(result)
    pinned = read(ROOT/'plugins.json')
    changed = sorted(k for k, v in pinned.items() if current.get(k, {}).get('version') != v)
    check(not changed, f'Plugin registration changed; review plugins.json: {changed!r}')
    mismatch = sorted(set(enabled_plugins()) ^ set(current))
    check(not mismatch, f'Plugin grants and registry disagree: {mismatch!r}')
    for key, item in current.items():
        check(re.fullmatch(r'[a-zA-Z0-9][a-zA-Z0-9._-]*', key)
              and re.fullmatch(r'[a-zA-Z0-9][a-zA-Z0-9._+-]*', item['version'])
              and str(uuid.UUID(item['revision'])) == item['revision'], 'Invalid plugin identity')
    observed = sorted((k, 'plugin' if kind == 'Plugin' else kind) for k, kind in seen)
    required = sorted((k, kind) for k in current for kind in ('plugin', 'node'))
    check(observed == required, 'Missing, duplicate or unexpected plugin process')
    return dict(sorted(current.items()))


def check_plugins(snapshot):
    check(plugin_health() == snapshot, 'Plugins changed during the component switch')


def healthy(svc, expected):
    c = containers[svc]
    check(run('docker', 'inspect', '-f', '{{.State.Health.Status}}', c['Id']) == 'healthy',
          'Container unhealthy')
    if svc == 'backend':
        info = api('/api/v1/system/product')['data']
        check(info['state'] == 'available', 'Product identity unavailable')
        actual = info['build_info']
        status = api('/api/v1/admin/setup/status')['data']
        check(status['configured'] and status['deployment_env'] == 'dev'
              and not status.get('restart_required'), 'Unexpected installation')
    else:
        actual = api('/.well-known/powerx.json')
        with urllib.request.urlopen(BASE + '/users/login', timeout=4) as response:
            check(response.status == 200, 'Login page unavailable')
    check(actual['build_id'] == expected, 'Unexpected running version')


def preflight(state):
    report = {}
    check(shutil.disk_usage(ROOT).free > 30 * 1024**3, 'Insufficient space')
    for svc in COMPONENTS:
        slots = state[svc]
        active = slots['current']
        path = release(svc, active['name'])
        link = path.parent.parent/'current'
        check(link.is_symlink() and link.readlink() == Path('releases')/path.name and
              link.resolve(strict=True) == path, 'Unexpected current link')
        report[svc] = {}
        for slot in ('current', 'previous'):
            version = slots.get(slot)
            if version:
                info = verify(release(svc, version['name']), svc, version)
                check(info['id'] == version['id'], 'Version mismatch')
                report[svc][slot] = info
        healthy(svc, active['id'])
        report[svc]['healthy'] = True
        pending = sum(1 for _ in report_dir(svc).glob('*-dev-*'))
        if pending:
            report[svc]['artifact_pending'] = pending
    run('docker', 'exec', containers['backend']['Id'], 'python3', '-B', '-c', """
import yaml
c=yaml.safe_load(open('/etc/powerx/config.yaml'))
g=c.get('storage_governance',{})
if (c['deployment']['env']!='dev' or c['database']['host']!='postgres' or c['cache']['host']!='redis'
    or g.get('lifecycle_enabled') or g.get('manage_native_retention')):
    raise SystemExit('Review instance configuration and retention first')
""")
    report['plugins'] = plugin_health()
    report['plugins_sha256'] = hashlib.sha256(encoded(report['plugins'])).hexdigest()
    report['target'] = TARGET
    report['hostname'] = HOST
    report['runtime_root'] = str(ROOT)
    report['compose_project'] = ROOT.name
    report['instance'] = INSTANCES[ROOT.name]
    report['state_sha256'] = file_sha(STATE)
    return report


def show(report, as_json=False):
    if as_json:
        print(json.dumps(report))
        return
    for svc in COMPONENTS:
        for slot in ('current', 'previous'):
            version = report[svc].get(slot)
            if not version:
                print(svc, slot, 'none')
                continue
            print(svc, slot, version['name'], version['id'],
                  'job:', version.get('job_id', '-'), 'input:', version.get('provenance', 'image'))
        if report[svc].get('artifact_pending'):
            print(svc, 'pending artifact reports', report[svc]['artifact_pending'], 'retry powerx-build dev sync', svc)
    print('target', report['target'], 'host', report['hostname'])
    print('runtime', report['runtime_root'], 'compose', report['compose_project'], 'instance', report['instance'])
    print('plugins', ' '.join(k + '@' + v['version'] for k, v in report['plugins'].items()))
    print('plugins_sha256', report['plugins_sha256'])
    print('state_sha256', report['state_sha256'])


def switch(svc, version, plugins):
    path = release(svc, version['name'])
    parent = path.parent.parent
    temp = parent/'.next'
    temp.unlink(missing_ok=True)
    temp.symlink_to('releases/' + path.name)
    temp.replace(parent/'current')
    sync_dir(parent)
    run('docker', 'restart', '-t', '25', containers[svc]['Id'], timeout=55)
    deadline = time.monotonic() + 90
    while True:
        try:
            healthy(svc, version['id'])
            check_plugins(plugins)
            return
        except (OSError, RuntimeError, ValueError, KeyError, subprocess.SubprocessError):
            if time.monotonic() >= deadline:
                raise
            time.sleep(2)


def archive_path(tx):
    name = tx['archive']
    path = ARCHIVE/name
    check(re.fullmatch(r'\d{8}-\d{6}-dev-[a-f0-9]{32}', name)
          and path.resolve() == path and path.parent.stat().st_uid == os.getuid(),
          'Unsafe transaction archive')
    return path


def record(tx, result, **extra):
    # Keep the small audit record even after the corresponding release is retired.
    path = archive_path(tx)
    save(path/'switch.json', dict(tx, result=result, recorded=time.time(), **extra))
    print(result, tx['component'], path/'switch.json', flush=True)


def archive_name():
    return time.strftime('%Y%m%d-%H%M%S-dev-') + uuid.uuid4().hex


def client_path(svc):
    check(svc in COMPONENTS, 'Invalid component')
    return CLIENT_DIR/f'artifact-PowerX-dev-{svc}.json'


def private_file(path, role='artifact record'):
    check(path.resolve() == path and path.is_file() and path.stat().st_uid == os.getuid()
          and path.stat().st_nlink == 1 and not path.stat().st_mode & 0o077, f'Unsafe {role}')


def report_dir(svc):
    check(svc in COMPONENTS, 'Invalid component')
    folder = ROOT/('artifact-' + svc)
    check(folder.resolve() == folder, 'Unsafe artifact report path')
    if os.path.lexists(folder):
        check(folder.is_dir() and folder.stat().st_uid == os.getuid()
              and not folder.stat().st_mode & 0o077, 'Unsafe artifact report directory')
    return folder


def reports(svc):
    """No enrollment means no reporting dependency. Keep pending receipts across credential rotation."""
    folder = report_dir(svc)
    if not os.path.lexists(folder) and not os.path.lexists(client_path(svc)):
        return None
    folder.mkdir(mode=0o700, exist_ok=True)
    check(folder.stat().st_uid == os.getuid()
          and not folder.stat().st_mode & 0o077, 'Unsafe artifact report directory')
    return folder


def track(tx):
    folder = reports(tx['component'])
    if folder:
        receipt = archive_path(tx)/'switch.json'
        save(folder/tx['archive'], {'sha256': file_sha(receipt)})


class GenerationChanged(RuntimeError):
    pass


def artifact_cli(svc, request):
    client = client_path(svc)
    private_file(client)
    check(client.stat().st_mode & 0o777 == 0o600, 'Check artifact credentials')
    check(request['action'] in ('status', 'sync', 'removed', 'core-reconcile'), 'Unexpected artifact action')
    proc = subprocess.run([RESOURCE_CLI, 'artifact', '--client', str(client)], input=encoded(request),
                          capture_output=True, timeout=12)
    if proc.returncode == 125 and proc.stderr.strip() == 'xdocker-resource: 登记已变化，请查询后重新核对'.encode():
        raise GenerationChanged('Artifact generation conflict')
    # Never include arbitrary CLI output or credentials in a switch log or receipt.
    check(proc.returncode == 0, f'Artifact CLI exit {proc.returncode}')
    reply = json.loads(proc.stdout)
    check(type(reply['version']) is int and reply['version'] == 1 and reply['action'] == request['action']
          and reply['project'] == 'PowerX' and reply['instance'] == 'dev' and reply['component'] == svc
          and type(reply['generation']) is int and reply['generation'] >= 0, 'Unexpected artifact reply')
    if request['action'] == 'status':
        check(reply['root'] == str(ROOT/'dev'/svc/'releases'), 'Wrong artifact root')
    else:
        check(reply['request_id'] == request['request_id'] and reply['generation'] == request['generation']+1
              and type(reply['replayed']) is bool and type(reply['at']) is int, 'Wrong artifact acknowledgement')
        if request['action'] != 'sync':
            check(all(reply[k] == request[k] for k in ('resource_id', 'job_id', 'tool_id', 'revision'))
                  and reply['removed'] and reply['transferred'], 'Removal not confirmed')
    return reply


def lookup(svc, version, *, candidate=False):
    name = version['name']
    path = release(svc, name)
    origin = str(BUILD/('artifacts-' + name[-8:]))
    source = dict(job_id=version['job_id'], tool_id=version['tool_id'], revision=version['upload_sha256'])
    check(version['provenance'] == 'matched' and source['revision'] == version['source_sha256']
          and source['tool_id'] == 'job.' + name[-8:] and re.fullmatch(KEY, source['job_id'])
          and re.fullmatch(SHA, source['revision']), 'Unverified source')
    result = artifact_cli(svc, dict(action='status', release=name))
    linked = bool(result['artifacts'])
    if not linked and candidate:
        result = artifact_cli(svc, dict(action='status', job_id=source['job_id']))
    matches = [a for a in result['artifacts'] if all(a[k] == v for k, v in source.items())
               and a['origin'] == origin and not a['derived_from'] and a['released']
               and a['path'] == (str(path) if linked else origin)
               and a['release'] == (name if linked else None) and bool(a['transferred']) == linked]
    check(len(matches) == 1, 'Unlinked or ambiguous artifact')
    row = matches[0]
    rid = row['resource_id']
    check(re.fullmatch(KEY, rid) and version.get('resource_id', rid) == rid, 'Artifact resource mismatch')
    return result, row, dict(source, resource_id=rid)


def snapshot(svc):
    check(not os.path.lexists(PENDING), 'Interrupted switch')
    slots = read(STATE)[svc]
    current = slots['current']['name']
    path = release(svc, current)
    link = path.parent.parent/'current'
    check(link.readlink() == Path('releases')/current and link.resolve(strict=True) == path,
          'Unexpected current link')
    pins = ROOT/'protected.json'
    check(not pins.is_symlink(), 'Unsafe protection file')
    extra = read(pins).get(svc, []) if pins.exists() else []
    return dict(current=current, previous=(slots.get('previous') or {}).get('name'),
                protected=sorted(set(slots.get('protected', []) + extra))), slots


class ArtifactReport:
    """Only submit evidence. No service operations, filesystem retirement or direct registry writes."""

    def __init__(self, svc, marker):
        self.svc = svc
        self.marker = marker
        self.path = archive_path({'archive': marker.name})/'artifact.json'
        self.audit = dict(component=svc, acknowledgements=[])
        if os.path.lexists(self.path):
            private_file(self.path)
            self.audit = read(self.path)
            check(self.audit['component'] == svc, 'Wrong artifact receipt')

    def send(self, request):
        # Persist the exact request before sending. A timeout can mean the operation committed.
        self.audit['request'] = request
        save(self.path, self.audit)
        try:
            ack = artifact_cli(self.svc, request)
        except GenerationChanged:
            del self.audit['request']
            self.audit['conflicts'] = self.audit.get('conflicts', 0) + 1
            save(self.path, self.audit)
            raise
        self.audit['acknowledgements'].append(dict(request, replayed=ack['replayed'], at=ack['at']))
        del self.audit['request']
        save(self.path, self.audit)
        return ack

    def confirm(self, tx, version, retry=None):
        name = version['name']
        candidate = (tx['action'] == 'update' and tx['result'] in ('unchanged', 'restored')
                     and tx['candidate'] == tx['cleanup_target'] == version and tx['cleanup'] == 'removed')
        refs, _ = snapshot(self.svc)
        check(name not in (refs['current'], refs['previous'], *refs['protected'])
              and not os.path.lexists(release(self.svc, name))
              and not os.path.lexists(BUILD/('artifacts-' + name[-8:])), 'Retirement needs review')
        status, row, source = lookup(self.svc, version, candidate=candidate)
        if retry:
            check(all(retry[k] == v for k, v in source.items()) and (
                (retry['action'] == 'removed' and row['transferred'] and retry['release'] == name)
                or (retry['action'] == 'core-reconcile' and candidate
                    and retry['update'] == retry['cleanup'] == tx['archive'])), 'Removal retry mismatch')
            self.send(retry)
            return
        check(status['references'] == refs, 'References changed')
        if row['removed']:
            check(row['transferred'], 'Missing handoff')
            return
        if row['transferred']:
            change = dict(action='removed', release=name)
        else:
            check(candidate and tx['source_directory'] == row['origin']
                  and tx['job_id'] == source['job_id'], 'Missing handoff')
            change = dict(action='core-reconcile', update=tx['archive'], cleanup=tx['archive'])
        self.send(dict(change, **source, request_id=uuid.uuid4().hex, generation=status['generation']))

    def sync(self, tx):
        refs, slots = snapshot(self.svc)
        status = artifact_cli(self.svc, dict(action='status'))
        ack = self.send(dict(action='sync', request_id=uuid.uuid4().hex, generation=status['generation']))
        check(ack['references'] == refs, 'Unexpected artifact references')
        self.audit['references'] = refs
        live = [slots.get('current'), slots.get('previous')]
        versions = live.copy()
        if (tx.get('action') == 'update' and tx['candidate'] not in live
                and (tx['result'] == 'committed' or tx['cleanup'] != 'removed')):
            versions.append(tx['candidate'])
        for field, target in RETIREMENTS:
            if tx.get(field) == 'retained-artifact-review' and tx[target] not in versions:
                versions.append(tx[target])
        for version in versions:
            if version and version.get('provenance') == 'matched':
                status, row, source = lookup(self.svc, version)
                check(status['references'] == refs and (not row['removed'] or version not in live),
                      'Live artifact mismatch')
                self.audit.setdefault('resources', {})[version['name']] = source['resource_id']
        for field, target in RETIREMENTS:
            if tx.get(field) == 'removed':
                self.confirm(tx, tx[target])

    def replay(self, tx, request):
        if request['action'] == 'sync':
            # A lost acknowledgement may predate a rebind. Confirm the root
            # again before replaying the original idempotent request.
            artifact_cli(self.svc, dict(action='status'))
            self.send(request)
            return
        for field, target in RETIREMENTS:
            if tx.get(field) == 'removed' and tx[target]['job_id'] == request['job_id']:
                self.confirm(tx, tx[target], retry=request)
                return
        raise RuntimeError('Missing retirement evidence')

    def run(self):
        tx = {}
        private_file(self.marker)
        digest = read(self.marker)['sha256']
        if digest:
            receipt = self.path.parent/'switch.json'
            private_file(receipt)
            check(file_sha(receipt) == digest, 'Switch receipt changed')
            tx = read(receipt)
            check(tx['archive'] == self.marker.name and tx['component'] == self.svc
                  and tx['result'] in ('committed', 'unchanged', 'restored'), 'Wrong switch receipt')
        for attempt in range(2):
            try:
                if self.audit.get('request'):
                    self.replay(tx, self.audit['request'])
                self.sync(tx)
                break
            except GenerationChanged:
                if attempt:
                    raise
        self.audit['result'] = 'confirmed'
        save(self.path, self.audit)
        self.marker.unlink()
        sync_dir(self.marker.parent)
        print('Artifact references confirmed', self.svc, self.path, flush=True)


def sync_artifacts(svc, archive=None):
    if archive and not (report_dir(svc)/archive).exists():
        return
    folder = reports(svc)
    if not folder:
        print('Standalone, no artifact client configured', svc)
        return
    fd = os.open(folder, os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        markers = [folder/archive] if archive else sorted(folder.glob('*-dev-*'))
        if not markers:
            # A manual sync in the middle of a rebind must not create a new
            # pending record against the wrong client root and block rebind.
            artifact_cli(svc, dict(action='status'))
            name = archive_name()
            archive_path({'archive': name}).mkdir(mode=0o700)
            sync_dir(ARCHIVE)
            save(folder/name, {'sha256': None})
            markers.append(folder/name)
        failed = False
        for marker in markers:
            report = ArtifactReport(svc, marker)
            try:
                report.run()
            except Exception as exc:
                failed = True
                reason = str(exc) if type(exc) in (RuntimeError, GenerationChanged) else type(exc).__name__
                report.audit.update(result='pending', error=reason, failed=time.time())
                save(report.path, report.audit)
                print('Artifact review required', reason, report.path, file=sys.stderr, flush=True)
        check(not failed, f'Check switch result separately. Retry only powerx-build dev sync {svc}')
    finally:
        os.close(fd)


def unreferenced(path):
    """Fail closed if a process, bind mount or a user service still references this release."""
    opened = subprocess.run(['lsof', '-nP', '-t', '+D', str(path)], capture_output=True, timeout=20)
    if opened.returncode != 1 or opened.stdout or opened.stderr:
        return False
    ids = run('docker', 'ps', '-aq').split()
    if not ids:
        return False
    mounts = run('docker', 'inspect', '-f', '{{json .Mounts}}', *ids)
    for line in mounts.splitlines():
        for mount in json.loads(line):
            if mount.get('Source') and Path(mount['Source']).resolve().is_relative_to(path):
                return False
    refs = run('systemctl', '--user', 'show', '*.service', '-p', 'ExecStart,WorkingDirectory')
    return bool(refs) and str(path) not in refs


def retire(svc, version, *, candidate=False):
    if not version:
        return 'none'
    name = version['name']
    path = release(svc, name)
    if not path.exists():
        return 'absent'
    slots = read(STATE)[svc]
    if name in (slots['current']['name'], (slots.get('previous') or {}).get('name')):
        return 'active-or-rollback'
    if not version.get('receipt_sha256'):
        return 'retained-legacy'
    pins = ROOT/'protected.json'
    if pins.is_symlink():
        return 'retained-unsafe-protection-file'
    protected = read(pins).get(svc, []) if pins.exists() else []
    check(isinstance(protected, list) and all(isinstance(p, str) for p in protected),
          'Invalid protected releases')
    if name in protected or name in slots.get('protected', []):
        return 'retained-protected'
    check((path.parent.parent/'current').resolve(strict=True) == release(svc, slots['current']['name']),
          'Unexpected link during cleanup')
    verify(path, svc, version)
    if reports(svc):
        # A read-only status can run under the switch lock. Never discard an
        # unlinked release while its handoff is still in doubt.
        try:
            _, row, _ = lookup(svc, version, candidate=candidate)
            check(not row['removed'], 'Unexpected retirement')
        except (OSError, ValueError, KeyError, AttributeError, TypeError, RuntimeError, subprocess.SubprocessError):
            return 'retained-artifact-review'
    if not unreferenced(path):
        return 'retained-reference-check'
    shutil.rmtree(path)
    sync_dir(path.parent)
    return 'removed'


def cleanup_result(svc, version, *, candidate=False):
    try:
        return retire(svc, version, candidate=candidate)
    except (OSError, ValueError, KeyError, AttributeError, TypeError, RuntimeError, subprocess.SubprocessError) as exc:
        return 'retained-' + type(exc).__name__


def finish(tx, result, retire_version=None):
    # The switch is already committed or restored. A cleanup issue must not reverse it.
    receipt = archive_path(tx)/'switch.json'
    if receipt.exists() and read(receipt)['result'] in ('committed', 'unchanged', 'restored'):
        # Recovery after persisting a final receipt must not replace "removed" with "absent".
        complete(tx)
        return
    cleanup = cleanup_result(tx['component'], retire_version,
                             candidate=tx['action'] == 'update' and result in ('unchanged', 'restored'))
    if cleanup == 'absent' and tx.get('source_directory') and Path(tx['source_directory']).exists():
        cleanup = 'review-unconsumed-artifact'
    extra = {}
    if result == 'committed' and tx.get('retire_previous'):
        extra['cleanup_previous'] = cleanup_result(tx['component'], tx['retire_previous'])
    record(tx, result, cleanup=cleanup, cleanup_target=retire_version, **extra)
    complete(tx)


def complete(tx):
    track(tx)
    PENDING.unlink()
    sync_dir(ROOT)


def recover():
    if not PENDING.exists():
        return
    tx = read(PENDING)
    svc = tx['component']
    check(svc in COMPONENTS, 'Unknown recovery component')
    # Legacy pending transactions had no snapshot. Keep the old exact pin check.
    plugins = tx.get('plugins')
    if plugins is None:
        plugins = plugin_health()
        check({k: v['version'] for k, v in plugins.items()} == read(ROOT/'plugins.json'),
              'Legacy plugin registration changed')
    current = read(STATE)[svc]['current']
    candidate = tx['candidate']
    check(current in (tx['before'], candidate), 'Recovery state changed')
    path = release(svc, current['name'])
    verify(path, svc, current)
    # If interrupted before swapping the link, or just after committing, do not
    # restart a healthy component. Otherwise restore the last durable decision.
    link = path.parent.parent/'current'
    if link.is_symlink() and link.readlink() == Path('releases')/path.name:
        try:
            healthy(svc, current['id'])
        except (OSError, RuntimeError, ValueError, KeyError, subprocess.SubprocessError):
            switch(svc, current, plugins)
        else:
            check_plugins(plugins)
    else:
        switch(svc, current, plugins)
    committed = current == candidate
    # Only an update introduced a new directory. A failed restore must keep
    # both of the original releases available for a retry.
    abandoned = candidate if tx['action'] == 'update' else None
    finish(tx, 'committed' if committed else 'restored',
           tx.get('retire') if committed else abandoned)


def prepare(svc, src, digest, job_id):
    path = Path(src)
    check(path.parent == BUILD and re.fullmatch(r'artifacts-[a-f0-9]{8}', path.name)
          and path.resolve(strict=True) == path and path.is_dir()
          and path.stat().st_uid == os.getuid() and path.stat().st_mode & 0o077 == 0
          and path.stat().st_dev == ROOT.stat().st_dev and re.fullmatch(SHA, digest)
          and re.fullmatch('[a-f0-9]{32}', job_id), 'Invalid job')
    check((path/'source.txt').is_file() and not (path/'source.txt').is_symlink(), 'Invalid source')
    sha, _, name = (path/'source.txt').read_text().splitlines()
    check(name == 'dev-' + sha[:12] + '-' + path.name[-8:], 'Invalid release name')
    target = release(svc, name)
    check(not target.exists(), 'Release already exists')
    new = verify(path, svc, dict(name=name, digest=digest), job_id=job_id)
    return path, target, new


def restore_slots(state, svc, baseline, *updates):
    """Walk one component's committed updates backwards, checking both slots."""
    check(svc in COMPONENTS and re.fullmatch(SHA, baseline) and updates and len(set(updates)) == len(updates),
          'Expected baseline digest and ordered update archives')
    slots = state[svc].copy()
    for name in reversed(updates):
        folder = archive_path({'archive': name})
        receipt = folder/'switch.json'
        check(folder.stat().st_uid == os.getuid() and not folder.stat().st_mode & 0o077
              and not receipt.is_symlink() and receipt.is_file()
              and receipt.stat().st_uid == os.getuid() and receipt.stat().st_nlink == 1
              and not receipt.stat().st_mode & 0o077, 'Unsafe restore receipt')
        step = read(receipt)
        check(step['archive'] == name and step['action'] == 'update'
              and step['component'] == svc and step['result'] == 'committed'
              and step['candidate'] == slots['current'] and step['before'] == slots['previous']
              and step['job_id'] == step['candidate']['job_id'], 'Unexpected update chain')
        slots.update(current=step['before'], previous=step['retire'])
    original = {**state, svc: slots}
    check(hashlib.sha256(encoded(original)).hexdigest() == baseline,
          'Original state does not match baseline')
    for version in (slots['current'], slots['previous']):
        if version:
            verify(release(svc, version['name']), svc, version)
    return slots


def apply(state, report, action, svc, expected_state, *args, archive):
    is_restore = action == 'restore' and len(args) >= 2
    check(svc in COMPONENTS and (action in ('update', 'rollback') or is_restore), 'Invalid action')
    old = state[svc]['current']
    prev = state[svc].get('previous')
    tx = dict(component=svc, action=action, before=old, started=time.time(), archive=archive)
    archive_path(tx).mkdir(mode=0o700)
    sync_dir(ARCHIVE)
    try:
        if action == 'update':
            check(len(args) in (3, 4), 'Expected artifact path, checksum, job and optional resource')
            check(re.fullmatch('[a-f0-9]{32}', args[2]), 'Invalid job id')
            tx['job_id'] = args[2]
            if re.fullmatch(re.escape(str(BUILD)) + '/artifacts-[a-f0-9]{8}', args[0]):
                tx['source_directory'] = args[0]
        check(expected_state == report['state_sha256'] == file_sha(STATE), 'Instance changed during build')
        if action == 'update':
            src, target, new = prepare(svc, *args[:3])
            if len(args) == 4:
                check(re.fullmatch(KEY, args[3]), 'Invalid artifact resource')
                new['resource_id'] = args[3]
            tx['retire'] = prev
        elif is_restore:
            slots = restore_slots(state, svc, *args)
            new = slots['current']
            check(new != old, 'Already running the baseline')
            target = release(svc, new['name'])
            tx.update(baseline=args[0], updates=args[1:], restore_previous=slots['previous'],
                      retire=old, retire_previous=prev if len(args) > 2 else None)
        else:
            check(prev and not args, 'No previous version')
            new = prev
            target = release(svc, new['name'])
            verify(target, svc, new)
        tx['plugins'] = report['plugins']
        tx['node'] = binding()
        tx['candidate'] = new
        record(tx, 'prepared')
        save(PENDING, tx)
    except Exception as exc:
        cleanup = 'review-unconsumed-artifact' if action == 'update' else 'none'
        record(tx, 'rejected', error=type(exc).__name__, cleanup=cleanup)
        raise

    try:
        if action == 'update':
            src.rename(target)
            sync_dir(target.parent)
            sync_dir(BUILD)
            verify(target, svc, new)
            current = report[svc]['current']
            if (current.get('source_sha256'), current.get('revision')) == (new['source_sha256'], new['revision']):
                finish(tx, 'unchanged', new)
                return
        if svc == 'web-admin':
            run('docker', 'exec', containers[svc]['Id'], 'node', '--check',
                '/opt/powerx-dev/releases/' + target.name + '/.output/server/index.mjs')
        check(file_sha(STATE) == expected_state, 'State changed after preflight')
        check_plugins(tx['plugins'])
        switch(svc, new, tx['plugins'])
        state[svc].update(current=new, previous=tx.get('restore_previous', old))
        save(STATE, state)
    except BaseException as exc:
        print('Switch failed:', type(exc).__name__, file=sys.stderr, flush=True)
        recover()
        raise
    finish(tx, 'committed', tx.get('retire'))
    print('Verified', svc, old['name'], '->', new['name'], flush=True)


def main(args, *, plugins_sha256=None):
    global containers
    os.umask(0o077)
    check(HOST == socket.gethostname(), 'Wrong host')
    check(installed_tool().parent == ROOT, 'Run the installed PowerX switcher')
    status = args in (['status'], ['status', '--json'])
    sync = len(args) == 2 and args[0] == 'sync' and args[1] in COMPONENTS
    check(status or sync or args == ['recover'] or (len(args) >= 3 and args[0] in ('update', 'rollback', 'restore')),
          'Invalid arguments')
    svc = archive = None
    try:
        with switch_lock(shared=status or sync) as instance:
            if sync:
                check(not os.path.lexists(PENDING), 'Interrupted switch')
                sync_artifacts(args[1])
                return
            containers = inspect_instance(instance)
            if args == ['recover']:
                if PENDING.exists():
                    tx = read(PENDING)
                    check(tx.get('node', binding()) == binding(), 'Recovery target changed')
                    archive_path(tx)
                    svc, archive = tx['component'], tx['archive']
                    recover()
                return
            check(not PENDING.exists(), 'Interrupted switch. Check powerx-dev-recover.service')
            state = read(STATE)
            report = preflight(state)
            if status:
                show(report, len(args) == 2)
            else:
                check(plugins_sha256 == report['plugins_sha256'], 'Plugins changed during build')
                svc, archive = args[1], archive_name()
                apply(state, report, *args, archive=archive)
    finally:
        # XDocker takes its own shared switch lock. Never wait for it inside the transaction.
        if svc in COMPONENTS and not PENDING.exists():
            switching_failed = sys.exc_info()[0] is not None
            try:
                with switch_lock(shared=True):
                    check(not os.path.lexists(PENDING), 'Interrupted switch')
                    sync_artifacts(svc, archive)
            except Exception as exc:
                if not switching_failed:
                    raise
                print('Artifact sync pending:', type(exc).__name__, file=sys.stderr, flush=True)


def dispatch(args):
    if args == ['recover']:
        bind_target(recovery=True)
    elif len(args) == 2 and args[0] == '--resolve-target':
        fingerprint = bind_target(args[1])
        print(installed_tool(), TARGET, BUILD, fingerprint, HOST, sep='\n')
        return
    else:
        check(len(args) >= 4 and args[0] == '--binding' and args[1], 'Missing development target')
        check(bind_target(args[1]) == args[2], 'Development target changed')
        args = args[3:]
    if args[0] in ('update', 'rollback', 'restore'):
        check(len(args) >= 4 and re.fullmatch(SHA, args[3]), 'Missing plugin snapshot')
        main(args[:3] + args[4:], plugins_sha256=args[3])
    else:
        main(args)


if __name__ == '__main__':
    try:
        dispatch(sys.argv[1:])
    except (OSError, ValueError, RuntimeError) as exc:
        sys.exit(f'PowerX: {exc}')
