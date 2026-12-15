// Copyright (c) 2025 Neomantra Corp

package mcp_data

import (
	"log/slog"
	"sync"
	"time"

	"github.com/NimbleMarkets/dbn-go/internal/mcp_meta"
	"golang.org/x/sync/singleflight"
	"nimbleterminal.dev/ntduckbox"
)

type ServerConfig struct {
	ApiKey  string  // Databento API key
	MaxCost float64 // Max cost, in dollars, for one fetch_range query (<=0 is unlimited)
	// Max total cost, in dollars, of all fetch_range queries made by this server process (<=0 is unlimited)
	MaxSessionCost float64
	// Max billable (uncompressed) size, in bytes, of one fetch_range query (<=0 is unlimited)
	MaxQueryBytes int64
	CacheDir      string // Directory for cached data files
	ReadOnly      bool   // When true, fetch_range is disabled (no billing possible)
	// Rules for what fetch_range may download, each DATASET/SCHEMA with * as
	// a wildcard. A request matching a Deny rule is refused, as is one that
	// matches no Allow rule when there are any.
	Allow []string
	Deny  []string
}

// Server holds state for MCP data tool handlers.
// It embeds *mcp_meta.Server for access to MaxCost and Logger.
type Server struct {
	*mcp_meta.Server
	budget   fetchBudget // Cost and size limits for fetch_range
	rules    fetchRules  // What fetch_range may download
	readOnly bool        // When true, fetch_range is not registered

	cacheDir string        // Directory for cached data files
	box      *ntduckbox.DB // Locked-down DuckDB in-memory instance via ntduckbox
	mu       sync.Mutex
	fetches  singleflight.Group

	viewErrMu sync.Mutex
	viewErrs  map[string]string // Raw view name -> why refreshViews left it out

	// queryGate admits one query_cache call at a time. ntduckbox serializes
	// queries on a single connection and starts its QueryTimeout before the
	// connection is acquired, so without admission control a cheap query
	// queued behind a slow one fails with a confusing deadline error.
	queryGate chan struct{}
	queryWait time.Duration // How long to wait for the gate before reporting busy (0 = defaultQueryWait)
}

// NewServer creates a new Server with the given configuration and logger. It
// returns an error for an Allow or Deny rule that could never apply.
func NewServer(config ServerConfig, logger *slog.Logger) (*Server, error) {
	rules, err := newFetchRules(config.Allow, config.Deny)
	if err != nil {
		return nil, err
	}
	for _, dataset := range rules.unknownDatasets() {
		logger.Warn("a fetch_range rule names a dataset this build does not know; the rule applies, but check the name", "dataset", dataset)
	}
	if !rules.empty() {
		logger.Info("fetch_range rules", "allow", joinRules(rules.allow), "deny", joinRules(rules.deny))
	}
	return &Server{
		Server: mcp_meta.NewServer(config.ApiKey, logger),
		budget: fetchBudget{
			maxQueryCost:   config.MaxCost,
			maxSessionCost: config.MaxSessionCost,
			maxQueryBytes:  config.MaxQueryBytes,
		},
		rules:    rules,
		readOnly: config.ReadOnly,
		cacheDir: config.CacheDir,
	}, nil
}

func (s *Server) GetMaxCost() float64 {
	return s.budget.maxQueryCost
}

func (s *Server) GetCacheDir() string {
	return s.cacheDir
}
