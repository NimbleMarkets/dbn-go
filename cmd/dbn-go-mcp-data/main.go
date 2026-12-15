// Copyright (c) 2025 Neomantra Corp
//
// This is a full Model Context Protocol (MCP) server for Databento APIs.
// It bridges LLMs and Databento's historical and metadata APIs, with a
// DuckDB-backed cache for efficient re-queries.
//
// NOTE: this incurs billing, handle with care!
//

package main

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/NimbleMarkets/dbn-go/cmd/dbn-go-mcp-data/internal/mcp_data"
	"github.com/NimbleMarkets/dbn-go/internal/mcp_meta"
	"github.com/NimbleMarkets/dbn-go/internal/version"
	mcp_server "github.com/mark3labs/mcp-go/server"
	"github.com/spf13/pflag"
)

///////////////////////////////////////////////////////////////////////////////

const (
	mcpServerVersion = "0.0.1"

	defaultSSEHostPort          = "127.0.0.1:8889"
	defaultMaxCost              = 1.0     // $1.00
	defaultMaxSessionCost       = 10.0    // $10.00
	defaultMaxQueryBytes  int64 = 1 << 30 // 1 GiB
	defaultCacheDir             = "~/.dbn-go/cache/"

	// serverInstructions is sent to LLM clients during MCP initialization.
	serverInstructions = `dbn-go-mcp-data provides full access to Databento's historical market data APIs with a local DuckDB cache.

IMPORTANT — BILLING: Only the fetch_range tool incurs Databento billing charges. All other tools are free metadata/discovery queries. Always call get_cost before fetch_range to check the estimated cost.

Recommended workflow:
1. Use list_datasets to discover available datasets.
2. Use list_schemas to see which schemas a dataset supports.
3. Use list_fields to understand the record structure of a schema.
4. Use get_dataset_range and get_dataset_condition to verify data availability.
5. Use get_cost to estimate the cost of your query.
6. Call fetch_range to download and cache the data locally as Parquet.
7. Use describe_cache to see the exact column names and types of the cached views.
8. Use query_cache with SQL to analyze the cached data (via DuckDB views).

Additional discovery tools: list_publishers (venue/source info), list_unit_prices (cost per schema), resolve_symbols (symbol mapping across symbologies).

Cache tools: list_cache (see cached data and view names), describe_cache (column names and types of each view), query_cache (SQL queries against cached data), clear_cache (remove cached data).

The server enforces a per-query budget, a per-query size limit, and a total budget for the session on fetch_range, and its operator may allow or deny datasets and schemas; when a limit is hit or a request is not allowed, tell the user rather than retrying. For large queries, prefer compact schemas like ohlcv-1d or ohlcv-1h.`
)

type Config struct {
	ApiKey string // Databento API key

	LogJSON bool // Log in JSON format instead of text

	Name    string // Service Name
	Version string // Service Version

	UseSSE            bool     // Use SSE Transport instead of STDIO
	SSEHostPort       string   // HostPort to use for SSE
	SSEAllowedOrigins []string // Browser origins allowed to use SSE
	SSETokenFile      string   // File holding the bearer token SSE clients must present

	Verbose bool // Verbose logging

	mcp_data.ServerConfig // MCP data config (MaxCost, MaxSessionCost, MaxQueryBytes, CacheDir, ReadOnly, Allow, Deny)
}

// Global configuration state
var config Config
var logger *slog.Logger

///////////////////////////////////////////////////////////////////////////////

