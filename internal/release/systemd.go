package release

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
)

// Provisioned by the installer and by the one-time manual upgrade.
// The web server gets access to this socket, never general sudo access.
const socketUnit = `[Unit]
Description=Homie local update requests

[Socket]
ListenStream=` + socket + `
SocketUser=root
SocketGroup=homie
SocketMode=0660
Accept=yes
MaxConnections=1
RemoveOnStop=yes

[Install]
WantedBy=sockets.target
`

const workerUnit = `[Unit]
Description=Install a confirmed Homie release

[Service]
ExecStart=/usr/local/bin/homie update-worker
StandardInput=socket
StandardOutput=socket
StandardError=journal
StateDirectory=homie-updater
StateDirectoryMode=0755
NoNewPrivileges=yes
UMask=0077
`

func InstallWorker(version string) error {
	if os.Geteuid() != 0 || LocalInstaller() == nil {
		return errors.New("run as root on the Linux amd64 Homie guest")
	}
	for name, contents := range map[string]string{"homie-updater.socket": socketUnit, "homie-updater@.service": workerUnit} {
		path := filepath.Join("/etc/systemd/system", name)
		if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
			return err
		}
		if err := os.Chmod(path, 0644); err != nil {
			return err
		}
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--now", "homie-updater.socket"}, {"is-active", "--quiet", "homie-updater.socket"}} {
		cmd := exec.Command("systemctl", args...)
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return err
		}
	}
	job, err := LocalInstaller().exchange(map[string]bool{"probe": true})
	if err != nil {
		return err
	}
	if job.Phase != "ready" || job.Version != version {
		return errors.New("updater did not confirm the installed version")
	}
	return nil
}
