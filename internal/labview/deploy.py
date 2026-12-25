"""Executed on the guest, under a reviewed, single-use update plan."""
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import time


BACKUPS = Path('/var/backups/homie')


def run(*args):
    return subprocess.run(args, check=True, stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE, text=True).stdout


class Refused(Exception):
    pass


def require(condition, message):
    if not condition:
        raise Refused(message)


def inspect(kind, name):
    return json.loads(run('docker', kind, 'inspect', name))[0]


def replace(path, data):
    stat = path.stat()
    fd, tmp = tempfile.mkstemp(dir=path.parent)
    try:
        with os.fdopen(fd, 'wb') as stream:
            stream.write(data)
            os.fchown(fd, stat.st_uid, stat.st_gid)
            os.fchmod(fd, stat.st_mode & 0o777)
        os.replace(tmp, path)
    finally:
        Path(tmp).unlink(missing_ok=True)


def updated_source(files, old, new):
    if old == new:
        return None, None
    # Only literal, unambiguous references. Validate the resulting model too.
    pattern = re.compile(r'''(?m)^([ \t]*image:[ \t]*)(["']?)''' +
                         re.escape(old) + r'''\2([ \t]*(?:#.*)?\r?)$''')
    matches = []
    for path in files:
        text, count = pattern.subn(lambda m: m[1] + m[2] + new + m[2] + m[3],
                                   path.read_bytes().decode())
        if count:
            require(count == 1, 'Ambiguous image reference')
            matches.append((path, text.encode()))
    require(len(matches) == 1, 'Use the Compose editor for included, variable or shared version references')
    return matches[0]


def included(text, name):
    """Count the entries of the top-level include list that name compose/NAME,
    plain or as "path:", with or without quotes and a comment after it."""
    entry = re.compile(r'''\s*-\s+(?:path:\s+)?(["']?)(?:\./)?compose/''' + re.escape(name) + r'''\1(?:\s+#.*|\s*)''')
    in_list = False
    matches = 0
    for line in text.splitlines():
        if not line.strip() or line.lstrip().startswith('#'):
            continue
        if not line[0].isspace() and not re.match(r'-\s', line):
            in_list = re.fullmatch(r'include:(?:\s+#.*|\s*)', line) is not None
        elif in_list and entry.fullmatch(line):
            matches += 1
    return matches


def deploy(p):
    os.umask(0o077)
    files = [Path(f) for f in p['files']]
    os.chdir(files[0].parent)
    lock = os.open('.', os.O_RDONLY)
    try:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        deploy_locked(p, files)
    finally:
        os.close(lock)


