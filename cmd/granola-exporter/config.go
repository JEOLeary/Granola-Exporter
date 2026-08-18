package main

import (
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Output           *string `yaml:"output"`
	GranolaPath      *string `yaml:"granola-path"`
	Days             *int    `yaml:"days"`
	Since            *string `yaml:"since"`
	Overwrite        *bool   `yaml:"overwrite"`
	Debug            *bool   `yaml:"debug"`
	Exclude          *string `yaml:"exclude"`
	RefreshTokenFile *string `yaml:"refresh-token-file"`

	// logging
	LogFile       *string `yaml:"log-file"`
	LogMaxSize    *int    `yaml:"log-max-size"`
	LogMaxBackups *int    `yaml:"log-max-backups"`
	LogMaxAge     *int    `yaml:"log-max-age"`
	LogCompress   *bool   `yaml:"log-compress"`
}

func findConfigPath() string {
	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		if args[i] == "-config" && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(args[i], "-config=") {
			return strings.TrimPrefix(args[i], "-config=")
		}
	}
	for _, p := range []string{"granola-exporter.yaml", "granola-exporter.yml"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func loadConfig(path string) *Config {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil
	}
	return &cfg
}

func strVal(s *string, def string) string {
	if s != nil {
		return *s
	}
	return def
}

func intVal(i *int, def int) int {
	if i != nil {
		return *i
	}
	return def
}

func boolVal(b *bool, def bool) bool {
	if b != nil {
		return *b
	}
	return def
}
