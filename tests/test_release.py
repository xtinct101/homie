"""Exercise the guest-side release script with temporary files and fake systemd."""
import hashlib
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


class ReleaseInstall(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)
        self.tools = self.root / 'tools'
        self.bin = self.root / 'installed'
        self.tools.mkdir()
        self.bin.mkdir()
        script = (Path(__file__).resolve().parents[1] / 'release/replace.sh').read_text()
        script = script.replace('/usr/local/bin', '"$FIXTURE/installed"')
        script = script.replace('/run/homie-release.lock', '"$FIXTURE/lock"')
        script = script.replace('/var/backups/homie', '"$FIXTURE/backups"')
        self.script = self.root / 'replace.sh'
        self.script.write_text(script)
        self.executable(self.tools / 'flock', 'exit 0')
        self.executable(self.tools / 'sleep', 'exit 0')
        self.executable(self.tools / 'uname', 'echo x86_64')
        self.executable(self.tools / 'systemctl', '''
echo "$1" >> "$FIXTURE/events"
if [ "$1" = show ]; then echo "HOME=/home/homie HOMIE_LISTEN=:8443"; fi
''')
        self.executable(self.tools / 'curl', '''
version=$("$FIXTURE/installed/homie" version)
if [ -f "$FIXTURE/unhealthy" ] && [ "$version" = v2.1.0 ]; then exit 1; fi
printf '{"version":"%s","needs_setup":false}' "$version"
''')
        self.executable(self.bin / 'homie', 'echo v2.0.0')
        self.executable(self.bin / 'lab', 'echo previous')
        self.executable(self.root / 'homie', 'echo v2.1.0')
        self.executable(self.root / 'lab', 'echo next')
        (self.root / 'VERSION').write_text('v2.1.0\n')
        checks = ''.join(f'{hashlib.sha256((self.root / name).read_bytes()).hexdigest()}  {name}\n'
                         for name in ('VERSION','homie','lab','replace.sh'))
        (self.root / 'SHA256SUMS').write_text(checks)

    def executable(self, path, content):
        path.write_text('#!/bin/sh\n' + content + '\n')
        path.chmod(0o755)

    def install(self):
        env = dict(os.environ, PATH=str(self.tools)+':'+os.environ['PATH'], FIXTURE=str(self.root))
        return subprocess.run(['bash', self.script], cwd=self.root, env=env,
                              text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)

    def test_manual_upgrade(self):
        result = self.install()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('v2.1.0', (self.bin/'homie').read_text())
        self.assertIn('next', (self.bin/'lab').read_text())
        self.assertIn('v2.0.0', next((self.root/'backups').glob('*/homie')).read_text())
        self.assertEqual(self.install().returncode, 0)
        self.assertEqual((self.root/'events').read_text().count('stop'), 1)

    def test_bad_health_restores_both_files(self):
        (self.root/'unhealthy').touch()
        result = self.install()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('Verified v2.0.0 after rollback', result.stdout)
        self.assertIn('previous', (self.bin/'lab').read_text())
        self.assertIn('v2.0.0', (self.bin/'homie').read_text())

    def test_corrupt_asset_never_stops_service(self):
        (self.root/'lab').write_text('corrupt')
        self.assertNotEqual(self.install().returncode, 0)
        self.assertFalse((self.root/'events').exists())
