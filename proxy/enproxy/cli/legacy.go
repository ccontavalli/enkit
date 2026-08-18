package main

import (
	"strings"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/proxy/enproxy"
	"github.com/ccontavalli/enkit/proxy/httpp"
)

// legacyConfig is the pre-module enproxy config format.
type legacyConfig struct {
	Mapping []httpp.Mapping
	Domains []string
	Tunnels []string
}

func (cfg legacyConfig) looksLegacy() bool {
	if len(cfg.Mapping) == 0 {
		return false
	}

	for _, mapping := range cfg.Mapping {
		if strings.TrimSpace(mapping.To) != "" {
			return true
		}
		if mapping.Transform != nil {
			return true
		}
	}
	return false
}

func (cfg legacyConfig) upgrade(_ string) (enproxy.Config, error) {
	if len(cfg.Tunnels) > 0 {
		return enproxy.Config{}, kflags.NewUsageErrorf(
			"legacy tunnel allowlists are no longer supported; define a NASSH mapping and an authorization policy with destination matchers",
		)
	}
	upgraded := enproxy.Config{
		Mapping: make([]enproxy.Mapping, 0, len(cfg.Mapping)+1),
		Domains: append([]string(nil), cfg.Domains...),
	}

	for _, mapping := range cfg.Mapping {
		upgraded.Mapping = append(upgraded.Mapping, enproxy.Mapping{
			Name:   mapping.Name,
			From:   mapping.From,
			Auth:   mapping.Auth,
			Target: enproxy.Target{Proxy: &enproxy.ProxyTarget{To: mapping.To, Transform: mapping.Transform}},
		})
	}

	return upgraded, nil
}
