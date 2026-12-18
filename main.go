package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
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
	path := "limits.json"
	if len(os.Args) > 1 {
		path = os.Args[1]
	}
	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	cfg, err := ParseConfig(data, routes)
	if err != nil {
		log.Fatalf("%s: %v", path, err)
	}
	log.Fatal(http.ListenAndServe(":8080", Middleware(cfg, NewLimiter(time.Now), newMux())))
}
