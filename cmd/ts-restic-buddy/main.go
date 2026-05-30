package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"strings"

	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tsnet"

	"ts-restic-buddy/internal/buddy"
)

func main() {
	var configPath string
	var printExample bool
	flag.StringVar(&configPath, "config", "config.json", "path to JSON config")
	flag.BoolVar(&printExample, "print-example-config", false, "print an example JSON config and exit")
	flag.Parse()

	if printExample {
		fmt.Print(exampleConfig)
		return
	}

	cfg, err := loadConfig(configPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	if cfg.AuthKey == "" {
		cfg.AuthKey = os.Getenv("TS_AUTHKEY")
	}

	ts := &tsnet.Server{
		Hostname: cfg.Hostname,
		Dir:      cfg.StateDir,
		AuthKey:  cfg.AuthKey,
		UserLogf: log.Printf,
	}
	defer ts.Close()

	localClient, err := ts.LocalClient()
	if err != nil {
		log.Fatalf("tailscale local client: %v", err)
	}

	opts, err := cfg.ServerOptions(tailscaleIdentity{client: localClient})
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	opts.Logger = log.Default()

	handler, err := buddy.NewServer(opts)
	if err != nil {
		log.Fatalf("server: %v", err)
	}

	ctx := context.Background()
	status, err := ts.Up(ctx)
	if err != nil {
		log.Fatalf("tailscale up: %v", err)
	}

	var listeners []namedListener
	if cfg.Serve.Enabled {
		serveLn, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			log.Fatalf("listen for tailscale serve backend: %v", err)
		}
		defer serveLn.Close()

		serveURL, err := enableTailscaleServe(ctx, localClient, status, cfg, serveLn.Addr().String())
		if err != nil {
			log.Fatalf("enable tailscale serve: %v", err)
		}
		log.Printf("tailscale serve enabled at %s", serveURL)
		log.Printf("restic repository URL example: rest:%s/laptop", serveURL)

		listeners = append(listeners, namedListener{name: "tailscale serve backend", listener: serveLn})
	}

	ln, err := ts.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	listeners = append(listeners, namedListener{name: "direct tailscale listener", listener: ln})

	log.Printf("serving restic over Tailscale as %s%s", cfg.Hostname, cfg.ListenAddr)
	log.Printf("restic repository URL example: rest:http://%s%s/laptop", cfg.Hostname, cfg.ListenAddr)
	if err := serveListeners(listeners, handler); err != nil {
		log.Fatalf("serve: %v", err)
	}
}

func loadConfig(path string) (buddy.Config, error) {
	cfg, err := buddy.LoadConfig(path)
	if err == nil {
		return cfg, nil
	}
	if os.IsNotExist(err) && path == "config.json" {
		return buddy.DefaultConfig(), nil
	}
	return buddy.Config{}, err
}

type tailscaleIdentity struct {
	client *local.Client
}

func (t tailscaleIdentity) Identity(ctx context.Context, r *http.Request) (buddy.Identity, error) {
	if identity, ok := identityFromServeHeaders(r); ok {
		return identity, nil
	}

	who, err := t.client.WhoIs(ctx, r.RemoteAddr)
	if err != nil {
		return buddy.Identity{}, err
	}

	identity := buddy.Identity{}
	if who.UserProfile != nil {
		identity.LoginName = who.UserProfile.LoginName
	}
	if who.Node != nil {
		identity.NodeName = who.Node.Name
	}
	return identity, nil
}

type namedListener struct {
	name     string
	listener net.Listener
}

func serveListeners(listeners []namedListener, handler http.Handler) error {
	errc := make(chan error, len(listeners))
	for _, nl := range listeners {
		nl := nl
		go func() {
			err := http.Serve(nl.listener, handler)
			if err != nil && err != http.ErrServerClosed {
				errc <- fmt.Errorf("%s: %w", nl.name, err)
			}
		}()
	}
	return <-errc
}

