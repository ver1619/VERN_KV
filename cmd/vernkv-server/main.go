// Standalone network server binary (vernkv-server) exposing a VernKV database over Redis RESP2 (TCP) and HTTP JSON REST.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ver1619/VERN_KV/engine"
	"github.com/ver1619/VERN_KV/server"
)

func main() {
	dbPath := flag.String("db", "./database", "Database directory path")
	respAddr := flag.String("resp-addr", "127.0.0.1:6379", "Redis RESP2 TCP listen address (empty to disable)")
	httpAddr := flag.String("http-addr", "127.0.0.1:8080", "HTTP JSON API listen address (empty to disable)")
	syncWrites := flag.Bool("sync", true, "Fsync WAL on every write commit (set -sync=false for max local throughput)")
	flag.Parse()

	if err := os.MkdirAll(*dbPath, 0700); err != nil {
		log.Fatalf("failed to create database directory: %v", err)
	}

	cfg := engine.DefaultConfig()
	cfg.SyncWrites = *syncWrites
	db, err := engine.Open(*dbPath, cfg)
	if err != nil {
		log.Fatalf("failed to open database: %v", err)
	}

	creds, err := engine.LoadCredentials(engine.GetVaultPath(*dbPath))
	if err != nil {
		_ = db.Close()
		log.Fatalf("failed to load credentials: %v", err)
	}

	srv := server.New(db, creds, server.Config{
		RESPAddr: *respAddr,
		HTTPAddr: *httpAddr,
	})
	if err := srv.Start(); err != nil {
		_ = db.Close()
		log.Fatalf("failed to start server: %v", err)
	}

	fmt.Printf("VERNKV_READY resp=%s http=%s\n", srv.RESPAddr(), srv.HTTPAddr())
	fmt.Printf("VernKV server running (db=%s, resp=%s, http=%s)\n", *dbPath, srv.RESPAddr(), srv.HTTPAddr())

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh

	fmt.Println("\nShutting down VernKV server...")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	if err := db.Close(); err != nil {
		log.Printf("error closing db: %v", err)
	}
}
