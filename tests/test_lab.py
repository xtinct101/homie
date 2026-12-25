import importlib.machinery
import importlib.util
import json
import os
import shlex
import tempfile
import unittest
from unittest import mock

HERE = os.path.dirname(os.path.abspath(__file__))
_loader = importlib.machinery.SourceFileLoader("lab", os.path.join(HERE, "..", "bin", "lab"))
_spec = importlib.util.spec_from_loader("lab", _loader)
lab = importlib.util.module_from_spec(_spec)
_loader.exec_module(lab)


def ro(cmd):
    return lab.read_only_reason(shlex.split(cmd))


class ReadOnly(unittest.TestCase):
    def test_allowed(self):
        for cmd in [
            "docker ps -a",
            "docker logs --tail 200 jellyfin",
            "docker compose -f /home/operator/docker/compose.yml ps",
            "docker compose --project-directory /x config",
            "docker container inspect sonarr",
            "docker stats --no-stream",
            "cat /home/operator/docker/compose.yml",
            "df -h",
            "journalctl -u docker --since today --no-pager",
            "systemctl status docker",
            "systemctl --failed",
            "pct list",
            "qm config 120",
            "qm guest cmd 120 network-get-interfaces",
            "pvesh get /cluster/resources",
            "ip -br addr",
            "find /home -name '*.yml'",
            "curl -sS http://localhost:8096/health",
            "ping -c 1 192.0.2.1",
            "top -b -n 1",
            "zpool status",
            "ufw status",
            "iptables -L -n",
        ]:
            self.assertIsNone(ro(cmd), cmd)

    def test_refused(self):
        for cmd in [
            "docker compose up -d",
            "docker compose -f x.yml down",
            "docker rm -f x",
            "docker restart jellyfin",
            "docker logs -f jellyfin",
            "docker stats",
            "docker volume rm data",
            "docker network create x",
            "rm -rf /tmp/x",
            "systemctl restart docker",
            "pct stop 110",
            "pct exec 110 -- rm -rf /",
            "qm guest cmd 120 shutdown",
            "qm start 120",
            "pvesh set /nodes/x",
            "pvesh create /x",
            "find / -name x -delete",
            "find / -exec rm {} ;",
            "journalctl --vacuum-time=1d",
            "tail -f /var/log/syslog",
            "ip link set eth0 down",
            "iptables -F",
            "curl -X POST http://x",
            "curl -o /etc/x http://x",
            "sudo cat /etc/shadow",
            "sh -c 'ls'",
            "bash",
            "apt install x",
            "ufw disable",
            "zfs destroy pool/x",
            "ping 1.1.1.1",
            "tee /etc/x",
            "sed -i s/a/b/ f",
        ]:
            self.assertIsNotNone(ro(cmd), cmd)


class SharedCases(unittest.TestCase):
    """The app's policy runs the same cases, so the two keep the same rules."""

    with open(os.path.join(HERE, "policy_cases.json")) as f:
        cases = json.load(f)

    def test_read(self):
        for cmd in self.cases["read"]:
            self.assertIsNone(ro(cmd), cmd)

    def test_write(self):
        for cmd in self.cases["write"]:
            self.assertIsNotNone(ro(cmd), cmd)

    def test_blocked(self):
        for cmd in self.cases["blocked"]:
            self.assertIsNotNone(lab.blocked_reason(shlex.join(shlex.split(cmd))), cmd)
            self.assertIsNotNone(lab.blocked_reason("cd /srv && " + cmd), cmd)
            self.assertIsNotNone(ro(cmd), cmd)
        for cmd in self.cases["allowed_change"] + self.cases["delete"]:
            self.assertIsNone(lab.blocked_reason(cmd), cmd)
            self.assertIsNotNone(ro(cmd), cmd)

    def test_only_lab_has_these(self):
        for cmd in ["systemctl -s status kill x", "zpool iostat -c x", "zpool events -c", "sensors -s", "nft 'list ruleset; flush ruleset'",
                    "nft list ruleset ';' flush ruleset", "iptables --app INPUT", "iptables-save -f /tmp/x", "smartctl --sma=on /dev/sda",
                    "apt -o Dpkg::Pre-Invoke::=x list", "resolvectl dns eth0 192.0.2.1", "docker inspect -f '{{json .Config}}' x",
                    "docker compose config --environment"]:
            self.assertIsNotNone(ro(cmd), cmd)
        for cmd in ["systemctl -n 5 status docker", "systemctl --no-pager --type service list-units", "nft list ruleset", "nft -a list ruleset",
                    "iptables -t nat -L -n -v --line-numbers", "smartctl -a /dev/sda", "resolvectl dns", "zpool status -v", "timedatectl show"]:
            self.assertIsNone(ro(cmd), cmd)


