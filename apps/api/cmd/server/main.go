package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/caodinhluong/slotmatrix/internal/db"
	"github.com/caodinhluong/slotmatrix/internal/server"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	ctx := context.Background()
	port := envOr("API_PORT", "8085")
	dbURL := envOr("DATABASE_URL", "postgres://slotmatrix:slotmatrix_dev@localhost:5440/slotmatrix?sslmode=disable")
	redisAddr := envOr("REDIS_ADDR", "localhost:6383")
	jwtSecret := envOr("JWT_SECRET", "slotmatrix-v2-dev-jwt-secret-change-in-prod")
	autoSeed := strings.ToLower(envOr("AUTO_SEED", "true")) != "false"

	var pool *pgxpool.Pool
	var err error
	for attempt := 1; attempt <= 20; attempt++ {
		pool, err = pgxpool.New(ctx, dbURL)
		if err == nil {
			if pingErr := pool.Ping(ctx); pingErr == nil {
				break
			}
			pool.Close()
		}
		log.Printf("waiting for postgres (%d/20)...", attempt)
		time.Sleep(time.Second)
	}
	if err != nil {
		log.Fatalf("postgres init failed: %v", err)
	}
	defer pool.Close()

	if err := db.InitAndSeed(ctx, pool, autoSeed); err != nil {
		log.Fatalf("schema/seed failed: %v", err)
	}

	rdb := redis.NewClient(&redis.Options{Addr: redisAddr})
	if err := rdb.Ping(ctx).Err(); err != nil {
		log.Printf("warning: redis unavailable (%v) — falling back to PostgreSQL btree_gist only", err)
		rdb = nil
	}

	srv := server.New(pool, rdb, jwtSecret)
	log.Printf("SlotMatrix v2.0 Go API listening on :%s", port)
	if err := http.ListenAndServe(":"+port, srv.Handler()); err != nil {
		log.Fatal(err)
	}
}
