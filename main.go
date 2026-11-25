package main

import (
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"time"

	"coins/internal/db"
	"coins/internal/handlers"
)

//go:embed web/templates/*.html web/static/*
var webFS embed.FS

func main() {
	port := flag.Int("port", 8080, "HTTP listen port")
	dbPath := flag.String("db", "coins.db", "path to SQLite database file")
	flag.Parse()

	store, err := db.Open(*dbPath)
	if err != nil {
		log.Fatalf("failed to open database %q: %v", *dbPath, err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			log.Printf("error closing database: %v", err)
		}
	}()

	templateFS, err := fs.Sub(webFS, "web/templates")
	if err != nil {
		log.Fatalf("failed to load embedded templates: %v", err)
	}
	staticFS, err := fs.Sub(webFS, "web/static")
	if err != nil {
		log.Fatalf("failed to load embedded static assets: %v", err)
	}

	h, err := handlers.New(store, templateFS)
	if err != nil {
		log.Fatalf("failed to initialize handlers: %v", err)
	}

	mux := http.NewServeMux()
	h.RegisterRoutes(mux, staticFS)

	addr := fmt.Sprintf(":%d", *port)
	httpServer := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	log.Printf("Coins listening on http://localhost%s (db: %s)", addr, *dbPath)
	if err := httpServer.ListenAndServe(); err != nil {
		log.Fatalf("server error: %v", err)
	}
}