func main() {
	var showHelp bool
	var showVersion bool
	var apikeyFilename string
	var logFilename string

	pflag.StringVarP(&config.ApiKey, "key", "k", "", "Databento API key (or set 'DATABENTO_API_KEY' envvar)")
	pflag.StringVarP(&apikeyFilename, "key-file", "f", "", "File to read Databento API key from (or set 'DATABENTO_API_KEY_FILE' envvar)")
	pflag.StringVarP(&logFilename, "log-file", "l", "", "Log file destination (or MCP_LOG_FILE envvar). Default is stderr")
	pflag.BoolVarP(&config.LogJSON, "log-json", "j", false, "Log in JSON (default is plaintext)")
	pflag.StringVarP(&config.SSEHostPort, "hostport", "p", "", "host:port to listen to SSE connections")
	pflag.Float64VarP(&config.MaxCost, "max-cost", "c", defaultMaxCost, "Max cost, in dollars, for a query (<=0 is unlimited)")
	pflag.Float64Var(&config.MaxSessionCost, "max-session-cost", defaultMaxSessionCost, "Max total cost, in dollars, of all queries while this server runs (<=0 is unlimited)")
	pflag.Int64Var(&config.MaxQueryBytes, "max-query-bytes", defaultMaxQueryBytes, "Max billable (uncompressed) size, in bytes, for a query (<=0 is unlimited)")
	pflag.StringVar(&config.CacheDir, "cache-dir", defaultCacheDir, "Directory for cached data files")
	pflag.BoolVar(&config.ReadOnly, "read-only", false, "Disable fetch_range tool (no billing possible)")
	pflag.StringSliceVar(&config.Allow, "allow", nil, "Let fetch_range download only this DATASET/SCHEMA, e.g. 'GLBX.MDP3/ohlcv-*' ('*' is a wildcard; repeatable; default everything)")
	pflag.StringSliceVar(&config.Deny, "deny", nil, "Keep fetch_range from downloading this DATASET/SCHEMA, e.g. '*/mbo' ('*' is a wildcard; repeatable; wins over --allow)")
	pflag.StringSliceVar(&config.SSEAllowedOrigins, "sse-allow-origin", nil, "Browser origin allowed to use the SSE transport, e.g. http://localhost:6274 (repeatable; default none)")
	pflag.StringVar(&config.SSETokenFile, "sse-token-file", "", "File holding a bearer token SSE clients must present (or set 'DBN_GO_MCP_SSE_TOKEN' envvar)")
	pflag.BoolVarP(&config.UseSSE, "sse", "", false, "Use SSE Transport (default is STDIO transport)")
	pflag.BoolVarP(&config.Verbose, "verbose", "v", false, "Verbose logging")
	pflag.BoolVarP(&showHelp, "help", "h", false, "Show help")
	pflag.BoolVar(&showVersion, "version", false, "Show version")
	// --cache-db was documented through v0.11.0 but never used. It is still
	// accepted so that existing launch configurations keep working.
	pflag.String("cache-db", "", "Ignored; the cache has no database file")
	_ = pflag.CommandLine.MarkDeprecated("cache-db", "it is ignored; the cache has no database file")
	pflag.Parse()

	if showVersion {
		fmt.Println(version.String("dbn-go-mcp-data"))
		os.Exit(0)
	}

	if showHelp {
		fmt.Fprintf(os.Stdout, "usage: %s -k <api_key> [opts]\n\n", os.Args[0])
		pflag.PrintDefaults()
		os.Exit(0)
	}

	if config.ApiKey == "" { // prefer CLI option
		// check keyfile
		if apikeyFilename == "" {
			apikeyFilename = os.Getenv("DATABENTO_API_KEY_FILE")
		}
		if apikeyFilename != "" {
			bytes, err := os.ReadFile(apikeyFilename)
			if err != nil {
				fmt.Fprintf(os.Stderr, "failed to read key file: %s\n", err.Error())
				os.Exit(1)
			}
			config.ApiKey = strings.TrimSpace(string(bytes))
		} else {
			config.ApiKey = os.Getenv("DATABENTO_API_KEY")
		}
	}

	// A rule that could never apply must not let the server start as if it did.
	if err := mcp_data.CheckFetchRules(config.Allow, config.Deny); err != nil {
		fmt.Fprintf(os.Stderr, "%s\n", err.Error())
		os.Exit(1)
	}

	if config.SSEHostPort == "" {
		config.SSEHostPort = defaultSSEHostPort
	}

	// Expand ~ in cache path
	config.CacheDir = expandHome(config.CacheDir)

	config.Name = "dbn-go-mcp-data"
	config.Version = mcpServerVersion

	// Set up logging
	logWriter := os.Stderr // default is stderr
	if logFilename == "" { // prefer CLI option
		logFilename = os.Getenv("MCP_LOG_FILE")
	}
	if logFilename != "" {
		logFile, err := os.OpenFile(logFilename, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "failed to open log file: %s\n", err.Error())
			os.Exit(1)
		}
		logWriter = logFile
		defer logFile.Close()
	}

	var logLevel = slog.LevelInfo
	if config.Verbose {
		logLevel = slog.LevelDebug
	}

	if config.LogJSON {
		logger = slog.New(slog.NewJSONHandler(logWriter, &slog.HandlerOptions{Level: logLevel}))
	} else {
		logger = slog.New(slog.NewTextHandler(logWriter, &slog.HandlerOptions{Level: logLevel}))
	}
	if config.ApiKey == "" {
		logger.Warn("Databento API key not configured; API-backed tools are unavailable and cache-only tools remain available")
	}

	// Run our MCP server
	if err := run(); err != nil {
		logger.Error("run loop error", "error", err.Error())
		os.Exit(1)
	}

}

// expandHome replaces a leading ~ with the user's home directory.
func expandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

///////////////////////////////////////////////////////////////////////////////

func run() error {
	// Create the MCP Server
	mcpServer := mcp_server.NewMCPServer(config.Name, config.Version,
		mcp_server.WithRecovery(),
		mcp_server.WithInstructions(serverInstructions),
	)

	srv, err := mcp_data.NewServer(mcp_data.ServerConfig{
		ApiKey:         config.ApiKey,
		MaxCost:        config.MaxCost,
		MaxSessionCost: config.MaxSessionCost,
		MaxQueryBytes:  config.MaxQueryBytes,
		CacheDir:       config.CacheDir,
		ReadOnly:       config.ReadOnly,
		Allow:          config.Allow,
		Deny:           config.Deny,
	}, logger)
	if err != nil {
		return err
	}

	if err := srv.InitCache(); err != nil {
		return fmt.Errorf("failed to initialize cache: %w", err)
	}
	defer srv.Close()

	srv.RegisterMetaTools(mcpServer)
	srv.RegisterDataTools(mcpServer)

	if config.UseSSE {
		token, err := mcp_meta.LoadSSEToken(config.SSETokenFile)
		if err != nil {
			return err
		}
		if token == "" && !mcp_meta.IsLoopbackHostPort(config.SSEHostPort) {
			logger.Warn("SSE is listening beyond localhost without a bearer token; anyone who can reach it can call every tool. Set --sse-token-file or "+mcp_meta.SSETokenEnvVar,
				"hostPort", config.SSEHostPort)
		}
		logger.Info("MCP SSE server started", "hostPort", config.SSEHostPort,
			"allowedOrigins", config.SSEAllowedOrigins, "tokenRequired", token != "")
		err = mcp_meta.ServeSSE(mcpServer, config.SSEHostPort, mcp_meta.SSEConfig{
			AllowedOrigins: config.SSEAllowedOrigins,
			Token:          token,
		})
		if err != nil {
			return fmt.Errorf("MCP SSE server error: %w", err)
		}
	} else {
		logger.Info("MCP STDIO server started")
		if err := mcp_server.ServeStdio(mcpServer); err != nil {
			return fmt.Errorf("MCP STDIO server error: %w", err)
		}
	}

	return nil
}
