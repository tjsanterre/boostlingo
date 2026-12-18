package main

import (
	"boostlingo/internal/ratelimit"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

var routes = []string{"GET /hello", "GET /search", "POST /expensive"}

func newMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /hello", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "hello") })
	mux.HandleFunc("GET /search", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "search results") })
	mux.HandleFunc("POST /expensive", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "expensive done") })
	return mux
}

func main() {
	path := "configs/limits.json"
	if len(os.Args) > 1 {
		path = os.Args[1]
	}
	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	cfg, err := ratelimit.ParseConfig(data, routes)
	if err != nil {
		log.Fatalf("%s: %v", path, err)
	}
	srv := &http.Server{
		Addr:              ":8080",
		Handler:           ratelimit.Middleware(cfg, ratelimit.NewLimiter(time.Now), newMux()),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("shutdown: %v", err)
		}
	}()
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
