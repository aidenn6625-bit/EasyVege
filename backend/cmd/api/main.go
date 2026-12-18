// Command api is the EasyVege HTTP server.
//
//	cd backend && go run ./cmd/api
//
// It reads configuration from the environment (and ../.env in development),
// connects to PostgreSQL, runs the expiry sweep on a timer, and serves the
// JSON API until SIGINT/SIGTERM, then shuts down gracefully.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/easyvege/backend/internal/api"
	"github.com/easyvege/backend/internal/config"
	"github.com/easyvege/backend/internal/db"
	"github.com/easyvege/backend/internal/demo"
	"github.com/easyvege/backend/internal/notify"
	"github.com/easyvege/backend/internal/orders"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	slog.SetDefault(log)
	if err := run(log); err != nil {
		log.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	if path, err := config.LoadDotEnv(); err != nil {
		return err
	} else if path != "" {
		log.Info("loaded environment file", "path", path)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Connect(ctx, cfg.DBURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	log.Info("connected to database",
		"host", pool.Config().ConnConfig.Host, "port", pool.Config().ConnConfig.Port,
		"query_exec_mode", pool.Config().ConnConfig.DefaultQueryExecMode.String())

	telegram := notify.NewTelegram(notify.TelegramAPI, cfg.TelegramBotToken, cfg.TelegramChatID, log)
	switch {
	case telegram != nil:
		log.Info("telegram order alerts enabled")
	case cfg.TelegramBotToken != "" || cfg.TelegramChatID != "":
		log.Warn("telegram order alerts disabled: set both TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID")
	default:
		log.Info("telegram order alerts disabled (TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID are empty)")
	}

	// Public demo: if a scheduled reset came due while the server was down or
	// asleep, do it now, before the first request is served, then keep checking.
	var demoResetter *demo.Resetter
	demoDone := make(chan struct{})
	if cfg.DemoMode {
		demoResetter = demo.New(pool, cfg.DemoResetInterval)
		log.Warn("DEMO_MODE is on: all data is replaced with sample data on schedule",
			"reset_interval", cfg.DemoResetInterval.String())
		demoResetter.CheckNow(ctx, log)
		go func() {
			defer close(demoDone)
			demoResetter.Run(ctx, time.Minute, log)
		}()
	} else {
		close(demoDone)
	}

	// Catch up on anything that expired while the server was down, then keep
	// sweeping in the background.
	svc := orders.NewService(pool)
	if res, err := svc.RunExpirySweep(ctx); err != nil {
		log.Error("startup expiry sweep failed", "err", err)
	} else {
		log.Info("startup expiry sweep", "expired_orders", len(res.ExpiredOrders), "spoiled_batches", len(res.SpoiledBatches))
	}
	sweeperDone := make(chan struct{})
	go func() {
		defer close(sweeperDone)
		svc.RunSweeper(ctx, cfg.ExpirySweepInterval, log)
	}()

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           api.NewHandler(pool, telegram, cfg.AllowedOrigins, log, api.WithDemo(demoResetter)),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	serveErr := make(chan error, 1)
	go func() {
		log.Info("EasyVege API listening", "addr", srv.Addr, "allowed_origins", cfg.AllowedOrigins,
			"expiry_sweep_interval", cfg.ExpirySweepInterval.String())
		serveErr <- srv.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("shutting down")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err = srv.Shutdown(shutdownCtx)
	stop()
	<-sweeperDone
	<-demoDone
	telegram.Wait() // let in-flight alerts finish
	return err
}
