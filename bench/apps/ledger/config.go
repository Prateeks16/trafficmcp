package main

import (
	"errors"
	"fmt"
	"strconv"
)

type config struct {
	API     string
	Token   string
	Workers int
	Proxy   string
}

const defaultWorkers = 4

// loadConfig reads the settings. getenv is os.Getenv, or a map in the tests.
func loadConfig(getenv func(string) string) (config, error) {
	cfg := config{API: getenv("LEDGER_API"), Token: getenv("LEDGER_TOKEN"), Workers: defaultWorkers, Proxy: getenv("HTTP_PROXY")}
	if cfg.API == "" {
		return cfg, errors.New("LEDGER_API is not set")
	}
	if cfg.Token == "" {
		return cfg, errors.New("LEDGER_TOKEN is not set")
	}
	if text := getenv("LEDGER_WORKERS"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil || n < 1 || n > 32 {
			return cfg, fmt.Errorf("LEDGER_WORKERS must be a number from 1 to 32, not %q", text)
		}
		cfg.Workers = n
	}
	return cfg, nil
}
