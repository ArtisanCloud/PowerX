"""Read the accepted native release graph. Run over pinned SSH, never as a daemon."""
import contextlib
import datetime
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import socket
import stat
import sys
import tempfile
import urllib.request


def fail(reason):
    raise RuntimeError(reason)


def identity(path):
    fields = {}
    for line in (path / 'plugin.yaml').read_text().splitlines():
        key, _, value = line.partition(':')
        if key in ('id', 'version'):
            if key in fields:
                fail('ambiguous plugin manifest')
            fields[key] = value.strip().strip("'\"")
    return fields['id'], fields['version']


def check_acceptance(plan, directory=Path('/var/backups')):
    """Pin a root-owned acceptance record independently of the operator's plan."""
    proof = Path(plan['evidence'])
    if not proof.is_relative_to(directory) or proof.resolve(strict=True) != proof:
        fail('invalid acceptance record path')
    s = proof.lstat()
    if not stat.S_ISREG(s.st_mode) or s.st_uid != os.getuid() or s.st_mode & 0o022 or not 0 < s.st_size <= 1048576:
        fail('unsafe acceptance record')
    data = proof.read_bytes()
    if hashlib.sha256(data).hexdigest() != plan['evidence_sha256']:
        fail('acceptance record changed')
    accepted = json.loads(data)
    if accepted.get('business_verified') is not True or accepted.get('rollback_verified') is not True:
        fail('business validation and rollback verification required')
    if accepted.get('retention') != {k:v for k,v in plan.items() if k not in ('evidence','evidence_sha256')}:
        fail('acceptance scope mismatch')
    for label in ('protected', 'retire'):
        names = plan[label]
        if not isinstance(names, list) or not all(isinstance(n, str) for n in names) or len(names) != len(set(names)):
            fail('invalid '+label+' list')
    if set(plan['retire']).intersection(plan['protected']):
        fail('protected artifacts must not be retired')


def select(base, kind, plan, env):
    """Only explicitly accepted lineage. Keep the original plus the last verified rollback."""
    live = plan['current']
    previous = plan['previous']
    pattern = env + r'-20\d{6}-\d{4,6}(?:-[a-f0-9]{8})?'
    releases = base / 'releases'
    if any(not re.fullmatch(pattern, ref) for ref in (live, previous)) or previous >= live:
        fail('invalid release pair')
    for ref in [previous, live]:
        root = releases/ref
        if root.resolve() != root or not (root/'backend/powerx').is_file() or not (root/'web-admin/.output').is_dir():
            fail('incomplete current/rollback release: '+ref)
    if (base/'backend').resolve() != releases/live/'backend':
        fail('active release changed')
    backups = base/'plugins/.powerx-install-backups'
    if list(backups.glob('*/recovery.json')):
        fail('plugin recovery pending')
    candidates = []
    if kind == 'core':
        for p in sorted(releases.iterdir()):
            if p.name not in plan['retire'] or not re.fullmatch(pattern, p.name) or p.name >= previous or p.name in plan['protected']:
                continue
            if p.resolve() != p or not (p/'manifest.txt').is_file():
                fail('unknown release layout: '+p.name)
            if any((p/i).exists() for i in ['.keep','.protected','backend/storage','backend/data','backend/uploads','storage','data']):
                continue
            candidates.append(p)
    elif kind == 'plugin':
        pid, version, keep = plan['plugin_id'], plan['installed'], plan['rollback_dir']
        if not all(re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9_.-]*', item) for item in (pid, version)) or not re.fullmatch('replace-[0-9]+', keep):
            fail('invalid plugin identity')
        current = base/'plugins/installed'/pid/version
        last = backups/keep
        if not current.is_dir() or current.resolve() != current or identity(current) != (pid, version):
            fail('installed plugin changed')
        if last.resolve()!=last or (last/'previous').is_symlink() or identity(last/'previous') != (pid,plan['rollback_version']):
            fail('plugin rollback mismatch')
        for p in sorted(backups.glob('replace-*')):
            if p.name not in plan['retire'] or p == last or p.name in plan['protected'] or not re.fullmatch('replace-[0-9]+', p.name):
                continue
            if p.is_symlink() or p.resolve()!=p or {f.name for f in p.iterdir()}!={'previous'} or (p/'previous').is_symlink():
                continue
            if any((p/'previous'/n).exists() for n in ('.keep','.protected','storage','data','uploads','backend/data','backend/storage','backend/logs')):
                continue
            if identity(p/'previous')[0]!=pid:
                continue
            if p.stat().st_mtime_ns >= last.stat().st_mtime_ns:
                fail('newer plugin backup exists, recheck rollback')
            candidates.append(p)
    else:
        fail('unknown group')
    return candidates


# Logs (including audit), credentials, tenant state and releases' metadata belong
# to separate retention policies. Never select a complete Core directory.
def artifacts(kind, versions):
    if kind == 'plugin':
        return versions
    paths=[]
    for version in versions:
        for name in ('backend/powerx','backend/media_tool','backend/archive-worker',
                     'backend/database','backend/snapshot-tool','backend/platform_capability_seed',
                     'web-admin/.output','customer/server','customer/public','ops/server','ops/public'):
            p=version/name
            if p.parent.is_symlink() or not p.exists():
                continue
            if p.resolve()!=p:
                fail('alias in binary path: '+str(p))
            if name.startswith('backend/') != p.is_file():
                fail('unexpected artifact type: '+str(p))
            paths.append(p)
    return paths


