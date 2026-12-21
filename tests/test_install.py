"""Exercise first-install decisions with fake Proxmox tools and no guest changes."""
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest


class Install(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)
        source = Path(__file__).resolve().parents[1]
        for name in ('install.sh', 'guest-setup.sh', 'bin/lab', 'lab-template/AGENTS.md',
                     'config/claude-settings.json', 'config/codex-config.toml', 'config/codex-homie.rules'):
            (self.root / name).parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(source / name, self.root / name)
        self.tools = self.root / 'fake'
        self.tools.mkdir()
        for name in ('sudo', 'visudo', 'ip', 'homie'):
            self.stub(name, 'exit 0')
        (self.tools / "homie").rename(self.root / "homie")
        self.stub('id', 'echo 0')
        self.stub('pvesh', 'echo 250')
        self.stub('pvesm', 'echo "Name Type Status"; echo "local dir active"')
        self.stub('dpkg-query', 'test -n "$PVE_CONTAINER" && echo "$PVE_CONTAINER"')
        if not shutil.which('dpkg'):
            # macOS contributors do not have dpkg. CI uses the real comparator.
            self.stub('dpkg', '''
test "$1" = --compare-versions && test "$3" = ge &&
test "$(printf '%s\\n' "$2" "$4" | sort -V | tail -1)" = "$2"''')
        self.stub('pveam', '''
case "$1" in
  available) echo "$TEMPLATES" ;;
  list) echo 'local:vztmpl/debian-12-standard_test.tar.zst' ;;
  download) echo "$*" >> "$LOG" ;;
  update) exit 0 ;;
  *) exit 3 ;;
esac''')
        self.stub('pct', '''
echo "$*" >> "$LOG"
case "$1" in
  list) printf 'VMID Status Name\\n%s\\n' "$GUESTS" ;;
  config) printf 'hostname: existing\\nmemory: 4096\\n' ;;
  *) exit 42 ;;
esac''')
        self.log = self.root / 'log'

    def stub(self, name, body):
        tool = self.tools / name
        tool.write_text('#!/bin/sh\n' + body + '\n')
        tool.chmod(0o755)

    def run_install(self, *args, guests='', version='6.0.10',
                    templates='system debian-12-standard_test.tar.zst'):
        env = dict(os.environ, PATH=str(self.tools) + ':' + os.environ['PATH'],
                   LOG=str(self.log), GUESTS=guests, PVE_CONTAINER=version, TEMPLATES=templates)
        return subprocess.run(['bash', self.root / 'install.sh', *args], env=env,
                              text=True, capture_output=True, timeout=5)

    def test_default_never_reuses_guest(self):
        result = self.run_install(guests='250 running homie')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('--into 250', result.stderr)
        self.assertEqual(self.log.read_text().splitlines(), ['list'])

    def test_explicit_guest_only(self):
        result = self.run_install('--into', 'existing', guests='250 running existing')
        self.assertEqual(result.returncode, 42)
        self.assertIn('config 250', self.log.read_text())
        self.assertNotIn('create', self.log.read_text())

    def test_debian_12_fallback(self):
        result = self.run_install()
        self.assertEqual(result.returncode, 42, result.stderr)
        self.assertIn('create 250 local:vztmpl/debian-12-standard_test.tar.zst', self.log.read_text())

    def test_template_compatibility_before_create(self):
        templates = ('system debian-13-standard_13.6-1_amd64.tar.zst\n'
                     'system debian-12-standard_test.tar.zst\n'
                     'system debian-13-standard_13.5-1_amd64.tar.zst')
        for version, supports13 in [('5.3.0', False), ('5.3.1', True), ('6.0.9', False),
                                    ('6.0.10', True), ('6.1.0', True), ('', False)]:
            with self.subTest(version=version):
                self.log.write_text('')
                result = self.run_install(version=version, templates=templates)
                self.assertEqual(result.returncode, 42, result.stderr)
                log = self.log.read_text()
                self.assertEqual(log.count('create '), 1)
                if supports13:
                    self.assertIn('create 250 local:vztmpl/debian-13-standard_13.6-1_amd64.tar.zst', log)
                else:
                    self.assertIn('create 250 local:vztmpl/debian-12-standard_test.tar.zst', log)
                    self.assertNotIn('debian-13', log)

    def test_old_host_without_debian_12_stops_before_download(self):
        result = self.run_install(version='6.0.9', templates='system debian-13-standard_13.6-1_amd64.tar.zst')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('Update pve-container', result.stderr)
        self.assertEqual(self.log.read_text().splitlines(), ['list'])

    def test_invalid_port(self):
        self.assertIn('TCP port', self.run_install('--port', '70000').stderr)
        self.assertFalse(self.log.exists())

    def test_guest_checks_use_service_environment(self):
        # Run the guest script against a temporary filesystem and an installer
        # PATH that cannot see the two npm executables.
        guest = self.root / 'guest-setup.sh'
        script = guest.read_text()
        for folder in ('/home/homie', '/srv/homie', '/etc', '/usr/local', '/var/lib/homie'):
            script = script.replace(folder, str(self.root) + folder)
        guest.write_text(script)
        for folder in ('home/homie/.ssh', 'srv/homie/lab', 'etc/homie',
                       'etc/systemd/system', 'usr/local/bin'):
            (self.root / folder).mkdir(parents=True, exist_ok=True)
        (self.root / 'home/homie/.ssh/id_ed25519').touch()
        for name in ('dirname', 'cat', 'env'):
            (self.tools / name).symlink_to(shutil.which(name))
        for name in ('sed', 'locale-gen', 'install', 'cp', 'chown', 'chmod', 'su', 'grep', 'sshd'):
            self.stub(name, 'exit 0')
        self.stub('apt-get', 'test "$LANG/$LC_ALL" = C.UTF-8/C.UTF-8')
        self.stub('npm', f'test "$3 $4" = "--prefix {self.root}/usr/local"')
        self.stub('systemctl', 'exit 73')
        self.stub('runuser', '''
test "$1 $2 $3" = "-u homie --" || exit 1
shift 3
exec "$@"''')
        for name in ('codex', 'claude'):
            self.stub(name, 'test "$1" = --version && echo ' + name + '-ok')
            (self.tools / name).rename(self.root / 'usr/local/bin' / name)
        for broken in (False, True):
            if broken:
                (self.root / 'usr/local/bin/codex').write_text('#!/bin/sh\nexit 1\n')
            result = subprocess.run([shutil.which('bash'), guest],
                                    env=dict(PATH=str(self.tools), LANG='en_US.UTF-8', NODE_IP='test',
                                             NODE_NAME='test', AGENT_USER='test', MANAGE_SSHD='0', CT_IP='test'),
                                    text=True, capture_output=True, timeout=10)
            self.assertEqual(result.returncode, 73, result.stderr)
            self.assertIn('claude-ok', result.stdout)
            self.assertIn('Environment=PATH=' + str(self.root) + '/usr/local',
                          (self.root / 'etc/systemd/system/homie.service').read_text())
            if broken:
                self.assertIn('could not run codex', result.stderr)
            else:
                self.assertIn('codex-ok', result.stdout)
                self.assertEqual(result.stderr, '')
