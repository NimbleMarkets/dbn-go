// Copyright (c) 2026 Neomantra Corp
//
// dbn-go-live-server is a local server that speaks Databento's Live (LSG)
// wire protocol, replaying DBN files (`replay`) or streaming live DBN data
// from stdin, a named pipe, or files (`stream`).  It does not incur billing.
//

package main

import (
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/dbn-go/internal/version"
	dbn_live_server "github.com/NimbleMarkets/dbn-go/live/server"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

///////////////////////////////////////////////////////////////////////////////

type ReplayFlags struct {
	Files         []string
	Listen        string
	ApiKey        string
	Rate          float64
	Start         string
	Remap         string
	Clock         string
	AtEnd         string
	SlowReaderLag time.Duration
	Verbose       bool
}

type StreamFlags struct {
	Files         []string
	Datasets      []string
	Listen        string
	ApiKey        string
	AtEnd         string
	BufferSize    int
	WaitForClient bool
	ForceZstd     bool
	Verbose       bool
}

func bindReplayFlags(fs *pflag.FlagSet, f *ReplayFlags) {
	fs.StringArrayVarP(&f.Files, "file", "f", []string{}, "DBN file or glob to replay (multiple allowed; positional args also accepted)")
	fs.StringVarP(&f.Listen, "listen", "l", "127.0.0.1:13000", "Address to listen on")
	fs.StringVarP(&f.ApiKey, "api-key", "k", "", "Require this API key (default: accept any well-formed key)")
	fs.Float64VarP(&f.Rate, "rate", "r", 1, "Playback rate relative to recorded time; 0 is as fast as possible (and forces --clock session)")
	fs.StringVar(&f.Start, "start", "", "Playback start: 'now', or an ISO 8601 timestamp (default: first record)")
	fs.StringVar(&f.Remap, "remap", "none", "Timestamp remapping: 'none', 'today', or a duration such as '-72h'")
	fs.StringVar(&f.Clock, "clock", "shared", "Playback clock: 'shared' (one clock for all clients) or 'session' (one per connection)")
	fs.StringVar(&f.AtEnd, "at-end", "hold", "When the data runs out: 'hold', 'loop', or 'close'")
	fs.DurationVar(&f.SlowReaderLag, "slow-reader-lag", dbn_live_server.DefaultSlowReaderLag, "Lag after which a client is treated as a slow reader")
	fs.BoolVarP(&f.Verbose, "verbose", "v", false, "Verbose logging")
}

func bindStreamFlags(fs *pflag.FlagSet, f *StreamFlags) {
	fs.StringArrayVarP(&f.Files, "file", "f", []string{}, "DBN stream source: '-' for stdin, a named pipe, or file (default: '-')")
	fs.StringArrayVarP(&f.Datasets, "dataset", "d", []string{}, "Dataset to accept before stream metadata arrives (multiple allowed)")
	fs.StringVarP(&f.Listen, "listen", "l", "127.0.0.1:13000", "Address to listen on")
	fs.StringVarP(&f.ApiKey, "api-key", "k", "", "Require this API key (default: accept any well-formed key)")
	fs.StringVar(&f.AtEnd, "at-end", "hold", "When the stream ends: 'hold' or 'close'")
	fs.IntVar(&f.BufferSize, "buffer-size", dbn_live_server.DefaultStreamBufferSize, "Per-session record buffer capacity")
	fs.BoolVar(&f.WaitForClient, "wait-for-client", true, "Wait for the first client session to start before consuming the input stream")
	fs.BoolVarP(&f.ForceZstd, "zstd", "z", false, "Force zstd decompression on input (useful for stdin)")
	fs.BoolVarP(&f.Verbose, "verbose", "v", false, "Verbose logging")
}

///////////////////////////////////////////////////////////////////////////////

func main() {
	var rootFlags ReplayFlags
	var replayFlags ReplayFlags
	var streamFlags StreamFlags

	rootCmd := &cobra.Command{
		Use:           "dbn-go-live-server [command] [flags] [file-or-glob ...]",
		Short:         "Local Databento Live (LSG) server for replaying files or streaming live DBN feeds",
		Long:          "dbn-go-live-server speaks Databento's Live (LSG) wire protocol to replay DBN files ('replay') or fan out a live DBN stream ('stream'). Running without a subcommand defaults to 'replay'.",
		Version:       version.Get(),
		Args:          cobra.ArbitraryArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			rootFlags.Files = append(rootFlags.Files, args...)
			if len(rootFlags.Files) == 0 {
				return fmt.Errorf("requires at least one --file or positional file argument (or use 'stream' for stdin)")
			}
			return runReplay(rootFlags)
		},
	}
	rootCmd.SetVersionTemplate(version.String(rootCmd.Name()) + "\n")
	bindReplayFlags(rootCmd.Flags(), &rootFlags)

	replayCmd := &cobra.Command{
		Use:           "replay [flags] [file-or-glob ...]",
		Short:         "Replay one or more DBN files with configurable pacing, clock, and timestamp remapping",
		Args:          cobra.ArbitraryArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			replayFlags.Files = append(replayFlags.Files, args...)
			if len(replayFlags.Files) == 0 {
				return fmt.Errorf("requires at least one --file or positional file argument")
			}
			return runReplay(replayFlags)
		},
	}
	bindReplayFlags(replayCmd.Flags(), &replayFlags)

	streamCmd := &cobra.Command{
		Use:           "stream [flags] [file-or-stdin ...]",
		Short:         "Fan out a live DBN stream (from stdin '-', a named pipe, or files) to connected clients",
		Args:          cobra.ArbitraryArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			streamFlags.Files = append(streamFlags.Files, args...)
			if len(streamFlags.Files) == 0 {
				streamFlags.Files = []string{"-"}
			}
			return runStream(streamFlags)
		},
	}
	bindStreamFlags(streamCmd.Flags(), &streamFlags)

	rootCmd.AddCommand(replayCmd, streamCmd)

	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %s\n", err.Error())
		os.Exit(1)
	}
}