def references(anchors):
    for line in Path('/proc/self/mountinfo').read_text().splitlines():
        parts=line.split()
        if any(applies(x,anchors) for x in parts[3:5]):
            fail('mount reference')
    for folder in ['/etc/nginx','/etc/cron.d','/etc/systemd/system','/etc/powerx','/etc/powerx-dev']:
        for file in Path(folder).rglob('*'):
            if file.is_file() and not file.is_symlink() and file.stat().st_size<4194304:
                data=file.read_bytes()
                if any(os.fsencode(a) in data for a in anchors):
                    fail('configuration references historical version: '+str(file))
    for base in [Path('/opt/powerx'),Path('/opt/powerx-dev'),Path('/opt/powerx-agent-frontends')]:
        link_guard(base,anchors)


def link_guard(base,anchors):
    for top, dirs, files in os.walk(base, onerror=raise_walk_error):
        if top in anchors:
            dirs.clear()
            continue
        for name in dirs+files:
            f=Path(top)/name
            if f.is_symlink() and (applies(str(f.resolve()), anchors) or applies(os.path.abspath(f.parent/os.readlink(f)),anchors)):
                fail('symlink still used: '+str(f))


def raise_walk_error(err):
    if not isinstance(err, FileNotFoundError):
        raise err


def applies(target, anchors):
    target = target.removesuffix(' (deleted)')
    return any(target == a or target.startswith(a+'/') for a in anchors)

def guard(base, roots, anchors):
    references(anchors)
    device = os.stat('/').st_dev
    for p in roots:
        if p.lstat().st_dev != device:
            fail(f'archive root left expected filesystem: {p}')
    if list((base/'plugins'/'.powerx-install-backups').glob('*/recovery.json')):
        fail(f'plugin recovery pending: {base}')
    for area in ('/opt/powerx','/opt/powerx-dev'):
        for p in Path(area).iterdir():
            if p.is_symlink() and applies(str(p.resolve()), anchors):
                fail(f'live symlink references candidate: {p}')
    for p in Path('/etc/systemd/system').rglob('*'):
        if p.is_symlink() and applies(str(p.resolve()), anchors):
            fail(f'unit link references candidate: {p}')
        if p.is_file() and p.suffix in {'.service','.conf','.timer','.socket'}:
            with contextlib.suppress(OSError):
                contents=p.read_text(errors='replace')
                if any(a in contents for a in anchors):
                    fail(f'unit references candidate: {p}')
    for x in Path('/proc').iterdir():
        if not x.name.isdecimal() or int(x.name)==os.getpid():
            continue
        with contextlib.suppress(OSError):
            args=(x/'cmdline').read_bytes().split(b'\0')
            if any(os.fsencode(a) in arg for a in anchors for arg in args):
                fail(f'active command references candidate: PID {x.name}')
        paths=[x/'cwd', x/'exe']
        with contextlib.suppress(OSError):
            paths.extend((x/'fd').iterdir())
        for path in paths:
            with contextlib.suppress(OSError):
                if applies(os.readlink(path), anchors):
                    fail(f'active process references candidate: PID {x.name}')
        with contextlib.suppress(OSError):
            with (x/'maps').open(errors='replace') as maps:
                for line in maps:
                    fields=line.rstrip().split(maxsplit=5)
                    if len(fields)==6 and applies(fields[5],anchors):
                        fail(f'active mapped file references candidate: PID {x.name}')

def inspect(roots, hash_files):
    device=roots[0].lstat().st_dev
    rows={}
    def add(p):
        s=p.lstat()
        if s.st_dev!=device:
            fail(f'mount boundary in archive: {p}')
        row={'mode':stat.S_IMODE(s.st_mode),'uid':s.st_uid,'gid':s.st_gid,
             'mtime_ns':s.st_mtime_ns,'ctime_ns':s.st_ctime_ns,'inode':s.st_ino,
             'links':s.st_nlink,'blocks':s.st_blocks,'size':s.st_size}
        if stat.S_ISREG(s.st_mode):
            row['kind']='file'
            if hash_files:
                with p.open('rb') as fd:
                    digest=hashlib.sha256()
                    for chunk in iter(lambda:fd.read(1024*1024),b''):
                        digest.update(chunk)
                    row['sha256']=digest.hexdigest()
            current=p.lstat()
            if (current.st_size,current.st_mtime_ns,current.st_ctime_ns,current.st_ino)!=(s.st_size,s.st_mtime_ns,s.st_ctime_ns,s.st_ino):
                fail(f'file changed during hashing: {p}')
        elif stat.S_ISLNK(s.st_mode):
            row['kind']='symlink'
            row['target']=os.readlink(p)
        elif stat.S_ISDIR(s.st_mode):
            row['kind']='directory'
        else:
            fail(f'unsupported file type: {p}')
        rows[str(p).lstrip('/')]=row
        if row['kind']=='directory':
            for child in sorted(p.iterdir()):
                add(child)
    for p in roots:
        add(p)
    return rows