class HidePasswords(unittest.TestCase):
    def test_inspect(self):
        text = json.dumps([{"Id": "x", "Args": ["--password", "s3cret", "--port", "80"], "State": {"Status": "running"},
                            "Config": {"Env": ["TZ=UTC", "DB_URL=postgres://a:s3cret@db/x", "PASS=s3cret"], "Cmd": ["run", "--token=s3cret"],
                                       "Labels": {"app.auth": "s3cret", "com.docker.compose.project": "media"}}}])
        out = lab.hide_inspect(text)
        self.assertNotIn("s3cret", out)
        data = json.loads(out)[0]
        self.assertEqual(data["Config"]["Env"][0], "TZ=UTC")
        self.assertEqual(data["State"]["Status"], "running")
        self.assertEqual(data["Config"]["Labels"]["com.docker.compose.project"], "media")
        self.assertNotIn("s3cret", lab.hide_inspect("s3cret not json"))

    def test_compose(self):
        text = """name: media
services:
  web:
    build:
      args:
        KEY: s3cret
    command:
      - --api-key=s3cret
      - --port=80
    environment:
      DB_PASSWORD: s3cret
      EMPTY: null
      LONG: |-
        s3cret line
        s3cret again
      TZ: UTC
    image: web:1
    volumes:
      - type: bind
        source: /srv/web
  old:
    environment:
    - TOKEN=s3cret
    image: old:1
configs:
  a:
    content: |
      s3cret
    name: a
"""
        out = lab.hide_config(text)
        self.assertNotIn("s3cret", out)
        for keep in ("TZ: UTC", "image: web:1", "source: /srv/web", "image: old:1", "name: a", "--port=80", "DB_PASSWORD:", "- TOKEN="):
            self.assertIn(keep, out)
        out = lab.hide_config(json.dumps({"services": {"web": {"environment": {"A": "s3cret", "TZ": "UTC"}, "image": "web:1"}}}))
        self.assertNotIn("s3cret", out)
        self.assertIn("web:1", out)

    def test_filter_choice(self):
        self.assertIs(lab.read_filter(["docker", "inspect", "x"]), lab.hide_inspect)
        self.assertIs(lab.read_filter(["docker", "container", "inspect", "x"]), lab.hide_inspect)
        self.assertIs(lab.read_filter(shlex.split("docker compose -p x config")), lab.hide_config)
        for cmd in ("docker ps", "docker inspect -f '{{.Id}}' x", "docker compose -p x config --services", "ls"):
            self.assertIsNone(lab.read_filter(shlex.split(cmd)), cmd)

    def test_search_skips_secret_files(self):
        with tempfile.TemporaryDirectory() as d:
            for name in (".env", "app.env.local", "compose.yml", "db_password.txt"):
                with open(os.path.join(d, name), "w") as f:
                    f.write("needle\n")
            for argv in (["grep", "-rl", "needle", d], ["grep", "-r", "-l", "-e", "needle", "--", d]):
                out = lab.subprocess.run(lab.skip_secret_files(argv), capture_output=True, text=True).stdout
                self.assertEqual(out.split(), [os.path.join(d, "compose.yml")])
        self.assertEqual(lab.skip_secret_files(["grep", "x", "f"]), ["grep", "x", "f"])


