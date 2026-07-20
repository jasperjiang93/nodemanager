package main

import (
	"context"
	"log"
	"os/signal"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"

	"nodemanager/internal/config"
	"nodemanager/internal/database"
	"nodemanager/internal/health"
	"nodemanager/internal/repository"
)

func main() {
	cfg, err := config.Load("config.toml")
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	db, err := sqlx.Connect("pgx", cfg.Database.URL)
	if err != nil {
		log.Fatalf("connect database: %v", err)
	}
	defer db.Close()

	if err := database.Migrate(db); err != nil {
		log.Fatalf("run migrations: %v", err)
	}
	log.Println("database migrations up to date")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	checker := health.NewChecker(
		repository.NewNodeRepository(db),
		&health.SimulatedProber{
			BaseFailureRate:   cfg.Simulation.BaseFailureRate,
			OutageFailureRate: cfg.Simulation.OutageFailureRate,
			OutageRate:        cfg.Simulation.OutageRate,
			HangRate:          cfg.Simulation.HangRate,
			PhaseDuration:     time.Duration(cfg.Simulation.PhaseDuration) * time.Second,
		},
		health.Alerter{},
		cfg.Alerting,
	)

	// Run returns on its own once ctx is cancelled, so running it inline is fine.
	checker.Run(ctx)
	log.Println("node manager exited")
}
