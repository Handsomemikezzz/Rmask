// Command rmask-gateway runs the LLM masking gateway.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"rmask/gateway/internal/config"
	"rmask/gateway/internal/proxy"
	"rmask/gateway/internal/redisstore"
	"rmask/llm/audit"
	"rmask/llm/store"
)

func main() { os.Exit(run()) }

func run() int {
	path := flag.String("config", "", "gateway YAML or JSON configuration path")
	listen := flag.String("listen", "", "HTTP listen address (overrides configuration)")
	check := flag.Bool("check", false, "validate configuration and exit")
	flag.Parse()
	if *path == "" {
		fmt.Fprintln(os.Stderr, "gateway: -config is required")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := config.LoadFile(ctx, *path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway: configuration validation failed")
		return 1
	}
	address := *listen
	if address == "" {
		address = cfg.Listen
	}
	if address == "" {
		address = "127.0.0.1:8080"
	}
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway: invalid listen address")
		return 1
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		fmt.Fprintln(os.Stderr, "gateway: invalid listen port")
		return 1
	}
	if *check {
		fmt.Fprintln(os.Stdout, "gateway: configuration is valid")
		return 0
	}

	var db store.Store
	switch cfg.Backend {
	case config.BackendMemory:
		// Explicitly configured: mappings do not survive a restart.
		fmt.Fprintln(os.Stderr, "gateway: using the in-process store; mappings are lost on restart")
		db = store.NewMemory(cfg.Store)
	case config.BackendRedis:
		client := redis.NewClient(cfg.Redis)
		defer client.Close()
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := client.Ping(check).Err()
		if err == nil {
			err = redisstore.ValidateRedis(check, client)
		}
		cancel()
		if errors.Is(err, redisstore.ErrRedisDeployment) {
			fmt.Fprintln(os.Stderr, "gateway: Redis must be 7.4 or later with maxmemory-policy noeviction and appendonly yes")
			return 1
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "gateway: Redis is unavailable")
			return 1
		}
		db = redisstore.NewRedis(client, cfg.Store)
	default:
		fmt.Fprintln(os.Stderr, "gateway: configuration validation failed")
		return 1
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true
	transport.ResponseHeaderTimeout = 30 * time.Second
	defer transport.CloseIdleConnections()
	handler, err := proxy.New(proxy.Options{Config: cfg, Store: db, Audit: audit.New(os.Stdout),
		Client: &http.Client{Transport: transport, Timeout: 15 * time.Minute}})
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway: handler initialization failed")
		return 1
	}
	srv := &http.Server{
		Addr: address, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
		IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32 << 10, ErrorLog: log.New(io.Discard, "", 0),
	}
	errs := make(chan error, 1)
	go func() { errs <- srv.ListenAndServe() }()
	select {
	case err := <-errs:
		if !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintln(os.Stderr, "gateway: HTTP server failed")
			return 1
		}
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdown); err != nil {
			_ = srv.Close()
			fmt.Fprintln(os.Stderr, "gateway: graceful shutdown timed out")
			return 1
		}
	}
	return 0
}
