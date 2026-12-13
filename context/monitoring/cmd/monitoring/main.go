package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"homelab/monitoring/internal/app"
	"homelab/monitoring/internal/config"
	"homelab/monitoring/internal/kuma"
	"homelab/monitoring/internal/mailer"
	"homelab/monitoring/internal/store"
)

func main() {
	if len(os.Args) > 2 {
		usage()
		os.Exit(2)
	}
	if len(os.Args) == 2 && os.Args[1] != "serve" {
		usage()
		os.Exit(2)
	}
	serve()
}

func serve() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg, err := config.Load(os.Getenv)
	if err != nil {
		logger.Error("configuration error", "error", err)
		os.Exit(1)
	}

	database, err := store.Open(cfg.DBPath)
	if err != nil {
		logger.Error("could not open database", "error", err)
		os.Exit(1)
	}
	defer database.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	created, err := database.BootstrapAdmins(ctx, cfg.BootstrapAdminEmails, time.Now().UTC())
	if err != nil {
		logger.Error("could not bootstrap administrators", "error", err)
		os.Exit(1)
	}
	if created > 0 {
		logger.Info("created bootstrap administrators", "count", created)
	}

	if cleanup, err := database.CleanupExpired(ctx, time.Now().UTC()); err != nil {
		logger.Warn("initial cleanup failed", "error", err)
	} else if cleanup.Pending+cleanup.Sessions+cleanup.Requests > 0 {
		logger.Info("cleaned up expired rows",
			"pending_logins", cleanup.Pending,
			"expired_sessions", cleanup.Sessions,
			"stale_requests", cleanup.Requests)
	}

	mail, err := mailer.New(cfg, logger)
	if err != nil {
		logger.Error("could not configure mail", "error", err)
		os.Exit(1)
	}

	handler, err := app.New(cfg, database, mail, kuma.New(cfg.KumaURL, cfg.KumaAPIKey, cfg.KumaUsername), logger)
	if err != nil {
		logger.Error("could not build the application", "error", err)
		os.Exit(1)
	}

	if cfg.MailMode == "log" {
		logger.Warn("mail mode is log; sign-in links are written to the log and nobody is e-mailed")
	}

	server := &http.Server{
		Addr:              net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := database.CleanupExpired(ctx, time.Now().UTC()); err != nil {
					logger.Warn("housekeeping failed", "error", err)
				}
			}
		}
	}()

	serverErrors := make(chan error, 1)
	go func() {
		logger.Info("monitoring app listening",
			"addr", server.Addr,
			"public_url", cfg.PublicURL.String(),
			"mail_mode", cfg.MailMode,
			"database", cfg.DBPath)
		serverErrors <- server.ListenAndServe()
	}()

	select {
	case err := <-serverErrors:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server stopped", "error", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		logger.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			logger.Error("graceful shutdown failed", "error", err)
			_ = server.Close()
		}
	}
}

func usage() {
	fmt.Fprint(os.Stdout, `usage: monitoring [serve]

Runs the status.co3d.eu rack and blinkenlights web app.
`)
}
