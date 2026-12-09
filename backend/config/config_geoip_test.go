package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGeoIPDefaults(t *testing.T) {
	cfg, err := LoadFile(filepath.Join(t.TempDir(), "settings.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	want := GeoIPConfig{
		Enabled:  true,
		IPv4Path: "./data/geoip/ip2region_v4.xdb",
		IPv6Path: "./data/geoip/ip2region_v6.xdb",
	}
	if cfg.GeoIP != want {
		t.Errorf("GeoIP = %+v, want %+v", cfg.GeoIP, want)
	}
}

func TestGeoIPEnvironmentOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.yaml")
	yaml := "geoIP:\n  enabled: true\n  ipv4Path: file-v4.xdb\n  ipv6Path: file-v6.xdb\n"
	if err := os.WriteFile(path, []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GEOIP_ENABLED", "false")
	t.Setenv("GEOIP_IPV4_PATH", "env-v4.xdb")
	t.Setenv("GEOIP_IPV6_PATH", "env-v6.xdb")

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	want := GeoIPConfig{Enabled: false, IPv4Path: "env-v4.xdb", IPv6Path: "env-v6.xdb"}
	if cfg.GeoIP != want {
		t.Errorf("GeoIP with environment = %+v, want %+v", cfg.GeoIP, want)
	}

	cfg, err = LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want = GeoIPConfig{Enabled: true, IPv4Path: "file-v4.xdb", IPv6Path: "file-v6.xdb"}
	if cfg.GeoIP != want {
		t.Errorf("GeoIP from file = %+v, want %+v", cfg.GeoIP, want)
	}
}
