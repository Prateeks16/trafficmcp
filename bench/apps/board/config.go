package main

import (
	"errors"
	"fmt"
	"strconv"
)

type config struct {
	API     string
	User    string
	Workers int
}

const defaultWorkers = 4

// loadConfig reads the settings. getenv is os.Getenv, or a map in the tests.
func loadConfig(getenv func(string) string) (config, error) {
	cfg := config{API: getenv("BOARD_API"), User: getenv("BOARD_USER"), Workers: defaultWorkers}
	if cfg.API == "" {
		return cfg, errors.New("BOARD_API is not set")
	}
	if cfg.User == "" {
		cfg.User = "demo"
	}
	if text := getenv("BOARD_WORKERS"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil || n < 1 || n > 64 {
			return cfg, fmt.Errorf("BOARD_WORKERS must be a number from 1 to 64, not %q", text)
		}
		cfg.Workers = n
	}
	return cfg, nil
}
