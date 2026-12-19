package release

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"homie/release"
)

const socket = "/run/homie-updater.sock"
const stateFile = "/var/lib/homie-updater/status.json"

var digestRE = regexp.MustCompile("^sha256:[0-9a-f]{64}$")

type Request struct {
	Version string `json:"version"`
	Digest  string `json:"digest"`
}

func (r Request) valid(current string) bool {
	return number(current) != nil && number(r.Version) != nil &&
		slices.Compare(number(r.Version), number(current)) > 0 && digestRE.MatchString(r.Digest)
}

func (r Request) Matches(s Status) bool {
	return s.Available && s.Error == "" && s.Package != "" && r.Version == s.Latest && r.Digest == s.Digest && r.valid(s.Installed)
}

type Job struct {
	Version string `json:"version"`
	Phase   string `json:"phase"`
	Message string `json:"message"`
	Updated int64  `json:"updated"`
}

func (j Job) Active() bool {
	return j.Phase == "download" || j.Phase == "install"
}

// Installer is the server's only interface to the independent systemd worker.
type Installer struct {
	socket, state string
}

func LocalInstaller() *Installer {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return nil
	}
	return &Installer{socket, stateFile}
}

func (i *Installer) Enabled() bool {
	if i == nil {
		return false
	}
	fi, err := os.Stat(i.socket)
	return err == nil && fi.Mode()&os.ModeSocket != 0
}

func (i *Installer) Last() Job {
	var j Job
	if i == nil {
		return j
	}
	data, err := os.ReadFile(i.state)
	if err == nil {
		_ = json.Unmarshal(data, &j)
	}
	if j.Active() && time.Since(time.UnixMilli(j.Updated)) > 6*time.Minute {
		j.Phase, j.Message = "failed", "Update interrupted. Check the installed version and service log before retrying."
	}
	return j
}

func (i *Installer) Start(r Request) (Job, error) {
	j, err := i.exchange(r)
	if err != nil {
		return Job{}, err
	}
	if !j.Active() || j.Version != r.Version {
		return Job{}, errors.New("worker refused the request")
	}
	return j, nil
}

func (i *Installer) exchange(request any) (Job, error) {
	c, err := net.DialTimeout("unix", i.socket, 3*time.Second)
	if err != nil {
		return Job{}, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(8 * time.Second))
	if err = json.NewEncoder(c).Encode(request); err != nil {
		return Job{}, err
	}
	var j Job
	if err = json.NewDecoder(c).Decode(&j); err != nil {
		return Job{}, err
	}
	return j, nil
}