///////////////////////////////////////////////////////////////////////////////

func makeLogger(verbose bool) *slog.Logger {
	level := slog.LevelInfo
	if verbose {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}

// makeServerConfig validates the time-control flags and builds the ServerConfig.
func makeServerConfig(config ReplayFlags, logger *slog.Logger) (dbn_live_server.ServerConfig, error) {
	var cfg dbn_live_server.ServerConfig
	var err error

	cfg.Start, err = dbn_live_server.ParseStartSpec(config.Start)
	if err != nil {
		return cfg, fmt.Errorf("--start: %w", err)
	}
	cfg.Remap, err = dbn_live_server.ParseRemapSpec(config.Remap)
	if err != nil {
		return cfg, fmt.Errorf("--remap: %w", err)
	}
	cfg.Clock, err = dbn_live_server.ParseClockMode(config.Clock)
	if err != nil {
		return cfg, fmt.Errorf("--clock: %w", err)
	}
	cfg.AtEnd, err = dbn_live_server.ParseAtEnd(config.AtEnd)
	if err != nil {
		return cfg, fmt.Errorf("--at-end: %w", err)
	}

	cfg.Files = config.Files
	cfg.ApiKey = config.ApiKey
	cfg.Rate = config.Rate
	cfg.SlowReaderLag = config.SlowReaderLag
	cfg.Logger = logger
	return cfg, nil
}

func runReplay(config ReplayFlags) error {
	logger := makeLogger(config.Verbose)

	cfg, err := makeServerConfig(config, logger)
	if err != nil {
		return err
	}

	server, err := dbn_live_server.NewServer(cfg)
	if err != nil {
		return fmt.Errorf("failed to create server: %w", err)
	}

	listener, err := net.Listen("tcp", config.Listen)
	if err != nil {
		_ = server.Close()
		return fmt.Errorf("failed to listen on %s: %w", config.Listen, err)
	}
	logger.Info("listening", "addr", listener.Addr().String(), "mode", "replay")
	logger.Info("indexed", "data", server.Summary())

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		if sig, ok := <-sigCh; ok {
			logger.Info("shutting down", "signal", sig.String())
			_ = server.Close()
		}
	}()

	if err := server.Serve(listener); err != nil {
		return fmt.Errorf("server failed: %w", err)
	}
	return nil
}

