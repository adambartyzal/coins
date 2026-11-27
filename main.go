package main

import (
	"context"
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
	allowRegister := flag.Bool("allow-register", true, "allow new user registrations")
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

	if n, err := store.ProcessDueRecurring(context.Background(), time.Now().Format("2006-01-02")); err != nil {
		log.Printf("warning: process recurring rules on startup: %v", err)
	} else if n > 0 {
		log.Printf("processed %d due recurring transaction(s)", n)
	}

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
	h.SetAllowRegister(*allowRegister)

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
