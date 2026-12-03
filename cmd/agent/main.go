package main

import (
	"errors"
	"flag"
	"fmt"
	"go_metrics/internal/agent"
	"go_metrics/internal/config"
	"go_metrics/internal/logger"
	"os"
	"time"

	"go.uber.org/zap"
)

func main() {
	cfg, err := config.ParseAgent(os.Args[1:])
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	log, err := logger.Initialize("info")
	if err != nil {
		fmt.Fprintln(os.Stderr, "log level:", err)
		os.Exit(2)
	}
	defer func() { _ = log.Sync() }()

	log.Info("agent started",
		zap.String("server", cfg.Sender.Addr),
		zap.Int("poll_interval", cfg.Collector.PollInterval),
		zap.Int("report_interval", cfg.Sender.ReportInterval))

	stats := &agent.AgentStats{}

	go func() {
		for {
			agent.CollectMetrics(stats)
			time.Sleep(time.Duration(cfg.Collector.PollInterval) * time.Second)
		}
	}()

	go func() {
		var failures int
		for {
			if err := agent.SendMetrics(stats, cfg.Sender); err != nil {
				failures++
				log.Error("send metrics",
					zap.Error(err),
					zap.Int("consecutive_failures", failures))
			} else {
				if failures > 0 {
					log.Info("send metrics recovered", zap.Int("after_failures", failures))
				}
				failures = 0
			}
			time.Sleep(time.Duration(cfg.Sender.ReportInterval) * time.Second)
		}
	}()

	select {}
}