///////////////////////////////////////////////////////////////////////////////

// streamInput is an input of 'stream' whose metadata has been read.
type streamInput struct {
	path    string
	closer  io.Closer
	scanner *dbn.DbnScanner
	meta    *dbn.Metadata
}

func runStream(config StreamFlags) error {
	logger := makeLogger(config.Verbose)

	atEnd, err := dbn_live_server.ParseAtEnd(config.AtEnd)
	if err != nil {
		return fmt.Errorf("--at-end: %w", err)
	}
	cfg := dbn_live_server.StreamConfig{
		Datasets:      config.Datasets,
		ApiKey:        config.ApiKey,
		AtEnd:         atEnd,
		BufferSize:    config.BufferSize,
		WaitForClient: config.WaitForClient,
		Logger:        logger,
	}
	server, err := dbn_live_server.NewStreamServer(cfg)
	if err != nil {
		return fmt.Errorf("failed to create stream server: %w", err)
	}

	// shutDown stops the server, and with it the reading of the inputs. It
	// leaves the inputs open: a zstd decoder must not be closed while it is
	// being read, so only the goroutine that reads an input closes it.
	var shuttingDown atomic.Bool
	shutDown := func() {
		shuttingDown.Store(true)
		_ = server.Close()
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		if sig, ok := <-sigCh; ok {
			logger.Info("shutting down", "signal", sig.String())
			shutDown()
		}
	}()

	// Listen before reading any input. An input such as stdin or a named pipe
	// may not have a writer yet, and a client must be able to connect and
	// wait: its subscriptions are resolved when the input's metadata arrives.
	listener, err := net.Listen("tcp", config.Listen)
	if err != nil {
		return fmt.Errorf("failed to listen on %s: %w", config.Listen, err)
	}
	logger.Info("listening", "addr", listener.Addr().String(), "mode", "stream", "inputs", len(config.Files))

	// Read the Metadata header of each input, which registers its dataset and
	// symbol mappings, then stream the inputs in order. An input that cannot
	// be opened or has no valid metadata stops the server.
	ingestErrCh := make(chan error, 1)
	ingestDone := make(chan struct{})
	go func() {
		defer close(ingestDone)
		var inputs []streamInput
		for _, path := range config.Files {
			if shuttingDown.Load() {
				return
			}
			reader, closer, err := dbn.MakeCompressedReader(path, config.ForceZstd)
			if err != nil {
				if !shuttingDown.Load() {
					ingestErrCh <- fmt.Errorf("%s: %w", path, err)
					shutDown()
				}
				return
			}
			scanner, meta, err := server.PrepareReader(reader)
			if err != nil {
				_ = closer.Close()
				if !shuttingDown.Load() {
					ingestErrCh <- fmt.Errorf("%s: %w", path, err)
					shutDown()
				}
				return
			}
			inputs = append(inputs, streamInput{path: path, closer: closer, scanner: scanner, meta: meta})
		}

		for _, in := range inputs {
			if shuttingDown.Load() {
				return
			}
			err := server.StreamScanner(in.scanner, in.meta)
			_ = in.closer.Close()
			if err != nil && err != io.EOF && !shuttingDown.Load() {
				logger.Error("stream input error", "path", in.path, "error", err)
			}
		}
		if !shuttingDown.Load() {
			server.EndInput()
		}
	}()

	serveErr := server.Serve(listener)

	shutDown()
	// The ingest goroutine stops at the next record. If it is waiting for one,
	// on a quiet pipe or terminal, nothing here can wake it: do not wait long.
	select {
	case <-ingestDone:
	case <-time.After(100 * time.Millisecond):
	}
	select {
	case err := <-ingestErrCh:
		return err
	default:
	}
	if serveErr != nil {
		return fmt.Errorf("server failed: %w", serveErr)
	}
	return nil
}