class ProtectedTargets(unittest.TestCase):
    cfg = {"node_ssh": "pve", "guest_timeout": 300, "protected": ["payments", "vault"]}
    everyone = [
        {"vmid": 115, "type": "lxc", "name": "payments-db", "status": "running", "node": "n"},
        {"vmid": 110, "type": "lxc", "name": "media", "status": "running", "node": "n"},
        {"vmid": 111, "type": "lxc", "name": "apps", "status": "running", "node": "n"},
    ]
    vault = "abcdef123456" + "0" * 52

    def hit(self, target, text, docker=None):
        g = {"type": "node", "vmid": None, "name": "node"} if target == "node" else next(x for x in self.everyone if x["name"] == target)

        def ssh(cfg, remote, stdin=None, capture=False):
            if docker is not None:
                return docker
            rows = f"{self.vault}\tvault\tsafe\tserver\t/srv/safe\t/srv/safe/compose.yml\n" + "9" * 64 + "\tsonarr\ttv\tsonarr\t/srv/tv\t/srv/tv/compose.yml\n"
            return lab.subprocess.CompletedProcess([], 0, (rows if " 111 " in remote else "").encode(), b"")

        with mock.patch.object(lab, "guests", return_value=self.everyone), mock.patch.object(lab, "ssh", side_effect=ssh):
            return lab.protected_target(self.cfg, g, text)

    def test_by_guest_number(self):
        for text in ("pct stop 115", "pct shutdown 115 --timeout 60", "pct set 115 -memory 512", "pvesh create /nodes/n/lxc/115/status/stop",
                     "pct 'stop' 115", "for i in 110 115; do pct stop $i; done", "pct list | awk '{print $1}' | xargs -n1 pct stop",
                     "pvesh create /nodes/n/stopall", "pvesh create /nodes/n/status -command reboot", "reboot", "for i in $(seq 110 120); do pct reboot $i; done"):
            self.assertEqual(self.hit("node", text), "payments-db", text)
        for text in ("pct stop 110", "pct start 110", "pct snapshot 115 before", "pct config 115", "pct set 110 -memory 1150", "df -h",
                     "pvesh create /nodes/n/lxc/110/status/reboot"):
            self.assertIsNone(self.hit("node", text), text)

    def test_containers_inside(self):
        self.assertEqual(self.hit("node", "pct reboot 111"), "vault")
        for text in ("docker stop abcdef12", "docker restart $(docker ps -q)", "docker ps -q | xargs docker stop", "reboot", "systemctl restart docker",
                     "cd /srv/safe && docker compose restart", "docker compose -p safe down", "docker-compose -f /srv/safe/compose.yml up -d",
                     "docker compose -p safe restart server"):
            self.assertEqual(self.hit("apps", text), "vault", text)
        for text in ("docker restart sonarr", "docker stop 99999999", "cd /srv/tv && docker compose up -d", "docker compose -p tv down", "docker ps",
                     "docker compose -p safe restart other", "systemctl restart nginx", "ls /srv/safe"):
            self.assertIsNone(self.hit("apps", text), text)

    def test_unknown_is_not_safe(self):
        broken = lab.subprocess.CompletedProcess([], 255, b"", b"ssh: connection reset")
        with self.assertRaisesRegex(lab.LabError, "can't check"):
            self.hit("apps", "docker stop abc", broken)
        none = lab.subprocess.CompletedProcess([], 127, b"", b"sh: docker: not found")
        self.assertIsNone(self.hit("apps", "reboot", none))


class Blocked(unittest.TestCase):
    def test_blocked(self):
        for text in [
            "docker compose up -d --remove-orphans",
            "pct destroy 110",
            "qm destroy 120 --purge",
            "docker system prune -a --volumes",
            "docker volume rm media_config",
            "docker compose down -v",
            "rm -rf /",
            "rm -fr /*",
            "mkfs.ext4 /dev/sdb1",
            "zpool destroy tank",
            "dd if=/dev/zero of=/dev/sda",
        ]:
            self.assertIsNotNone(lab.blocked_reason(text), text)

    def test_not_blocked(self):
        for text in [
            "docker compose up -d",
            "docker compose down",
            "rm -rf /tmp/build",
            "systemctl restart docker",
            "docker system prune -f",
        ]:
            self.assertIsNone(lab.blocked_reason(text), text)

    def test_protected(self):
        self.assertEqual(lab.protected_hit("docker restart PAYMENTS-live", ["payments-live"]), "payments-live")
        self.assertIsNone(lab.protected_hit("docker restart sonarr", ["payments-live"]))


class Remote(unittest.TestCase):
    cfg = {"node_ssh": "pve", "guest_timeout": 300, "protected": []}

    def test_lxc_quotes_args(self):
        g = {"type": "lxc", "vmid": 110, "name": "media"}
        cmd = lab.remote_command(self.cfg, g, ["cat", "x; rm -rf /"])
        self.assertEqual(cmd, "sudo pct exec 110 -- cat 'x; rm -rf /'")

    def test_qemu(self):
        g = {"type": "qemu", "vmid": 120, "name": "vm"}
        self.assertEqual(lab.remote_command(self.cfg, g, ["docker", "ps"]), "sudo qm guest exec 120 --timeout 300 -- docker ps")
        self.assertIn("--pass-stdin 1", lab.remote_command(self.cfg, g, ["sh"], stdin=True))

    def test_node_sudo_only_for_pve_tools(self):
        g = {"type": "node", "vmid": None, "name": "node"}
        self.assertEqual(lab.remote_command(self.cfg, g, ["pct", "list"]), "sudo pct list")
        self.assertEqual(lab.remote_command(self.cfg, g, ["df", "-h"]), "df -h")


