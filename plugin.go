package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"sync"

	"github.com/pkg/errors"
)

type Plugin struct {
	cfg     *Config
	gameDir string

	server *http.Server

	// precachedFiles is written by the engine hooks (game thread) and read
	// by the HTTP handler goroutines, therefore it is guarded by precachedMu.
	precachedMu    sync.RWMutex
	precachedFiles map[string]struct{}
}

func NewPlugin() *Plugin {
	return &Plugin{}
}

func (p *Plugin) SetConfig(cfg *Config) {
	p.cfg = cfg
}

func (p *Plugin) SetGameDir(gameDir string) {
	p.gameDir = gameDir
}

func (p *Plugin) GameDir() string {
	return p.gameDir
}

func (p *Plugin) Init() error {
	return nil
}

// AppendPrecached remembers a path that the server has sent to the engine's
// precache. Called from the engine hooks, i.e. from the game thread.
func (p *Plugin) AppendPrecached(filePath string) {
	if p.cfg == nil || !p.cfg.ServePrecached {
		return
	}

	filePath = normalizeResourcePath(filePath)
	if filePath == "" {
		return
	}

	p.precachedMu.Lock()
	defer p.precachedMu.Unlock()

	if p.precachedFiles == nil {
		p.precachedFiles = make(map[string]struct{}, 250)
	}

	p.precachedFiles[filePath] = struct{}{}

	// Precache the whole parent directory chain, so that directory
	// listings and files next to a precached file are allowed too.
	for dir := path.Dir(filePath); dir != "." && dir != "/" && dir != ""; dir = path.Dir(dir) {
		p.precachedFiles[dir] = struct{}{}
	}
}

// IsPrecached reports whether the path was precached by the server.
// When servePrecached is disabled, every path is considered allowed.
func (p *Plugin) IsPrecached(filePath string) bool {
	if p.cfg == nil || !p.cfg.ServePrecached {
		return true
	}

	filePath = normalizeResourcePath(filePath)

	p.precachedMu.RLock()
	defer p.precachedMu.RUnlock()

	if p.precachedFiles == nil {
		return false
	}

	_, ok := p.precachedFiles[filePath]

	return ok
}

func (p *Plugin) Reset() error {
	p.precachedMu.Lock()
	defer p.precachedMu.Unlock()

	p.precachedFiles = nil

	return nil
}

func (p *Plugin) Shutdown() error {
	if p.server == nil {
		return nil
	}

	err := p.server.Shutdown(context.TODO())
	if err != nil {
		return errors.Wrap(err, "failed to shutdown server")
	}

	return nil
}

func (p *Plugin) RunServer(gameDir string) error {
	var h http.Handler

	h = newFileHandler(gameDir, p)

	for _, rateLimitCfg := range p.cfg.RateLimits {
		period := rateLimitCfg.Duration()
		limit := rateLimitCfg.Limit

		if period <= 0 || limit <= 0 {
			slog.Warn(
				"Ignoring invalid rate limit, expected a positive limit and a period like 1s or 1m",
				"limit", limit,
				"period", rateLimitCfg.Period,
			)

			continue
		}

		h = rateLimitMiddleware(h, newRateLimiter(limit, period))
	}

	if len(p.cfg.BlockListIP) > 0 {
		h = ipBlockMiddleware(h, p.cfg.BlockListIP)
	}

	http.HandleFunc("/", h.ServeHTTP)

	addr := fmt.Sprintf("%s:%d", p.cfg.Host, p.cfg.Port)

	p.server = &http.Server{
		Addr: addr,
	}

	slog.Info(fmt.Sprintf("FastDL HTTP Starting server on %s...", addr))

	err := p.server.ListenAndServe()
	if err != nil {
		return errors.Wrap(err, "failed to start server")
	}

	slog.Info("FastDL HTTP Server stopped")

	return nil
}

// normalizeResourcePath brings game paths to the same form both for precache
// recording and for lookups: slash separators, no leading slash, no "./".
func normalizeResourcePath(filePath string) string {
	filePath = strings.ReplaceAll(filePath, "\\", "/")
	filePath = strings.TrimLeft(filePath, "/")
	filePath = path.Clean(filePath)

	if filePath == "." {
		return ""
	}

	return filePath
}
