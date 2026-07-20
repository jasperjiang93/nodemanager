package config

import (
	"fmt"
	"os"

	"github.com/BurntSushi/toml"
)

type Config struct {
	General    GeneralConfig    `toml:"general"`
	Database   DatabaseConfig   `toml:"database"`
	Alerting   AlertingConfig   `toml:"alerting"`
	Simulation SimulationConfig `toml:"simulation"`
}

type AlertingConfig struct {
	// HealthCheckInterval is how many seconds to wait after a full round completes
	// before starting the next one.
	HealthCheckInterval int `toml:"health_check_interval"`
	// FailureThreshold is how many consecutive failures mark a node unhealthy.
	FailureThreshold int `toml:"failure_threshold"`
	// CheckTimeout is the per-probe timeout, in seconds.
	CheckTimeout int `toml:"check_timeout"`
	// MaxConcurrency caps how many probes run at once.
	MaxConcurrency int `toml:"max_concurrency"`
	// RegionDownThreshold is the share X of unhealthy nodes in a region, as a
	// percentage; the condition holds only when strictly exceeded.
	RegionDownThreshold int `toml:"region_down_threshold"`
	// RegionMinCustomers is the customer count Y a region alert must exceed;
	// like the percentage bound, the comparison is strict (affected > Y).
	RegionMinCustomers int `toml:"region_min_customers"`
	// RegionFailureThreshold is how many consecutive rounds the condition must hold
	// before a region alert fires.
	RegionFailureThreshold int `toml:"region_failure_threshold"`
}

// SimulationConfig tunes the fake prober. It exists only because the nodes have no
// real endpoints yet -- this whole section goes away once a real prober lands.
type SimulationConfig struct {
	// BaseFailureRate is the probe failure rate [0,1] in a healthy region: background noise.
	BaseFailureRate float64 `toml:"base_failure_rate"`
	// OutageFailureRate is the probe failure rate [0,1] in a region that is having an outage.
	OutageFailureRate float64 `toml:"outage_failure_rate"`
	// OutageRate is the probability [0,1] that a region enters an outage when its
	// phase is re-rolled.
	OutageRate float64 `toml:"outage_rate"`
	// HangRate is the fraction [0,1] of failed probes that hang until check_timeout
	// instead of failing fast, modelling a black-holing host rather than a refused
	// connection.
	HangRate float64 `toml:"hang_rate"`
	// PhaseDuration is how many seconds a region stays in one phase before its
	// outage/healthy status is re-rolled.
	PhaseDuration int `toml:"phase_duration"`
}

type GeneralConfig struct {
	LogLevel string `toml:"log_level"`
	Env      string `toml:"env"`
}

type DatabaseConfig struct {
	URL string `toml:"url"`
}

func Load(path string) (*Config, error) {
	var cfg Config
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return nil, fmt.Errorf("load config %s: %w", path, err)
	}

	// The environment variable wins over the config file, so the checked-in
	// localhost URL can be pointed at another database without editing config.toml.
	if url := os.Getenv("DATABASE_URL"); url != "" {
		cfg.Database.URL = url
	}

	return &cfg, nil
}
