package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"

	"localcloud/apps/api/internal/api"
)

func main() {
	cfg := api.LoadConfig()
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	db, err := api.OpenDB(cfg.DatabaseURL)
	if err != nil {
		log.Error("database connection failed", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	srv := api.NewServer(db, cfg, log)
	httpSrv := &http.Server{
		Addr:              ":" + cfg.APIPort,
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Info("localcloud api listening", "port", cfg.APIPort)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Error("server stopped", "error", err)
		os.Exit(1)
	}
	_, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
}
