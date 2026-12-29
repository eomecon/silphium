package main

import (
	"os"

	"github.com/eomecon/silphium/internal/memory"
	"github.com/eomecon/silphium/internal/service"
)

// memoryOptions translates the embedding section of config.toml into memory
// options. With no embedding model configured (the default) it returns nil and
// memory stays on pure BM25.
func memoryOptions(cfg *service.Config) []memory.Option {
	if cfg == nil {
		return nil
	}
	ep, ok := cfg.EmbeddingEndpoint()
	if !ok {
		return nil
	}
	opts := []memory.Option{memory.WithEmbedder(memory.NewHTTPEmbedder(ep.BaseURL, ep.APIKey, ep.Model))}
	if ep.MinSimilarity > 0 {
		opts = append(opts, memory.WithVectorMinSimilarity(ep.MinSimilarity))
	}
	return opts
}

// memoryOptionsFromConfigFile is memoryOptions for commands that do not load
// config.toml themselves. A missing or invalid file simply means BM25 only.
func memoryOptionsFromConfigFile() []memory.Option {
	path := service.ConfigPath()
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	cfg, err := service.LoadConfig(path)
	if err != nil {
		return nil
	}
	return memoryOptions(cfg)
}