def verify_staged(moved, expected):
    """Recheck the isolated files before unlinking anything. Rename changes ctime."""
    actual = {}
    for original, staged in moved:
        prefix = str(staged).lstrip('/')
        for name, row in inspect([staged], True).items():
            key = str(original).lstrip('/') + name[len(prefix):]
            if key not in expected:
                fail('unexpected file in staged artifacts')
            if name == prefix:
                row['ctime_ns'] = expected[key]['ctime_ns']
            actual[key] = row
    if expected != actual:
        fail('staged artifact changed')


def available():
    f=os.statvfs('/')
    return f.f_bavail*f.f_frsize

def run(command, group, request):
    if socket.gethostname()!='iZuf6haqgnhoku1jagxrc3Z' or os.getuid()!=0:
        fail('wrong host')
    os.umask(0o077)
    kind, env = group.split('-')
    if env not in ('prod','dev'):
        fail('unknown environment')
    base = Path('/opt/powerx' if env == 'prod' else '/opt/powerx-dev')
    plan=request['plan']
    if plan.get('accepted') is not True or plan.get('environment') != env or plan.get('group') != group:
        fail('release not accepted')
    if list(base.glob('.powerx-verified-release-archive-*')):
        fail('unfinished move requires review')
    lock=os.open('/run/lock/powerx-release-200.lock',os.O_RDWR|os.O_NOFOLLOW|os.O_CREAT,0o600)
    fcntl.flock(lock, fcntl.LOCK_EX|fcntl.LOCK_NB)
    with urllib.request.urlopen('http://127.0.0.1:'+('8080' if env=='prod' else '8081')+'/api/v1/health',timeout=3) as res:
        info=json.load(res)['data']
        if info.get('core_version')!=plan['current'] or info.get('status')!='ok':
            fail('live health mismatch')
    check_acceptance(plan)
    versions=select(base,kind,plan,env)
    if {v.name for v in versions} != set(plan['retire']):
        fail('requested retirement includes missing or ineligible versions')
    roots=artifacts(kind,versions)
    anchors=[str(v) for v in versions if any(v == root or v in root.parents for root in roots)]
    if roots:
        guard(base,roots,anchors)
    if command=='plan':
        print(json.dumps({'group':group,'roots':list(map(str,roots))}))
        return
    if not roots:
        fail('no eligible roots')
    if command=='manifest':
        rows=inspect(roots,True)
        by_inode={}
        for row in rows.values():
            by_inode[row['inode']]=row['blocks']*512
        print(json.dumps({'group':group,'roots':[str(p).lstrip('/') for p in roots],
                          'rows':rows,'allocated_bytes':sum(by_inode.values()),'available_bytes':available()}))
    elif command=='retire':
        m=request['manifest']
        if m['group']!=group or m['roots']!=[str(p).lstrip('/') for p in roots] or not re.fullmatch(r'[a-f0-9]{64}',request['verified_archive_sha256']):
            fail('verified manifest did not match request')
        expected = {n: {k:v for k,v in row.items() if k != 'sha256'} for n,row in m['rows'].items()}
        if inspect(roots, False) != expected:
            fail('artifact list or source metadata changed after archive; refusing removal')
        check_acceptance(plan)
        if select(base,kind,plan,env) != versions:
            fail('rollback or candidate changed')
        guard(base,roots,anchors)
        free_before=available()
        hold=Path(tempfile.mkdtemp(prefix='.powerx-verified-release-archive-',dir=base))
        record=hold/'moves.json'
        record.write_text(json.dumps({'paths':list(map(str,roots)),'sha256':request['verified_archive_sha256']}))
        with record.open() as fp:
            os.fsync(fp.fileno())
        moved=[]
        try:
            for index,p in enumerate(roots):
                q=hold/str(index)
                os.rename(p,q)
                moved.append((p,q))
            verify_staged(moved, m['rows'])
            guard(base, [q for _,q in moved], anchors + [str(hold)])
        except BaseException:
            for p,q in reversed(moved):
                if os.path.lexists(p):
                    fail('rollback path occupied; preserve move journal and inspect staging area')
                os.rename(q,p)
            record.unlink()
            hold.rmdir()
            raise
        # Keep the move journal intact if a partial purge requires recovery.
        for _, q in moved:
            if q.is_dir() and not q.is_symlink():
                shutil.rmtree(q)
            else:
                q.unlink()
        record.unlink()
        hold.rmdir()
        print(json.dumps({'group':group,'archive_sha256':request['verified_archive_sha256'],
                          'retired_roots':[str(p) for p in roots],
                          'allocated_bytes':m['allocated_bytes'],
                          'available_before':free_before,'available_after':available(),
                          'finished_at':datetime.datetime.now().astimezone().isoformat()}))
    else:
        fail('unexpected command')


if __name__=='__main__':
    run(*sys.argv[1:],json.load(sys.stdin))