func saveJob(file string, job Job) error {
	data, err := json.Marshal(job)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".update-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Chmod(tmp.Name(), 0644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// Worker runs in its own unit and survives stopping homie.service. systemd
// accepts one local connection at a time. All paths and URLs are fixed here.
func Worker(current string) error {
	conn, err := net.FileConn(os.Stdin)
	if err != nil {
		return err
	}
	defer conn.Close()
	checker := &Checker{client: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	return checker.runWorker(conn, current, stateFile, scripts.Replace)
}

func (c *Checker) runWorker(conn net.Conn, current, state, script string) error {
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	var input struct {
		Request
		Probe bool `json:"probe"`
	}
	if err := json.NewDecoder(io.LimitReader(conn, 1024)).Decode(&input); err != nil {
		return err
	}
	if input.Probe {
		return json.NewEncoder(conn).Encode(Job{Version: current, Phase: "ready"})
	}
	req := input.Request
	if !req.valid(current) {
		return errors.New("invalid version or digest")
	}
	job := Job{Version: req.Version}
	progress := func(phase, message string) error {
		job.Phase, job.Message, job.Updated = phase, message, time.Now().UnixMilli()
		return saveJob(state, job)
	}
	if err := progress("download", "Checking the approved release and downloading the update…"); err != nil {
		return err
	}
	if err := json.NewEncoder(conn).Encode(job); err != nil {
		return progress("failed", "Could not acknowledge the request. No files were changed.")
	}
	// No further dependency on the requesting process or the browser.
	dir, err := os.MkdirTemp(filepath.Dir(state), "stage-")
	if err != nil {
		return progress("failed", "Could not create staging directory. Check free space.")
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err = c.stage(ctx, req, dir); err != nil {
		log.Printf("release verification: %v", err)
		return progress("failed", "Could not verify the GitHub release. No files were changed. Check for updates and retry.")
	}
	if err = progress("install", "Backing up Homie, restarting the service and checking its version…"); err != nil {
		return err
	}
	cmd := exec.Command("/bin/bash", "-c", script, "./replace.sh", "--worker", current)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	log.Print(string(output))
	switch {
	case err == nil && strings.Contains(string(output), "Homie "+req.Version+" is running."):
		return progress("complete", "Installed "+req.Version+" and verified the service.")
	case strings.Contains(string(output), "Verified "+current+" after rollback."):
		return progress("rollback", "The update failed. Homie restored and verified "+current+".")
	default:
		return progress("failed", "Installation failed. Check the service and updater logs before retrying.")
	}
}

// Re-read the public release list independently of the app cache. Never
// accept a URL, filename, token or shell command from the client.
func (c *Checker) stage(ctx context.Context, r Request, dir string) error {
	best, err := c.lookup(ctx, "")
	if err != nil {
		return err
	}
	name := "homie-" + r.Version + "-linux-amd64"
	found := false
	for _, a := range best.Assets {
		if a.Name == name+".tar.gz" && a.Digest == r.Digest {
			found = true
		}
	}
	if best.Tag != r.Version || !found || !digestRE.MatchString(r.Digest) {
		return errors.New("release changed")
	}
	client := http.Client{Transport: c.client.Transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		host := req.URL.Hostname()
		if len(via) > 3 || req.URL.Scheme != "https" || req.URL.User != nil || (host != "github.com" && host != "release-assets.githubusercontent.com" && host != "objects.githubusercontent.com") {
			return errors.New("unexpected release redirect")
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, "GET", downloads+"/download/"+r.Version+"/"+name+".tar.gz", nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("release download failed")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("download HTTP %d", res.StatusCode)
	}
	file, err := os.CreateTemp(dir, "bundle-")
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	const max = 64 << 20
	n, err := io.Copy(io.MultiWriter(hash, file), io.LimitReader(res.Body, max+1))
	if err != nil || n > max || fmt.Sprintf("sha256:%x", hash.Sum(nil)) != r.Digest {
		return errors.New("invalid release checksum or size")
	}
	if _, err = file.Seek(0, 0); err != nil {
		return err
	}
	return unpack(file, dir, name, r.Version)
}

// Only copy known regular files from the verified archive. Map them onto
// fixed local names and bound both total decompression and each payload.
func unpack(in io.Reader, dir, name, version string) error {
	gz, err := gzip.NewReader(in)
	if err != nil {
		return err
	}
	defer gz.Close()
	reader := tar.NewReader(io.LimitReader(gz, 128<<20))
	needed := map[string]int64{"homie": 96 << 20, "lab": 2 << 20, "VERSION": 64}
	for {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeDir && h.Name == name+"/" {
			continue
		}
		base, ok := strings.CutPrefix(h.Name, name+"/")
		if !ok || h.Typeflag != tar.TypeReg || strings.Contains(base, "/") {
			return errors.New("invalid archive entry")
		}
		switch base {
		case "SHA256SUMS", "update.sh", "transfer.sh", "replace.sh":
			continue
		}
		if h.Size < 1 || h.Size > needed[base] {
			return errors.New("unexpected archive payload")
		}
		delete(needed, base)
		f, err := os.OpenFile(filepath.Join(dir, base), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, reader)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
	}
	v, err := os.ReadFile(filepath.Join(dir, "VERSION"))
	if err != nil || len(needed) > 0 || string(v) != version+"\n" {
		return errors.New("invalid release version or missing files")
	}
	return nil
}