class Main(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp()
        cfg = os.path.join(self.dir, "lab.json")
        with open(cfg, "w") as f:
            json.dump({"node_ssh": "pve", "protected": ["payments-live"]}, f)
        self.p = mock.patch.object(lab, "CONFIG", cfg)
        self.p.start()
        self.guests = mock.patch.object(lab, "guests", return_value=[
            {"vmid": 110, "type": "lxc", "name": "media", "status": "running", "node": "n"},
            {"vmid": 116, "type": "lxc", "name": "dev", "status": "running", "node": "n"},
        ])
        self.guests.start()

    def tearDown(self):
        self.p.stop()
        self.guests.stop()

    def test_ro_refuses_writes(self):
        with self.assertRaisesRegex(lab.LabError, "not read-only"):
            lab.main(["ro", "media", "--", "docker", "restart", "x"])

    def test_run_refuses_orphans(self):
        with self.assertRaisesRegex(lab.LabError, "remove-orphans"):
            lab.main(["run", "media", "--", "docker", "compose", "up", "-d", "--remove-orphans"])

    def test_protected_needs_flag(self):
        with self.assertRaisesRegex(lab.LabError, "protected"):
            lab.main(["run", "dev", "--", "docker", "restart", "payments-live"])
        with mock.patch.object(lab, "execute", return_value=0) as ex:
            self.assertEqual(lab.main(["run", "--protected", "dev", "--", "docker", "restart", "payments-live"]), 0)
            ex.assert_called_once()

    def test_protected_by_number(self):
        with mock.patch.object(lab, "guests", return_value=[{"vmid": 115, "type": "lxc", "name": "payments-live", "status": "running", "node": "n"}]), \
                mock.patch.object(lab, "execute", return_value=0) as ex:
            with self.assertRaisesRegex(lab.LabError, "'payments-live' is protected"):
                lab.main(["run", "node", "--", "pct", "stop", "115"])
            self.assertEqual(lab.main(["run", "--protected", "node", "--", "pct", "stop", "115"]), 0)
            self.assertEqual(lab.main(["run", "node", "--", "pct", "snapshot", "115", "x"]), 0)
            self.assertEqual(ex.call_count, 2)
            for flag in ([], ["--protected"]):
                with self.assertRaisesRegex(lab.LabError, "name the guest"):
                    lab.main(["run", *flag, "node", "--", "pct", "exec", "115", "--", "reboot"])

    def test_ro_runs_by_name(self):
        with mock.patch.object(lab, "execute", return_value=0) as ex:
            lab.main(["ro", "media", "--", "docker", "ps"])
            g, argv = ex.call_args.args[1], ex.call_args.args[2]
            self.assertEqual(g["vmid"], 110)
            self.assertEqual(argv, ["docker", "ps"])

    def test_sensitive_put_does_not_touch_git(self):
        with mock.patch.object(lab, "execute", return_value=0) as ex, mock.patch.object(lab, "git") as git, mock.patch("sys.stdout"):
            for name in (".env", "app.env.local", "auth.json", "secrets/token"):
                lab.put({}, {"type":"lxc"}, "/app/" + name, b"test")
            self.assertEqual(ex.call_count, 4)
            git.assert_not_called()

    def test_stdin_for_compose_save(self):
        with mock.patch.object(lab, "execute", return_value=0) as ex, mock.patch("sys.stdin") as stdin:
            stdin.buffer.read.return_value = b"sample"
            lab.main(["sh", "--protected", "--stdin", "dev", "cat"])
            self.assertEqual(ex.call_args.kwargs["stdin"], b"sample")

    def test_unknown_guest(self):
        with self.assertRaisesRegex(lab.LabError, "no guest"):
            lab.main(["ro", "nope", "--", "ls"])


class Monitor(unittest.TestCase):
    def test_usage(self):
        for rest in ([], ["--data"], ["history", "/etc", "7d"], ["history", "node/a", "45d"]):
            with self.assertRaisesRegex(lab.LabError, "usage"):
                lab.monitor(rest)

    def test_read(self):
        with mock.patch.object(lab.subprocess, "run") as run:
            lab.monitor(["history", "guest/110", "24h"])
            run.assert_called_once_with(["homie", "monitor", "history", "guest/110", "24h"])

    def test_native_reports(self):
        for name in ("updates", "capabilities"):
            with mock.patch.object(lab.subprocess, "run") as run:
                lab.monitor([name])
                run.assert_called_once_with(["homie", "monitor", name])
            with self.assertRaises(lab.LabError):
                lab.monitor([name, "--data=/tmp"])

    def test_stats(self):
        self.assertIsNone(ro("docker stats --no-stream --no-trunc --format '{{json .}}'"))
        self.assertIsNotNone(ro("docker stats"))


if __name__ == "__main__":
    unittest.main()
