"""Run the guest deployment transaction against a local Docker fixture."""
import hashlib
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest import mock

from internal.labview import deploy


class Deployment(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.addCleanup(os.chdir, os.getcwd())
        self.addCleanup(os.umask, os.umask(0o077))
        root = Path(temp.name).resolve()
        self.file = root / "compose.yml"
        self.original = 'services:\n  app:\n    image: "app:1.0" # keep\n'
        self.file.write_text(self.original)
        self.backups = root / 'backups'
        self.plan = dict(service='app', project='media', container='original',
                         files=[str(self.file)], old_id='before', target='sha256:target',
                         source_hash=hashlib.sha256(b'hashes').hexdigest(), mounts=[],
                         **{'from': 'app:1.0', 'to': 'app:1.1'})
        self.events = []
        self.tags = {'app:1.0': 'before', 'app@sha256:target': 'after'}
        self.mounts = []
        self.fail = False
        self.fail_backup = False
        self.no_probe = set()
        self.restarts = 0
        for patch in (mock.patch.object(deploy, 'run', self.run_command),
                      mock.patch.object(deploy.time, 'sleep'),
                      mock.patch.object(deploy, 'BACKUPS', self.backups)):
            patch.start()
            self.addCleanup(patch.stop)

    def run_command(self, *cmd):
        self.events.append(cmd)
        if cmd[0] == 'sha256sum':
            return 'hashes'
        if cmd[0] == 'du':
            return '10 .'
        if cmd[0] == 'tar':
            if self.fail_backup:
                raise RuntimeError('archive error')
            return ''
        if cmd[1] == 'compose':
            if 'ps' in cmd:
                return 'original' if '-aq' in cmd else 'current'
            if 'config' in cmd:
                if '--hash' in cmd:
                    return 'app hash'
                if self.plan.get('include'):
                    self.assertNotIn(self.plan['include'], cmd)
                image = (self.file.read_text().split('"') + ['app:1.0'])[1]
                return json.dumps({'services': {'app': {'image': image}}})
            if 'up' in cmd:
                self.assertEqual(cmd[-1], 'app')
                self.assertIn('--no-deps', cmd)
                self.assertIn('never', cmd)
                self.current = self.tags[self.file.read_text().split('"')[1]]
                return ''
        if cmd[1] == 'tag':
            self.tags[cmd[3]] = self.tags.get(cmd[2], cmd[2])
            return ''
        if cmd[1] == 'image':
            return json.dumps([{'Id': self.tags[cmd[-1]], 'Config': {}}])
        if cmd[1] == 'container':
            image = 'before' if cmd[-1] == 'original' else self.current
            healthy = not (self.fail and image == 'after')
            item = dict(Image=image, Mounts=self.mounts, RestartCount=self.restarts if image == 'after' else 0,
                                    Config=dict(Image=self.plan['from'], Labels={
                                        'com.docker.compose.service': 'app',
                                        'com.docker.compose.project': 'media',
                                        'com.docker.compose.config-hash': 'hash'}),
                                    State=dict(ExitCode=0, Running=(cmd[-1] != 'original' or ('docker', 'stop', '-t', '60', 'original') not in self.events),
                                               Status='running', StartedAt='start',
                                               Health=dict(Status='healthy' if healthy else 'unhealthy')))
            if image in self.no_probe:
                del item['State']['Health']
            return json.dumps([item])
        if cmd[1] in ('pull', 'ps', 'stop', 'start'):
            return ''
        raise AssertionError(cmd)

    def test_service_only(self):
        deploy.deploy(self.plan)
        self.assertEqual(self.current, 'after')
        self.assertEqual(self.file.read_text(), self.original.replace('1.0', '1.1'))
        self.assertEqual(next(self.backups.glob('*/compose-0.yml')).read_text(), self.original)
        self.assertEqual(self.tags['homie-rollback:original'], 'before')

    def test_runtime_only_requires_explicit_plan_and_observation(self):
        self.no_probe = {'before', 'after'}
        with self.assertRaisesRegex(deploy.Refused, 'Running service changed'):
            deploy.deploy(self.plan)
        self.assertFalse(any('pull' in cmd for cmd in self.events))
        self.plan['runtime_only'] = True
        with mock.patch('builtins.print') as output:
            deploy.deploy(self.plan)
        self.assertEqual(deploy.time.sleep.call_args_list, [mock.call(3)] * 10)
        self.assertIn('stable container', output.call_args.args[0])
        self.assertNotIn('healthy', output.call_args.args[0])

    def test_check_appears_after_review(self):
        self.plan['runtime_only'] = True
        with self.assertRaisesRegex(deploy.Refused, 'Running service changed'):
            deploy.deploy(self.plan)
        self.assertFalse(any('pull' in cmd for cmd in self.events))

    def test_runtime_only_restart_rolls_back(self):
        self.plan['runtime_only'] = True
        self.no_probe = {'before', 'after'}
        self.restarts = 1
        with self.assertRaisesRegex(deploy.Refused, 'verification failed'):
            deploy.deploy(self.plan)
        self.assertEqual(self.current, 'before')

    def test_runtime_only_still_checks_new_probe(self):
        self.plan['runtime_only'] = True
        self.no_probe = {'before'}
        self.fail = True
        with self.assertRaisesRegex(deploy.Refused, 'verification failed'):
            deploy.deploy(self.plan)
        self.assertEqual(self.current, 'before')

    def test_cannot_lose_health_check(self):
        self.no_probe = {'after'}
        with self.assertRaisesRegex(deploy.Refused, 'verification failed'):
            deploy.deploy(self.plan)
        self.assertEqual(self.current, 'before')

    def test_same_tag_failure_restores_exact_id(self):
        self.plan['to'] = self.plan['from']
        self.fail = True
        with self.assertRaisesRegex(deploy.Refused, 'health'):
            deploy.deploy(self.plan)
        self.assertEqual(self.tags['app:1.0'], 'before')
        self.assertEqual(self.current, 'before')
        self.assertEqual(self.file.read_text(), self.original)

    def pinned(self):
        self.plan['from'] = 'app@sha256:old'
        self.plan['to'] = 'app:1.1@sha256:target'
        self.tags = {'app@sha256:old': 'before', 'app@sha256:target': 'after', 'app:1.1@sha256:target': 'after'}
        self.original = self.original.replace('app:1.0', 'app@sha256:old')
        self.file.write_text(self.original)

    def test_pinned_image_stays_pinned(self):
        self.pinned()
        deploy.deploy(self.plan)
        self.assertEqual(self.current, 'after')
        self.assertIn('"app:1.1@sha256:target" # keep', self.file.read_text())
        self.assertIn(('docker', 'pull', 'app@sha256:target'), self.events)
        self.assertEqual([c[3] for c in self.events if c[:2] == ('docker', 'tag')], ['homie-rollback:original'])

    def test_pinned_failure_rolls_back(self):
        self.pinned()
        self.fail = True
        with self.assertRaisesRegex(deploy.Refused, 'health'):
            deploy.deploy(self.plan)
        self.assertEqual(self.current, 'before')
        self.assertEqual(self.file.read_text(), self.original)
        self.assertEqual([c[3] for c in self.events if c[:2] == ('docker', 'tag')], ['homie-rollback:original'])

    def test_pinned_target_must_match_approval(self):
        self.pinned()
        self.plan['to'] = 'app:1.1@sha256:other'
        with self.assertRaisesRegex(deploy.Refused, 'Invalid target'):
            deploy.deploy(self.plan)
        self.assertFalse(any('pull' in c for c in self.events))

    def test_health_failure_rolls_back_stateless(self):
        self.fail = True
        with self.assertRaisesRegex(deploy.Refused, 'health'):
            deploy.deploy(self.plan)
        self.assertEqual(self.current, 'before')
        self.assertEqual(self.file.read_text(), self.original)

    def writable(self):
        data = self.file.parent / 'app' / 'data'
        data.mkdir(parents=True)
        self.mounts = [dict(Source=str(data), Type='bind', Destination='/config', RW=True)]
        self.plan['mounts'] = [dict(type='bind', destination='/config', supported=True,
                                    source_hash=hashlib.sha256(str(data).encode()).hexdigest())]

    def test_failed_backup_restarts_original(self):
        self.writable()
        self.fail_backup = True
        with self.assertRaisesRegex(RuntimeError, 'archive'):
            deploy.deploy(self.plan)
        self.assertIn(('docker', 'start', 'original'), self.events)
        self.assertFalse(any('up' in c for c in self.events))
        self.assertEqual(self.file.read_text(), self.original)

    def test_never_downgrade_migrated_data(self):
        self.writable()
        self.fail = True
        with self.assertRaisesRegex(deploy.Refused, 'health'):
            deploy.deploy(self.plan)
        self.assertEqual(self.current, 'after')
        self.assertEqual(sum('up' in c for c in self.events), 1)
        self.assertTrue(any('--compare' in c for c in self.events))

    def test_dedicated_app_directory_and_include(self):
        root = self.file.parent
        folder = root / 'config/app'
        folder.mkdir(parents=True)
        self.mounts = [dict(Source=str(folder), Type='bind', Destination='/app/config', RW=True)]
        self.plan['mounts'] = [dict(type='bind', destination='/app/config', supported=True,
                                    source_hash=hashlib.sha256(str(folder).encode()).hexdigest())]
        parent = self.file
        self.file = root / 'compose/app.yml'
        self.file.parent.mkdir()
        self.file.write_text(self.original)
        top = 'include:\n  - compose/app.yml\n'
        parent.write_text(top)
        self.plan['include'] = str(self.file)
        deploy.deploy(self.plan)
        self.assertEqual(self.current, 'after')
        self.assertEqual(parent.read_text(), top)
        self.assertEqual(self.file.read_text(), self.original.replace('1.0', '1.1'))
        self.assertEqual(next(self.backups.glob('*/compose-1.yml')).read_text(), self.original)
        self.assertTrue(any('--compare' in cmd and folder in map(Path, cmd) for cmd in self.events))

    def test_include_forms(self):
        cases = json.loads((Path(__file__).parent / 'compose_includes.json').read_text())
        for text in cases['listed']:
            self.assertEqual(deploy.included(text, 'app.yml'), 1, text)
        for text in cases['not_listed'] + cases['elsewhere']:
            self.assertEqual(deploy.included(text, 'app.yml'), 0, text)

    def test_include_with_comment(self):
        parent = self.file
        self.file = parent.parent / 'compose/app.yml'
        self.file.parent.mkdir()
        self.file.write_text(self.original)
        top = 'include:\n  - compose/app.yml # tunnel, pinned\n'
        parent.write_text(top)
        self.plan['include'] = str(self.file)
        deploy.deploy(self.plan)
        self.assertEqual(self.current, 'after')
        self.assertEqual(parent.read_text(), top)
        self.assertEqual(self.file.read_text(), self.original.replace('1.0', '1.1'))

    def test_windows_line_endings(self):
        self.file.write_bytes(self.original.replace('\n', '\r\n').encode())
        deploy.deploy(self.plan)
        self.assertEqual(self.file.read_bytes(), self.original.replace('\n', '\r\n').replace('1.0', '1.1').encode())

    def test_unapproved_or_shared_path_does_not_stop_service(self):
        self.writable()
        self.mounts[0]['Destination'] = '/media'
        with self.assertRaisesRegex(deploy.Refused, 'Mounts changed'):
            deploy.deploy(self.plan)
        self.plan['mounts'][0]['destination'] = '/media'
        with self.assertRaisesRegex(deploy.Refused, 'custom backup'):
            deploy.deploy(self.plan)
        self.assertFalse(any('stop' in c or 'pull' in c for c in self.events))

    def test_include_outside_project_is_refused(self):
        self.plan['include'] = str(self.file.parent / 'other' / 'app.yml')
        with self.assertRaisesRegex(deploy.Refused, 'Invalid Compose include'):
            deploy.deploy(self.plan)
        self.assertFalse(any('pull' in cmd for cmd in self.events))

    def test_invalid_source(self):
        self.file.write_text('image: ${APP_VERSION}')
        with self.assertRaisesRegex(deploy.Refused, 'Compose editor'):
            deploy.deploy(self.plan)
        self.assertFalse(any('pull' in c for c in self.events))