def deploy_locked(p, files):
    service, cid = p['service'], p['container']
    runtime_only = p.get('runtime_only') is True
    compose = ['docker', 'compose', '-p', p['project']]
    for path in files:
        compose.extend(['-f', str(path)])

    # Included sources are backed up and hashed, never added as a second
    # Compose overlay. Only edit a direct, service-specific literal include.
    if p.get('include'):
        include = Path(p['include'])
        require(len(files) == 1 and include.parent == files[0].parent / 'compose'
                and include.name in (service + '.yml', service + '.yaml')
                and include.resolve() == include, 'Invalid Compose include')
        files.append(include)

    def unchanged():
        require(all(f.is_file() and not f.is_symlink() for f in files), 'Invalid source')
        hashes = run('sha256sum', '--', *files)
        require(hashlib.sha256(hashes.encode()).hexdigest() == p['source_hash'], 'Compose files changed')

    def model():
        return json.loads(run(*compose, 'config', '--format', 'json'))

    def ready(item, original=False):
        state = item['State']
        if (not state['Running'] or state.get('Paused') or state.get('Restarting')
                or state.get('Status') != 'running'):
            return False
        test = (item['Config'].get('Healthcheck') or {}).get('Test')
        if 'Health' not in state and (not test or test == ['NONE']):
            return runtime_only
        # A replacement may add a probe. Never ignore a configured check,
        # even if the previous container had none.
        return not (original and runtime_only) and (state.get('Health') or {}).get('Status') == 'healthy'

    def running():
        require(run(*compose, 'ps', '-aq', service).split() == [cid], 'Service membership changed')
        item = inspect('container', cid)
        labels = item['Config']['Labels']
        require(item['Image'] == p['old_id'] and item['Config']['Image'] == p['from']
                and ready(item, original=True)
                and labels['com.docker.compose.service'] == service
                and labels['com.docker.compose.project'] == p['project'], 'Running service changed')
        require(run(*compose, 'config', '--hash', service).split() ==
                [service, labels['com.docker.compose.config-hash']], 'Pending configuration changes')
        return item

    def apply(image):
        run(*compose, 'up', '-d', '--no-deps', '--no-build', '--pull', 'never',
            '--wait', '--wait-timeout', '90', service)
        new_id = run(*compose, 'ps', '-q', service).strip()
        require(len(new_id.split()) == 1, 'Expected one running container')
        started_at = None
        for _ in range(10 if runtime_only else 2):
            time.sleep(3)
            item = inspect('container', new_id)
            started_at = started_at or item['State']['StartedAt']
            require(item['Image'] == image and ready(item) and item['RestartCount'] == 0
                    and item['State']['StartedAt'] == started_at, 'Image or health verification failed')

    unchanged()
    old = running()
    expected = model()
    entry = expected['services'][service]
    require(entry.get('image') == p['from'] and 'build' not in entry
            and entry.get('scale', 1) == 1 and entry.get('deploy', {}).get('replicas', 1) == 1,
            'Requires one registry-backed replica')
    if p.get('include'):
        require(included(files[0].read_text(), include.name) == 1, 'Expected a direct Compose include')
    changed, replacement = updated_source([include] if p.get('include') else files, p['from'], p['to'])
    entry['image'] = p['to']
    mounts = sorted((m for m in old['Mounts'] if m['RW']), key=lambda m: m['Destination'])
    reviewed = p.get('mounts') or []
    require(len(mounts) == len(reviewed), 'Mounts changed')
    for m, approved in zip(mounts, reviewed):
        require(approved['supported'] and m['Type'] == approved['type']
                and m['Destination'] == approved['destination']
                and hashlib.sha256(m['Source'].encode()).hexdigest() == approved['source_hash'],
                'Mounts changed')
    peers = []
    if mounts:
        for other in run('docker', 'ps', '-q', '--no-trunc').split():
            if other != cid:
                peers.extend(Path(m['Source']).resolve() for m in inspect('container', other)['Mounts']
                             if m.get('Source'))
    for mount in mounts:
        src = Path(mount['Source'])
        dedicated = any(src.is_relative_to(files[0].parent / folder / service)
                        for folder in ('appdata', 'config'))
        require((mount['Type'] == 'volume' and mount['Driver'] == 'local'
                 or mount['Type'] == 'bind' and (mount['Destination'] == '/config' or dedicated))
                and src.is_dir() and src == src.resolve() and len(src.parts) >= 4,
                'Needs a custom backup for ' + mount['Destination'])
        for peer in peers:
            require(src.resolve() != peer and peer not in src.resolve().parents
                    and src.resolve() not in peer.parents, 'Shared data needs a custom backup')

    name, _, pin = p['to'].partition('@')
    require(not pin or pin == p['target'], 'Invalid target')
    repo = name.rsplit(':', 1)[0] if ':' in name.split('/')[-1] else name
    target = repo + '@' + p['target']
    run('docker', 'pull', target)
    image = inspect('image', target)
    require(image['Id'] != p['old_id'], 'No change for this platform')
    require(set(image['Config'].get('Volumes') or {}) <= {m['Destination'] for m in old['Mounts']},
            'New image introduces storage. Review manually.')
    unchanged()
    running()
    BACKUPS.mkdir(mode=0o700, parents=True, exist_ok=True)
    require(BACKUPS.resolve() == BACKUPS and BACKUPS.stat().st_uid == os.geteuid()
            and not BACKUPS.stat().st_mode & 0o022, 'Unsafe backup directory')
    backup = Path(tempfile.mkdtemp(dir=BACKUPS))
    print('Recovery directory:', backup, flush=True)
    (backup / 'plan.json').write_text(json.dumps(p))
    for i, path in enumerate(files):
        shutil.copyfile(path, backup / ('compose-%d.yml' % i))
    keep = 'homie-rollback:' + cid
    run('docker', 'tag', p['old_id'], keep)
    print('Previous image:', keep, flush=True)
    stopped = started = edited = tagged = False
    try:
        if mounts:
            for m in mounts:
                source = Path(m['Source']).resolve()
                require(source not in backup.parents and not source.is_relative_to(backup),
                        'Unsafe backup location')
            size = sum(int(run('du', '-sb', m['Source']).split()[0]) for m in mounts)
            require(shutil.disk_usage(backup).free > size * 2 + 1024**3, 'Insufficient backup space')
            run('docker', 'stop', '-t', '60', cid)
            stopped = True
            state = inspect('container', cid)['State']
            require(not state['Running'] and state['ExitCode'] == 0, 'Unclean shutdown')
            for i, m in enumerate(mounts):
                archive = backup / ('data-%d.tar' % i)
                run('tar', '--xattrs', '--acls', '-cf', archive, '-C', m['Source'], '.')
                run('tar', '--compare', '--xattrs', '--acls', '-f', archive, '-C', m['Source'])
            (backup / 'mounts.json').write_text(json.dumps(mounts))
        unchanged()
        if stopped:
            require(not inspect('container', cid)['State']['Running'], 'Service restarted during backup')
        else:
            running()
        if changed:
            replace(changed, replacement)
            edited = True
        require(model() == expected, 'Unexpected Compose changes')
        if not pin:  # A digest already names one image and can't be tagged.
            run('docker', 'tag', image['Id'], p['to'])
            tagged = True
        require(inspect('image', p['to'])['Id'] == image['Id'], 'Target moved')
        started = True
        apply(image['Id'])
        if runtime_only:
            print('Verified exact image and stable container for 30 seconds. Check the application manually.')
        else:
            print('Verified exact image and healthy service.')
    except Exception:
        if started and mounts:
            print('Data may have migrated. Manual recovery required.', flush=True)
            raise
        if edited:
            require(changed.read_bytes() == replacement, 'Source changed during recovery')
            replace(changed, (backup / ('compose-%d.yml' % files.index(changed))).read_bytes())
        if tagged and p['from'] == p['to']:
            run('docker', 'tag', p['old_id'], p['from'])
        if stopped:
            run('docker', 'start', cid)
        if started:
            unchanged()
            entry['image'] = p['from']
            require(model() == expected, 'Configuration changed during recovery')
            if '@' not in p['from']:
                run('docker', 'tag', p['old_id'], p['from'])
            apply(p['old_id'])
            print('Restored and verified previous image.', flush=True)
        raise


if __name__ == '__main__':
    try:
        deploy(json.loads(sys.argv[1]))
    except Refused as exc:
        print(exc)
        sys.exit(1)
    except Exception:
        print('Update failed. Check the service and any recovery directory before retrying.')
        sys.exit(1)
