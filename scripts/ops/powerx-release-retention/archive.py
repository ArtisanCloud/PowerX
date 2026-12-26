"""Post-acceptance native Core and installed-plugin custody client for server 200."""
import argparse
import fcntl
import hashlib
import json
import os
from pathlib import Path
import shlex
import shutil
import subprocess
import sys
import tarfile

server=Path(__file__).with_name('remote.py').read_text()
ssh=shlex.split('ssh -T -o BatchMode=yes -o ConnectTimeout=8 -o StrictHostKeyChecking=yes -o ForwardAgent=no -o ClearAllForwardings=yes -o ControlMaster=no -o ControlPath=none -o ServerAliveInterval=25 root@Aliyun-47.116.10.200')
os.umask(0o077)

def log(s):
    print(s,flush=True)

def persist(path,obj):
    with path.open('x') as f:
        json.dump(obj,f,ensure_ascii=False,indent=2)
        f.flush()
        os.fsync(f.fileno())

def call(operation,group,request):
    command=shlex.join(['ionice','-c3','nice','-n','10','python3','-IB','-c',server,operation,group])
    return json.loads(subprocess.run([*ssh,command],input=json.dumps(request),text=True,stdout=subprocess.PIPE,check=True).stdout)

def verify(archive,expected):
    members={}
    with subprocess.Popen(['zstd','-dc','--long=28','--',str(archive)],stdout=subprocess.PIPE) as unpack, unpack.stdout:
        with tarfile.open(fileobj=unpack.stdout,mode='r|') as tar:
            for t in tar:
                key=t.name.rstrip('/')
                if key not in expected or key in members:
                    raise ValueError(f'unexpected archive member {key}')
                e=expected[key]
                if (t.uid,t.gid,t.mode,int(t.mtime))!=(e['uid'],e['gid'],e['mode'],e['mtime_ns']//10**9):
                    raise ValueError(f'archive metadata mismatch: {key}')
                if t.isfile() and e['kind']=='file':
                    if t.size!=e['size']:
                        raise ValueError(f'file size mismatch: {key}')
                    h=hashlib.sha256()
                    data=tar.extractfile(t)
                    for block in iter(lambda:data.read(1024*1024),b''):
                        h.update(block)
                    digest=h.hexdigest()
                    if digest!=e['sha256']:
                        raise ValueError(f'file digest mismatch: {key}')
                    members[key]=digest
                elif t.islnk() and e['kind']=='file':
                    digest=members.get(t.linkname)
                    if not digest or digest!=e['sha256']:
                        raise ValueError(f'archive hard-link mismatch: {key}')
                    members[key]=digest
                elif t.isdir() and e['kind']=='directory':
                    members[key]=None
                elif t.issym() and e['kind']=='symlink' and t.linkname==e['target']:
                    members[key]=None
                else:
                    raise ValueError(f'archive type mismatch: {key}')
        while unpack.stdout.read(1024*1024):
            pass
        if unpack.wait()!=0:
            raise RuntimeError('zstd checksum or stream error')
    if members.keys()!=expected.keys():
        raise ValueError('manifest and archive member sets did not match')
    with archive.open('rb') as fd:
        digest = hashlib.sha256()
        for chunk in iter(lambda: fd.read(1024*1024), b''):
            digest.update(chunk)
    return digest.hexdigest()

def archive_one(directory, plan, group, expected_roots):
    request={'plan':plan[group]}
    log(f'{group}: checking for live references and hashing source artifacts')
    m=call('manifest',group,request)
    if m['roots'] != [name.lstrip('/') for name in expected_roots]:
        raise ValueError('candidate list changed since preview')
    if shutil.disk_usage(directory).free < m['allocated_bytes']+10*2**30:
        raise RuntimeError('insufficient archive space')
    log(f"{group}: {len(m['rows'])} checked entries, {m['allocated_bytes']/2**30:.2f} GiB to archive")
    mpath=directory/f'{group}.manifest.json'
    if mpath.exists():
        if json.loads(mpath.read_text())['rows']!=m['rows']:
            raise ValueError('source changed since previous attempt')
    else:
        persist(mpath,m)
    part=directory/f'{group}.tar.zst.part'
    archive=directory/f'{group}.tar.zst'
    drop_level = 4 if group.startswith('core-') else 5
    ordered=sorted(m['rows'],key=lambda key:(key.split('/')[drop_level:],key))
    file_list=b''.join(name.encode()+b'\0' for name in ordered)
    tar=shlex.join(['ionice','-c3','nice','-n','10','tar','--format=pax','--numeric-owner','--acls','--xattrs','--sparse','--no-recursion','--null','-cpf','-','-C','/','-T','-'])
    zipcmd=shlex.join(['nice','-n','10','zstd','-T1','-3','--long=28','-q','-c'])
    command=shlex.join(['bash','-o','pipefail','-c',f'{tar} | {zipcmd}'])
    if part.is_symlink() or archive.exists():
        raise ValueError('review existing artifact first')
    with part.open('wb') as f:
        subprocess.run([*ssh,command],input=file_list,stdout=f,check=True)
        f.flush()
        os.fsync(f.fileno())
    finish_archive(directory, plan, group, m)

def finish_archive(directory, plan, group, m):
    request={'plan':plan[group]}
    part=directory/f'{group}.tar.zst.part'
    archive=directory/f'{group}.tar.zst'
    log(f'{group}: received {part.stat().st_size / 2**20:.0f} MiB; verifying each archived file')
    sha=verify(part,m['rows'])
    if archive.exists():
        raise FileExistsError(archive)
    part.rename(archive)
    with (directory/f'{group}.sha256').open('x') as f:
        f.write(f'{sha}  {archive.name}\n')
        f.flush()
        os.fsync(f.fileno())
    fd=os.open(directory,os.O_RDONLY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)
    log(f'{group}: off-host archive verified; rechecking source before retiring')
    receipt=call('retire',group,{'plan':request['plan'],'manifest':m,'verified_archive_sha256':sha})
    persist(directory/f'{group}.receipt.json',receipt)
    log(f"{group}: recovered {(receipt['available_after']-receipt['available_before'])/2**30:.2f} GiB; 200 now has {receipt['available_after']/2**30:.2f} GiB available")


def process(directory, plan, group, operation):
    item = plan[group]
    if item.get('accepted') is not True or item.get('environment') != group.split('-')[1]:
        raise ValueError('missing acceptance or wrong environment')
    preview = directory / (group+'.preview.json')
    proof = directory / (group+'.receipt.json')
    if preview.exists():
        candidate = json.loads(preview.read_text())
        if candidate['plan'] != item:
            raise ValueError('acceptance changed since preview')
    elif operation in ('preview', 'after-acceptance'):
        result = call('plan', group, {'plan': item})
        candidate = dict(plan=item, roots=result['roots'])
        persist(preview, candidate)
    else:
        raise ValueError('preview required')
    if operation == 'preview':
        log(candidate['roots'])
        return
    if proof.exists():
        if json.loads(proof.read_text())['retired_roots'] != candidate['roots']:
            raise ValueError('receipt differs from preview')
        log(group+': already archived')
        return
    if not candidate['roots']:
        log(group+': nothing to reclaim')
        return
    if operation != 'resume':
        archive_one(directory, plan, group, candidate['roots'])
        return
    m = json.loads((directory/(group+'.manifest.json')).read_text())
    if m['roots'] != [name.lstrip('/') for name in candidate['roots']]:
        raise ValueError('manifest differs from accepted plan')
    archive = directory/(group+'.tar.zst')
    seal = directory/(group+'.sha256')
    sha = verify(archive, m['rows'])
    if seal.read_text().split()[0] != sha:
        raise ValueError('archive seal mismatch')
    persist(proof, call('retire', group, {'plan':item, 'manifest':m, 'verified_archive_sha256':sha}))


def accept(directory, group, command):
    if not command or any(p.name != '.lock' for p in directory.iterdir()):
        raise ValueError('acceptance needs an empty dedicated directory and a validation command')
    # Validation returns only the plan via a private file. Do not log its environment.
    receipt = directory / 'accepted.json'
    env = dict(os.environ, POWERX_ACCEPTANCE_OUTPUT=str(receipt), POWERX_ACCEPTANCE_GROUP=group)
    subprocess.run(command, check=True, env=env)
    if not receipt.is_file():
        raise ValueError('acceptance did not supply a receipt')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('operation', choices=('preview', 'apply', 'resume', 'after-acceptance'))
    parser.add_argument('directory', type=Path)
    parser.add_argument('groups', nargs='+', choices=['core-dev','core-prod','plugin-dev','plugin-prod'])
    argv = sys.argv[1:]
    split = argv.index('--') if '--' in argv else len(argv)
    args = parser.parse_args(argv[:split])
    directory = args.directory.resolve(strict=True)
    if directory.stat().st_uid != os.getuid() or directory.stat().st_mode & 0o077:
        raise PermissionError('archive directory must be private and owned by operator')
    with os.fdopen(os.open(directory/'.lock', os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600), 'r+') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if split < len(argv):
            if args.operation != 'after-acceptance' or len(args.groups) != 1:
                parser.error('a validation command requires after-acceptance and a single group')
            accept(directory, args.groups[0], argv[split+1:])
        if any(p.is_symlink() or not p.is_file() or p.stat().st_nlink != 1 or
               p.stat().st_uid != os.getuid() or p.stat().st_mode & 0o077 for p in directory.iterdir()):
            raise PermissionError('use only private, unlinked files in a dedicated directory')
        plan = json.loads((directory/'accepted.json').read_text())
        for group in args.groups:
            process(directory, plan, group, args.operation)


if __name__ == '__main__':
    main()
