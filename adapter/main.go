// Copyright (c) 2026 Pavel Demyanenko. All rights reserved.
// SPDX-License-Identifier: MIT
package main

import (
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"google.golang.org/grpc"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	presidioURL := envOrDefault("PRESIDIO_URL", "http://presidio.default.svc.cluster.local:3000")
	grpcAddr := envOrDefault("GRPC_ADDR", ":50051")
	httpAddr := envOrDefault("HTTP_ADDR", ":8080")

	// Каскад таймаутов: Presidio 38ms < Adapter Internal Deadline 52ms
	presidioClient := NewPresidioClient(presidioURL, 38*time.Millisecond)
	guardrailSrv := NewGuardrailServer(presidioClient, 52*time.Millisecond, logger)

	grpcServer := grpc.NewServer()
	extprocv3.RegisterExternalProcessorServer(grpcServer, guardrailSrv)

	lis, err := net.Listen("tcp", grpcAddr)
	if err != nil {
		logger.Error("grpc_listen_failed", "error", err)
		os.Exit(1)
	}

	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	httpServer := &http.Server{Addr: httpAddr, Handler: mux}

	go func() {
		logger.Info("http_started", "addr", httpAddr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("http_failed", "error", err)
		}
	}()

	go func() {
		logger.Info("grpc_started", "addr", grpcAddr, "presidio_url", presidioURL)
		if err := grpcServer.Serve(lis); err != nil {
			logger.Error("grpc_failed", "error", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	logger.Info("shutting_down")
	grpcServer.GracefulStop()
	_ = httpServer.Close()
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
