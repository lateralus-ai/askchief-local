// Command askchief-bridge connects local databases to Ask Chief through one
// outbound connection to Ask Chief's relay. See README.md.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"sync"
	"syscall"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/mcp"
	"github.com/lateralus-ai/askchief-local/internal/relay"
)

// version is set at build time (-ldflags "-X main.version=…").
var version = "dev"

func defaultConfigPath() string {
	if runtime.GOOS == "windows" {
		return `C:\ProgramData\AskChief\bridge\config.json`
	}
	return "/etc/askchief-bridge/config.json"
}

func main() {
	path := flag.String("config", defaultConfigPath(), "path to the configuration file")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(*path, log); err != nil {
		log.Error("stopped", "err", err)
		os.Exit(1)
	}
}

func run(path string, log *slog.Logger) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	var sources []db.Source
	for _, c := range cfg.Connections {
		src, err := db.OpenMSSQL(c)
		if err != nil {
			return fmt.Errorf("connection %q: %w", c.Name, err)
		}
		defer src.Close()
		sources = append(sources, src)
	}
	log.Info("starting", "version", version, "relay", cfg.RelayURL, "connections", len(sources))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	client := &relay.Client{
		RelayURL:    cfg.RelayURL,
		Version:     version,
		Server:      mcp.NewServer(version, sources),
		Credentials: &fileCredentials{path: path, cfg: cfg},
		Log:         log,
	}
	return client.Run(ctx)
}

// fileCredentials keeps the bridge's credential in its configuration file.
type fileCredentials struct {
	mu   sync.Mutex
	path string
	cfg  *config.Config
}

func (f *fileCredentials) Current() (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg.EnrollmentToken, f.cfg.BridgeToken
}

func (f *fileCredentials) Enrolled(id, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfg.BridgeID, f.cfg.BridgeToken, f.cfg.EnrollmentToken = id, token, ""
	return f.cfg.Save(f.path)
}

func (f *fileCredentials) Rotated(token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfg.BridgeToken = token
	return f.cfg.Save(f.path)
}
