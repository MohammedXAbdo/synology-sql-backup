package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"synosqlbackup/internal/backup"
	"synosqlbackup/internal/config"
	"synosqlbackup/internal/crypto"
	"synosqlbackup/internal/db"
	"synosqlbackup/internal/notify"
	"synosqlbackup/internal/scheduler"
	"synosqlbackup/internal/web"
)

func main() {
	listenFlag := flag.String("listen", "", "HTTP listen address (default :9850)")
	dataDirFlag := flag.String("data-dir", "", "SQLite & master key directory")
	backupDirFlag := flag.String("backup-dir", "", "Default backup storage directory")
	flag.Parse()

	cfg, err := config.Load(*listenFlag, *dataDirFlag, *backupDirFlag)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	vault, err := crypto.OpenVault(cfg.DataDir)
	if err != nil {
		log.Fatalf("open credential vault: %v", err)
	}

	store, err := db.Open(cfg.DataDir)
	if err != nil {
		log.Fatalf("open SQLite store: %v", err)
	}
	defer func() { _ = store.Close() }()

	notifier := notify.NewDispatcher(store, vault)
	manager := backup.NewManager(store, vault, notifier, cfg.BackupDir)
	sched := scheduler.New(store, manager)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sched.Start(ctx)

	webSrv := web.NewServer(store, vault, manager, notifier, cfg.Version)
	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           webSrv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		log.Println("shutting down gracefully...")
		cancel()
		shutdownCtx, sCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer sCancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}()

	log.Printf("Active SQL Backup %s listening on %s (data=%s, backups=%s)",
		cfg.Version, cfg.ListenAddr, cfg.DataDir, cfg.BackupDir)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("HTTP server error: %v", err)
	}
}
