"""Switch only the registered application processes behind powerx.home.test."""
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

ROOT = Path('/data/runtime/powerx-home')
BUILD = Path(f'/data/runtime/home-build-{os.getuid()}')
COMPONENTS = ('backend', 'web-admin')
BASE = 'http://127.0.0.1:18084'
STATE = ROOT / 'versions.json'
PENDING = ROOT / 'pending.json'
ARCHIVE = Path('/data/backups/migrations/PowerX')
RECEIPT = '.xdocker-receipt.json'
SHA = r'[a-f0-9]{64}'


def check(ok, reason):
    if not ok:
        raise RuntimeError(reason)


def run(*args, cwd=ROOT, timeout=30):
    return subprocess.check_output(args, cwd=cwd, text=True, timeout=timeout).strip()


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


def inspect_instance():
    run('sha256sum', '--quiet', '-c', 'files.lock')
    ids = [line.split()[1] for line in (ROOT / 'containers.lock').read_text().splitlines()]
    containers = {}
    for c in json.loads(run('docker', 'inspect', *ids)):
        labels = c['Config']['Labels']
        svc = labels['com.docker.compose.service']
        check(labels['com.docker.compose.project'] == 'powerx-home'
              and labels['com.docker.compose.project.working_dir'] == (ROOT/'instance.path').read_text().strip(),
              'Wrong instance')
        containers[svc] = c
        if svc in COMPONENTS:
            env = dict(v.split('=', 1) for v in c['Config']['Env'])
            check(env.get('POWERX_ENV') == 'dev' and env.get('POWERX_UPGRADE_MODE') == '0', 'Unsafe mode')
            mounts = {m['Destination']: m for m in c['Mounts']}
            dev = mounts['/opt/powerx-dev']
            check(not dev['RW'] and dev['Source'] == str(ROOT/'dev'/svc), 'Wrong mount')
        # Existing DB, CA, plugin and recovery mounts are deliberately preserved.
        # Match the complete source/destination list pinned during enrollment.
        actual = sorted([m['Source'], m['Destination'], m['RW']] for m in c['Mounts'])
        check(actual == read(ROOT/'mounts.json')[svc], 'Unexpected mount')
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
          and data['hostname'].split('.')[0] == 'home-pc-ubuntu'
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
    return result


def api(uri):
    with urllib.request.urlopen(BASE + uri, timeout=4) as r:
        return json.load(r)


def plugin_health():
    # A green Core health check can coexist with failed plugin auto-restore.
    # Check both child processes per registered plugin, without printing their environments.
    result = run('docker', 'exec', containers['backend']['Id'], 'python3', '-B', '-c', """
import json,pathlib,urllib.request
registry=json.load(open('/data/plugins/registry.json'))['plugins']
current={k:v['current'] for k,v in registry.items() if v.get('current')}
seen=[]
for proc in pathlib.Path('/proc').glob('[0-9]*'):
    try:
        kind=(proc/'comm').read_text().strip()
        if kind not in ('plugin','node'):continue
        env=dict(item.split('=',1) for item in (proc/'environ').read_bytes().decode(errors='replace').split(chr(0)) if '=' in item)
    except FileNotFoundError:continue
    key=env.get('POWERX_PLUGIN_ID')
    if not key:continue
    url='http://127.0.0.1:'+str(int(env['PORT']))+('/healthz' if kind=='plugin' else '/')
    with urllib.request.urlopen(url,timeout=2) as response:
        if response.status==200:seen.append([key,kind])
print(json.dumps([current,sorted(seen)]))
""")
    current, seen = json.loads(result)
    expected = read(ROOT/'plugins.json')
    check(current == expected and seen == sorted([k, kind] for k in expected for kind in ('plugin','node')),
          'Plugin registration changed or a plugin is not ready')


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
        plugin_health()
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
    run('docker', 'exec', containers['backend']['Id'], 'python3', '-B', '-c', """
import yaml
c=yaml.safe_load(open('/etc/powerx/config.yaml'))
g=c.get('storage_governance',{})
if (c['deployment']['env']!='dev' or c['database']['host']!='postgres' or c['cache']['host']!='redis'
    or g.get('lifecycle_enabled') or g.get('manage_native_retention')):
    raise SystemExit('Review instance configuration and retention first')
""")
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
    print('state_sha256', report['state_sha256'])


def switch(svc, version):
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


def retire(svc, version):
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
    if not unreferenced(path):
        return 'retained-reference-check'
    shutil.rmtree(path)
    sync_dir(path.parent)
    return 'removed'


def cleanup_result(svc, version):
    try:
        return retire(svc, version)
    except (OSError, ValueError, KeyError, AttributeError, TypeError, RuntimeError, subprocess.SubprocessError) as exc:
        return 'retained-' + type(exc).__name__


