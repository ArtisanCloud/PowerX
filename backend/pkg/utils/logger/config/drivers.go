package config

import (
	"fmt"
	"net/url"
	"strings"
)

type OTLPConfig struct {
	Endpoint    string `yaml:"endpoint"`
	ServiceName string `yaml:"service_name,omitempty"`
}

func (c LogConfig) HasDriver(name string) bool {
	for _, driver := range c.Drivers {
		if driver == name {
			return true
		}
	}
	return false
}

// ResolveDrivers runs after legacy environment flags. An explicit list is
// authoritative, including when a legacy destination was previously enabled.
func (c *LogConfig) ResolveDrivers() error {
	if c.InvocationAudit != "" && c.InvocationAudit != "tiered" && c.InvocationAudit != "full" {
		return fmt.Errorf("log.invocation_audit must be tiered or full")
	}
	if c.Loki.Endpoint != "" {
		c.Loki.URL = c.Loki.Endpoint
	}
	if c.Drivers == nil {
		return nil
	}
	if len(c.Drivers) == 0 {
		return fmt.Errorf("log.drivers cannot be empty")
	}
	seen := map[string]bool{}
	for _, name := range c.Drivers {
		if seen[name] {
			return fmt.Errorf("duplicate log driver %q", name)
		}
		seen[name] = true
		var endpoint string
		switch name {
		case "stdout", "journald", "file":
			continue
		case "loki":
			endpoint = c.Loki.URL
		case "otlp":
			endpoint = c.OTLP.Endpoint
		default:
			return fmt.Errorf("unknown log driver %q", name)
		}
		u, err := url.Parse(endpoint)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(u.Host, "<>") {
			return fmt.Errorf("log.%s requires an HTTP(S) endpoint without credentials or query parameters", name)
		}
	}
	if seen["stdout"] && seen["journald"] {
		return fmt.Errorf("journald already uses stdout, choose only one")
	}
	c.Console = seen["stdout"] || seen["journald"]
	c.File.Enable = seen["file"]
	c.Loki.Enable = seen["loki"]
	return nil
}
