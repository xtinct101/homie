// Command homie is the Homie web app: chat with Codex or Claude Code about
// your Proxmox lab, plus light admin pages, served from one LXC.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"homie/config"
	"homie/internal/agent"
	"homie/internal/labview"
	"homie/internal/monitor"
	"homie/internal/release"
	"homie/internal/store"
	"homie/internal/web"
)

var version = "dev"

func main() {
	fs := flag.NewFlagSet("homie", flag.ExitOnError)
	data := fs.String("data", env("HOMIE_DATA", "/var/lib/homie"), "data folder")
	listen := fs.String("listen", env("HOMIE_LISTEN", ":8443"), "address to listen on")
	plain := fs.Bool("http", os.Getenv("HOMIE_HTTP") == "1", "serve plain HTTP (behind a reverse proxy)")
	labDir := fs.String("lab-dir", env("HOMIE_LAB_DIR", "/srv/homie/lab"), "the lab notes folder the agents work in")
	labCfg := fs.String("lab-config", env("HOMIE_LAB_CONFIG", "/etc/homie/lab.json"), "the lab command's config")
	labBin := fs.String("lab", env("HOMIE_LAB_BIN", "lab"), "the lab command")
	base := fs.String("url", os.Getenv("HOMIE_URL"), "the address you open Homie at, for links in alerts")

	cmd := "serve"
	args := os.Args[1:]
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	fs.Parse(args)

	switch cmd {
	case "install-updater":
		if err := release.InstallWorker(version); err != nil {
			log.Fatal(err)
		}
		return
	case "update-worker":
		if err := release.Worker(version); err != nil {
			log.Fatal(err)
		}
		return
	case "serve":
	case "monitor":
		if fs.NArg() == 1 && (fs.Arg(0) == "updates" || fs.Arg(0) == "capabilities") {
			report, err := labview.ReadUpdates(*data)
			if err != nil {
				log.Fatal(err)
			}
			auto, err := store.ReadAutomation(*data)
			if err != nil {
				log.Fatal(err)
			}
			if fs.Arg(0) == "updates" {
				json.NewEncoder(os.Stdout).Encode(struct {
					labview.UpdateReport
					Fresh      bool             `json:"fresh"`
					Automation store.Automation `json:"automation"`
				}{report, report.Fresh(), auto})
			} else {
				info := map[string]any{"update_policy": auto.Policy, "capabilities": agent.Capabilities, "binary_version": version, "last_scan": report.At, "fresh": report.Fresh()}
				rs := release.New(*data, version).Status()
				info["homie_release"] = map[string]any{"latest": rs.Latest, "available": rs.Available, "development": rs.Development, "checked": rs.Checked, "successful": rs.Successful, "error": rs.Error, "url": rs.URL}
				if status, err := monitor.ReadStatus(*data); err == nil {
					info["last_monitor_sample"] = status.Updated
				}
				if b, err := os.ReadFile(filepath.Join(*data, "config.json")); err == nil {
					var cfg store.Config
					if json.Unmarshal(b, &cfg) == nil {
						info["notifications_configured"] = cfg.Notify != ""
						info["lab_reviewed"] = cfg.LearnDone
						if cfg.DailyCheck == "" {
							cfg.DailyCheck = "08:00"
						}
						info["daily_check"] = cfg.DailyCheck
					}
				}
				json.NewEncoder(os.Stdout).Encode(info)
			}
			return
		}
		if fs.NArg() == 1 && fs.Arg(0) == "alerts" {
			status, err := monitor.ReadStatus(*data)
			if err != nil {
				log.Fatal(err)
			}
			json.NewEncoder(os.Stdout).Encode(status)
			return
		}
		if fs.NArg() != 3 || fs.Arg(0) != "history" {
			log.Fatal("usage: homie monitor capabilities | updates | alerts | history <key> <range>")
		}
		mon, err := monitor.Open(*data)
		if err != nil {
			log.Fatal(err)
		}
		pts, err := mon.Chart(fs.Arg(1), fs.Arg(2), time.Now())
		if err != nil {
			log.Fatal(err)
		}
		json.NewEncoder(os.Stdout).Encode(pts)
		return
	case "setup-link":
		st, err := store.Open(*data)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(setupLink(st, *listen, *plain, *base))
		return
	case "reset-password":
		st, err := store.Open(*data)
		if err != nil {
			log.Fatal(err)
		}
		st.UpdateConfig(func(c *store.Config) { c.PasswordHash, c.SetupCode = "", store.SetupCode() })
		fmt.Println("Password cleared. Set a new one here:")
		fmt.Println(setupLink(st, *listen, *plain, *base))
		return
	case "version":
		fmt.Println(version)
		return
	default:
		fmt.Fprintf(os.Stderr, "usage: homie [serve|monitor|setup-link|reset-password|version] [flags]\n")
		os.Exit(2)
	}

	st, err := store.Open(*data)
	if err != nil {
		log.Fatal(err)
	}
	mon, err := monitor.Open(*data)
	if err != nil {
		log.Fatal(err)
	}
	pol := agent.NewPolicy(*labDir, *labCfg)
	if pol.DataDir, err = filepath.Abs(*data); err != nil {
		log.Fatal(err)
	}
	edited, err := config.Refresh(pol.Home)
	if err != nil {
		log.Printf("refresh assistant settings: %v", err)
	}
	for _, f := range edited {
		log.Printf("%s was changed by hand and is left as it is; compare it with the one in this release", f)
	}
	codex := agent.NewCodex(env("HOMIE_CODEX", "codex"), *labDir)
	claude := agent.NewClaude(env("HOMIE_CLAUDE", "claude"), *labDir, func() string { return st.Config().ClaudeToken })
	claude.SaveToken = func(tok string) error {
		return st.UpdateConfig(func(c *store.Config) { c.ClaudeToken = tok })
	}
	mgr := agent.NewManager(st, pol, codex, claude)
	host, _ := os.Hostname()
	srv := &web.Server{
		Installer: release.LocalInstaller(),
		Releases:  release.New(*data, version),
		Store:     st, Agents: mgr, Codex: codex, Claude: claude, Policy: pol, LabDir: *labDir, Version: version,
		Lab:     labview.New(*labBin, host, pol.ProtectedNames),
		Monitor: mon,
		BaseURL: strings.TrimRight(baseURL(*listen, *plain, *base), "/"),
	}
	if err := srv.Lab.LoadUpdates(*data); err != nil {
		log.Printf("load image updates: %v", err)
	}
	mgr.Notify = func(title, body, link string) { srv.Notify(title, body, link, 4) }

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv.Start(ctx)

	hs := &http.Server{Addr: *listen, Handler: srv.Handler(), ReadHeaderTimeout: 20 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		hs.Shutdown(sctx)
	}()
	if st.Config().PasswordHash == "" {
		log.Printf("first run: open %s", setupLink(st, *listen, *plain, *base))
	}
	if *plain {
		log.Printf("Homie %s on http://%s", version, *listen)
		err = hs.ListenAndServe()
	} else {
		cert, key, cerr := ensureCert(*data)
		if cerr != nil {
			log.Fatal(cerr)
		}
		hs.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		log.Printf("Homie %s on https://%s", version, *listen)
		err = hs.ListenAndServeTLS(cert, key)
	}
	if err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func baseURL(listen string, plain bool, base string) string {
	if base != "" {
		return base
	}
	_, port, _ := net.SplitHostPort(listen)
	scheme := "https"
	if plain {
		scheme = "http"
	}
	return fmt.Sprintf("%s://%s:%s", scheme, lanIP(), port)
}

func setupLink(st *store.Store, listen string, plain bool, base string) string {
	cfg := st.Config()
	u := strings.TrimRight(baseURL(listen, plain, base), "/")
	if cfg.SetupCode == "" {
		return u + "/"
	}
	return u + "/setup?code=" + cfg.SetupCode
}

// lanIP is this machine's first private IPv4 address.
func lanIP() string {
	addrs, _ := net.InterfaceAddrs()
	var fallback string
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok || n.IP.IsLoopback() || n.IP.To4() == nil {
			continue
		}
		if n.IP.IsPrivate() {
			return n.IP.String()
		}
		if fallback == "" {
			fallback = n.IP.String()
		}
	}
	if fallback != "" {
		return fallback
	}
	return "localhost"
}

// ensureCert makes a self-signed certificate for this machine's names and
// addresses on first start.
func ensureCert(dir string) (string, string, error) {
	certPath, keyPath := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	if _, err := os.Stat(certPath); err == nil {
		return certPath, keyPath, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	host, _ := os.Hostname()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "Homie on " + host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{host, "localhost"},
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			tmpl.IPAddresses = append(tmpl.IPAddresses, n.IP)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return "", "", err
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return "", "", err
	}
	return certPath, keyPath, nil
}