func enableTailscaleServe(ctx context.Context, client *local.Client, status *ipnstate.Status, cfg buddy.Config, backendAddr string) (string, error) {
	hostname, err := serveHostname(cfg.Serve.Hostname, status)
	if err != nil {
		return "", err
	}
	if len(status.CertDomains) == 0 {
		return "", fmt.Errorf("Tailscale Serve HTTPS requires Tailscale HTTPS to be enabled for this tailnet")
	}
	if !hasCertDomain(status.CertDomains, hostname) {
		return "", fmt.Errorf("serve hostname %q is not a Tailscale HTTPS cert domain for this node; available domains: %s", hostname, strings.Join(status.CertDomains, ", "))
	}

	sc, err := client.GetServeConfig(ctx)
	if err != nil {
		return "", err
	}
	if sc == nil {
		sc = new(ipn.ServeConfig)
	}

	sc.SetWebHandler(&ipn.HTTPHandler{Proxy: backendAddr}, hostname, cfg.Serve.HTTPSPort, "/", true, magicDNSSuffix(status))
	if err := client.SetServeConfig(ctx, sc); err != nil {
		return "", err
	}
	return serveURL(hostname, cfg.Serve.HTTPSPort), nil
}

func serveHostname(configured string, status *ipnstate.Status) (string, error) {
	hostname := strings.TrimSuffix(strings.TrimSpace(configured), ".")
	if hostname == "" && status.Self != nil {
		hostname = strings.TrimSuffix(strings.TrimSpace(status.Self.DNSName), ".")
	}
	if hostname == "" {
		return "", fmt.Errorf("serve.hostname is required")
	}
	if strings.Contains(hostname, ".") {
		return hostname, nil
	}

	suffix := strings.TrimSuffix(strings.TrimSpace(magicDNSSuffix(status)), ".")
	if suffix == "" {
		return "", fmt.Errorf("serve hostname %q is not fully qualified and the tailnet MagicDNS suffix is unavailable", hostname)
	}
	return hostname + "." + suffix, nil
}

func magicDNSSuffix(status *ipnstate.Status) string {
	if status == nil {
		return ""
	}
	if status.CurrentTailnet != nil {
		return status.CurrentTailnet.MagicDNSSuffix
	}
	return status.MagicDNSSuffix
}

func hasCertDomain(domains []string, hostname string) bool {
	hostname = strings.TrimSuffix(hostname, ".")
	for _, domain := range domains {
		if strings.TrimSuffix(domain, ".") == hostname {
			return true
		}
	}
	return false
}

func serveURL(hostname string, port uint16) string {
	if port == 443 {
		return "https://" + hostname
	}
	return fmt.Sprintf("https://%s:%d", hostname, port)
}

func identityFromServeHeaders(r *http.Request) (buddy.Identity, bool) {
	if !isLoopbackRemote(r.RemoteAddr) {
		return buddy.Identity{}, false
	}
	login := decodeTailscaleHeader(r.Header.Get("Tailscale-User-Login"))
	if strings.TrimSpace(login) == "" {
		return buddy.Identity{}, false
	}
	return buddy.Identity{
		LoginName: login,
	}, true
}

func isLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func decodeTailscaleHeader(value string) string {
	decoded, err := new(mime.WordDecoder).DecodeHeader(value)
	if err != nil {
		return value
	}
	return decoded
}

const exampleConfig = `{
  "hostname": "restic-buddy",
  "state_dir": "./state/tsnet",
  "data_dir": "./data",
  "listen_addr": ":8000",
  "serve": {
    "enabled": true,
    "hostname": "restic-buddy",
    "https_port": 443
  },
  "default_quota": "100GiB",
  "append_only": true,
  "allow_unknown_users": true,
  "allow_repository_delete": false,
  "users": {
    "friend@example.com": {
      "quota": "500GiB"
    },
    "old-device-owner@example.com": {
      "quota": "0B",
      "disabled": true
    }
  }
}
`