def finish(tx, result, retire_version=None):
    # The switch is already committed or restored. A cleanup issue must not reverse it.
    cleanup = cleanup_result(tx['component'], retire_version)
    if cleanup == 'absent' and tx.get('source_directory') and Path(tx['source_directory']).exists():
        cleanup = 'review-unconsumed-artifact'
    extra = {}
    if result == 'committed' and tx.get('retire_previous'):
        extra['cleanup_previous'] = cleanup_result(tx['component'], tx['retire_previous'])
    record(tx, result, cleanup=cleanup, cleanup_target=retire_version, **extra)
    PENDING.unlink()
    sync_dir(ROOT)


def recover():
    if not PENDING.exists():
        return
    tx = read(PENDING)
    svc = tx['component']
    check(svc in COMPONENTS, 'Unknown recovery component')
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
            switch(svc, current)
    else:
        switch(svc, current)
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


def restore_slots(state, baseline, *updates):
    """Walk committed UI updates backwards, checking both slots at every step."""
    check(re.fullmatch(SHA, baseline) and updates and len(set(updates)) == len(updates),
          'Expected baseline digest and ordered update archives')
    slots = state['web-admin'].copy()
    for name in reversed(updates):
        folder = archive_path({'archive': name})
        receipt = folder/'switch.json'
        check(folder.stat().st_uid == os.getuid() and not folder.stat().st_mode & 0o077
              and not receipt.is_symlink() and receipt.is_file()
              and receipt.stat().st_uid == os.getuid() and receipt.stat().st_nlink == 1
              and not receipt.stat().st_mode & 0o077, 'Unsafe restore receipt')
        step = read(receipt)
        check(step['archive'] == name and step['action'] == 'update'
              and step['component'] == 'web-admin' and step['result'] == 'committed'
              and step['candidate'] == slots['current'] and step['before'] == slots['previous']
              and step['job_id'] == step['candidate']['job_id'], 'Unexpected update chain')
        slots.update(current=step['before'], previous=step['retire'])
    original = {**state, 'web-admin': slots}
    check(hashlib.sha256(encoded(original)).hexdigest() == baseline,
          'Original state does not match baseline')
    for version in (slots['current'], slots['previous']):
        if version:
            verify(release('web-admin', version['name']), 'web-admin', version)
    return slots


def apply(state, report, action, svc, expected_state, *args):
    is_restore = action == 'restore' and svc == 'web-admin' and len(args) >= 2
    check(svc in COMPONENTS and (action in ('update', 'rollback') or is_restore), 'Invalid action')
    old = state[svc]['current']
    prev = state[svc].get('previous')
    tx = dict(component=svc, action=action, before=old, started=time.time(),
              archive=time.strftime('%Y%m%d-%H%M%S-dev-') + uuid.uuid4().hex)
    archive_path(tx).mkdir(mode=0o700)
    sync_dir(ARCHIVE)
    try:
        if action == 'update':
            check(len(args) == 3, 'Expected artifact path, checksum and job')
            check(re.fullmatch('[a-f0-9]{32}', args[2]), 'Invalid job id')
            tx['job_id'] = args[2]
            if re.fullmatch(re.escape(str(BUILD)) + '/artifacts-[a-f0-9]{8}', args[0]):
                tx['source_directory'] = args[0]
        check(expected_state == report['state_sha256'] == file_sha(STATE), 'Instance changed during build')
        if action == 'update':
            src, target, new = prepare(svc, *args)
            tx['retire'] = prev
        elif is_restore:
            slots = restore_slots(state, *args)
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
        switch(svc, new)
        state[svc].update(current=new, previous=tx.get('restore_previous', old))
        save(STATE, state)
    except BaseException as exc:
        print('Switch failed:', type(exc).__name__, file=sys.stderr, flush=True)
        recover()
        raise
    finish(tx, 'committed', tx.get('retire'))
    print('Verified', svc, old['name'], '->', new['name'], flush=True)


def main(args):
    global containers
    os.umask(0o077)
    check(socket.gethostname().split('.')[0] == 'home-pc-ubuntu' and ROOT.resolve() == ROOT, 'Wrong host')
    status = args in (['status'], ['status', '--json'])
    check(status or args == ['recover'] or (len(args) >= 3 and args[0] in ('update', 'rollback', 'restore')),
          'Invalid arguments')
    with (ROOT/'.switch.lock').open('rb') as lock:
        fcntl.flock(lock, (fcntl.LOCK_SH if status else fcntl.LOCK_EX) | fcntl.LOCK_NB)
        containers = inspect_instance()
        if args == ['recover']:
            recover()
            return
        check(not PENDING.exists(), 'Interrupted switch. Check powerx-dev-recover.service')
        state = read(STATE)
        report = preflight(state)
        if status:
            show(report, len(args) == 2)
        else:
            apply(state, report, *args)


if __name__ == '__main__':
    main(sys.argv[1:])
