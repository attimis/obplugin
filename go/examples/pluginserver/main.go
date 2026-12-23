// Copyright 2026 Attimis Corporation
// SPDX-License-Identifier: Apache-2.0 OR Apache-2.0 WITH LLVM-exception

// pluginserver is an example plugin server, with the echo and the image
// converter plugins.
//
//	pluginserver -a 127.0.0.1:9900 -l debug
//
// The listen address is the flag -a, else the PLUGINSERVER_ADDR env variable,
// else 127.0.0.1:9900. The log level is the flag -l, else PLUGINSERVER_LOGLEVEL.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/attimis/obplugin/go/examples/imageconverter"
	"github.com/attimis/obplugin/go/obplugin"
)

const (
	addrEnv     = "PLUGINSERVER_ADDR"
	logLevelEnv = "PLUGINSERVER_LOGLEVEL"
	logJSONEnv  = "PLUGINSERVER_JSON"

	defaultAddr = "127.0.0.1:9900"

	// shutdownTimeout bounds the wait for the plugin calls in flight on shutdown
	shutdownTimeout = 30 * time.Second
)

func main() {
	os.Exit(run())
}

// envOr returns the env variable name, fallback when it is not set
func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}

	return fallback
}

func run() int {
	addr := flag.String("a", envOr(addrEnv, defaultAddr), "h2c listen address (host:port), env "+addrEnv)
	level := flag.String("l", envOr(logLevelEnv, "info"), "log level: debug, info, warn, error; env "+logLevelEnv)
	logJSON := flag.Bool("j", os.Getenv(logJSONEnv) != "", "log in JSON, env "+logJSONEnv)
	flag.Parse()

	var logLevel slog.Level
	if err := logLevel.UnmarshalText([]byte(*level)); err != nil {
		slog.Error("log level", "err", err)

		return 1
	}
	opts := &slog.HandlerOptions{Level: logLevel}
	if *logJSON {
		slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, opts)))
	} else {
		slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, opts)))
	}

	srv := obplugin.NewServer(*addr, map[obplugin.Name]http.Handler{
		obplugin.EchoName:   obplugin.Funcs{},
		imageconverter.Name: imageconverter.Plugin(),
	})
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Error("plugin server shutdown", "err", err)
		}
	}()

	slog.Info("plugin server listening (h2c)", "address", srv.Addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		slog.Error("plugin server stopped", "err", err)

		return 1
	}
	<-stopped // the calls in flight end before the process does

	return 0
}
