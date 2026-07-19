package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/dengzii/hound/internal/bootstrap"
	"github.com/dengzii/hound/internal/config"
)

func main() {
	configPath := flag.String("config", "config/hound.toml", "path to the TOML configuration file")
	flag.Parse()

	configValue, err := config.Load(*configPath)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	logger, err := newLogger(configValue.Log)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	runtime, err := bootstrap.New(configValue, logger)
	if err != nil {
		logger.Error("initialize service", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger.Info("starting service", "address", runtime.Addr(), "config", *configPath)
	if err := runtime.Run(ctx); err != nil {
		logger.Error("service stopped", "error", err)
		os.Exit(1)
	}
}

func newLogger(configValue config.LogConfig) (*slog.Logger, error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(configValue.Level)); err != nil {
		return nil, fmt.Errorf("invalid log.level %q: %w", configValue.Level, err)
	}
	options := &slog.HandlerOptions{Level: level}
	switch configValue.Format {
	case "text":
		return slog.New(slog.NewTextHandler(os.Stdout, options)), nil
	case "json":
		return slog.New(slog.NewJSONHandler(os.Stdout, options)), nil
	default:
		return nil, fmt.Errorf("unsupported log.format %q", configValue.Format)
	}
}
