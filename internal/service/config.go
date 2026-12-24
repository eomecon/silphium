package service

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// Config represents the service configuration.
type Config struct {
	// Database configuration
	DB DBConfig `toml:"db"`

	// Gateway configuration
	Gateway GatewayConfig `toml:"gateway"`
}

// DBConfig represents database configuration.
type DBConfig struct {
	Bind    string `toml:"bind"`
	User    string `toml:"user"`
	Pass    string `toml:"pass"`
	NS      string `toml:"namespace"`
	DB      string `toml:"database"`
	DataDir string `toml:"data_dir"`
	LogFile string `toml:"log_file"`
}

// GatewayConfig represents gateway configuration.
type GatewayConfig struct {
	Port         int    `toml:"port"`
	Upstream     string `toml:"upstream"`
	Host         string `toml:"host"`
	Compress     bool   `toml:"compress"`
	CompressMin  int    `toml:"compress_min"`
	CompressKeep int    `toml:"compress_keep"`
	LogFile      string `toml:"log_file"`
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	home := HomeDir()
	return &Config{
		DB: DBConfig{
			Bind:    "127.0.0.1:20180",
			User:    "root",
			Pass:    "root",
			NS:      "silphium",
			DB:      "main",
			DataDir: filepath.Join(home, ".silphium", "db"),
			LogFile: filepath.Join(home, ".silphium", "db", "db.log"),
		},
		Gateway: GatewayConfig{
			Port:         20188,
			Upstream:     "http://127.0.0.1:10178/v1",
			Host:         "127.0.0.1",
			Compress:     true,
			CompressMin:  1500,
			CompressKeep: 4,
			LogFile:      filepath.Join(home, ".silphium", "gateway", "gateway.log"),
		},
	}
}

// LoadConfig loads configuration from file. When the file does not exist yet,
// it writes the default configuration there first, so the user has a file to
// edit and the defaults are visible.
func LoadConfig(path string) (*Config, error) {
	cfg := DefaultConfig()

	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err := SaveConfig(path, cfg); err != nil {
			return nil, fmt.Errorf("write default config: %w", err)
		}
		return cfg, nil
	}

	if _, err := toml.DecodeFile(path, cfg); err != nil {
		return nil, fmt.Errorf("decode config: %w", err)
	}

	return cfg, nil
}

// SaveConfig saves configuration to file.
func SaveConfig(path string, cfg *Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}

	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create config file: %w", err)
	}
	defer f.Close()

	if err := toml.NewEncoder(f).Encode(cfg); err != nil {
		return fmt.Errorf("encode config: %w", err)
	}

	return nil
}

// HomeDir returns the user's home directory.
func HomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return home
}

// ConfigPath returns the default config file path.
func ConfigPath() string {
	return filepath.Join(HomeDir(), ".silphium", "config.toml")
}
