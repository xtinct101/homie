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
        self.stub('pveam', '''
case "$1" in
  available) echo 'system debian-12-standard_test.tar.zst' ;;
  list) echo 'local:vztmpl/debian-12-standard_test.tar.zst' ;;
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

    def run_install(self, *args, guests=''):
        env = dict(os.environ, PATH=str(self.tools) + ':' + os.environ['PATH'],
                   LOG=str(self.log), GUESTS=guests)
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

    def test_invalid_port(self):
        self.assertIn('TCP port', self.run_install('--port', '70000').stderr)
        self.assertFalse(self.log.exists())
