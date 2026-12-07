package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "settlement-scheduler: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cfg, err := loadConfig(args, os.LookupEnv)
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))

	client, err := connectGateway(cfg)
	if err != nil {
		return err
	}
	defer func() {
		if err := client.Close(); err != nil {
			logger.Warn("close Fabric Gateway client failed", "error", err)
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Info("settlement scheduler started",
		"peerEndpoint", cfg.PeerEndpoint,
		"mspID", cfg.MSPID,
		"channel", cfg.Channel,
		"chaincode", cfg.ChaincodeName,
		"contract", cfg.ContractName,
		"queueLimit", cfg.QueueLimit,
		"tickerInterval", cfg.TickerInterval.String(),
		"debounceQuiet", cfg.DebounceQuiet.String(),
		"debounceMaxWait", cfg.DebounceMaxWait.String(),
	)
	return newScheduler(cfg, client, logger).run(ctx)
}
