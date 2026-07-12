package config

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

const (
	defaultListenAddress = ":9115"
	defaultProbeTimeout  = 3 * time.Second
	maxTargets           = 1000
	maxTagKeys           = 16
	maxTagValueLength    = 256
)

var (
	tagNamePattern   = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
	reservedTagNames = map[string]struct{}{
		"ip_version": {},
		"source":     {},
		"target":     {},
	}
)

// Duration adds strict YAML duration decoding to time.Duration.
type Duration struct {
	time.Duration
}

func (d *Duration) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode {
		return errors.New("duration must be a string such as 10s or 500ms")
	}

	value, err := time.ParseDuration(node.Value)
	if err != nil {
		return fmt.Errorf("parse duration %q: %w", node.Value, err)
	}
	d.Duration = value
	return nil
}

type Config struct {
	Server  ServerConfig   `yaml:"server"`
	Source  SourceConfig   `yaml:"source"`
	Probe   ProbeConfig    `yaml:"probe"`
	Targets []TargetConfig `yaml:"targets"`
}

type ServerConfig struct {
	Listen string `yaml:"listen"`
}

type SourceConfig struct {
	Name string            `yaml:"name"`
	Tags map[string]string `yaml:"tags"`
}

type ProbeConfig struct {
	Interval Duration `yaml:"interval"`
	Timeout  Duration `yaml:"timeout"`
}

type TargetConfig struct {
	Address string            `yaml:"address"`
	Tags    map[string]string `yaml:"tags"`
	addr    netip.Addr
}

// Addr returns the parsed and normalized target address.
func (t TargetConfig) Addr() netip.Addr {
	return t.addr
}

// Load decodes and validates a configuration file. Unknown YAML fields and
// trailing documents are rejected to prevent configuration typos from being
// silently ignored.
func Load(path string) (*Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open config %q: %w", path, err)
	}
	defer file.Close()

	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)

	var cfg Config
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("decode config %q: %w", path, err)
	}

	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, fmt.Errorf("decode config %q: multiple YAML documents are not supported", path)
		}
		return nil, fmt.Errorf("decode trailing config content %q: %w", path, err)
	}

	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("validate config %q: %w", path, err)
	}
	return &cfg, nil
}

func (c *Config) validate() error {
	if c.Server.Listen == "" {
		c.Server.Listen = defaultListenAddress
	}
	if strings.TrimSpace(c.Server.Listen) != c.Server.Listen {
		return errors.New("server.listen must not contain leading or trailing whitespace")
	}
	_, portText, err := net.SplitHostPort(c.Server.Listen)
	if err != nil {
		return fmt.Errorf("server.listen %q must be in host:port form: %w", c.Server.Listen, err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("server.listen %q contains an invalid TCP port", c.Server.Listen)
	}

	if strings.TrimSpace(c.Source.Name) == "" {
		return errors.New("source.name is required")
	}
	if strings.TrimSpace(c.Source.Name) != c.Source.Name {
		return errors.New("source.name must not contain leading or trailing whitespace")
	}
	if len(c.Source.Name) > 128 || !utf8.ValidString(c.Source.Name) {
		return errors.New("source.name must be valid UTF-8 and no longer than 128 bytes")
	}
	for _, character := range c.Source.Name {
		if unicode.IsControl(character) {
			return errors.New("source.name must not contain control characters")
		}
	}
	if err := validateTags("source.tags", c.Source.Tags); err != nil {
		return err
	}

	if c.Probe.Interval.Duration <= 0 {
		return errors.New("probe.interval must be greater than zero")
	}
	if c.Probe.Timeout.Duration == 0 {
		c.Probe.Timeout.Duration = defaultProbeTimeout
	}
	if c.Probe.Timeout.Duration < 0 {
		return errors.New("probe.timeout must be greater than zero")
	}
	if c.Probe.Timeout.Duration >= c.Probe.Interval.Duration {
		return errors.New("probe.timeout must be less than probe.interval")
	}

	if len(c.Targets) == 0 {
		return errors.New("at least one target is required")
	}
	if len(c.Targets) > maxTargets {
		return fmt.Errorf("targets exceeds the maximum of %d", maxTargets)
	}

	seenTargets := make(map[string]struct{}, len(c.Targets))
	targetTagKeys := make(map[string]struct{})
	for index := range c.Targets {
		target := &c.Targets[index]
		if target.Address == "" {
			return fmt.Errorf("targets[%d].address is required", index)
		}

		addr, err := netip.ParseAddr(target.Address)
		if err != nil {
			return fmt.Errorf("targets[%d].address %q is not a valid IP address: %w", index, target.Address, err)
		}
		addr = addr.Unmap()
		if addr.IsUnspecified() || addr.IsMulticast() {
			return fmt.Errorf("targets[%d].address %q must be a unicast IP address", index, target.Address)
		}
		if addr.Is6() && addr.IsLinkLocalUnicast() && addr.Zone() == "" {
			return fmt.Errorf("targets[%d].address %q is link-local and requires an interface zone", index, target.Address)
		}
		if addr.Is6() && !addr.IsLinkLocalUnicast() && addr.Zone() != "" {
			return fmt.Errorf("targets[%d].address %q uses an interface zone on a non-link-local address", index, target.Address)
		}

		normalized := addr.String()
		if _, exists := seenTargets[normalized]; exists {
			return fmt.Errorf("targets[%d].address %q duplicates an existing target", index, normalized)
		}
		seenTargets[normalized] = struct{}{}
		target.addr = addr
		target.Address = normalized

		if err := validateTags(fmt.Sprintf("targets[%d].tags", index), target.Tags); err != nil {
			return err
		}
		for key := range target.Tags {
			targetTagKeys[key] = struct{}{}
		}
	}

	if len(targetTagKeys) > maxTagKeys {
		keys := make([]string, 0, len(targetTagKeys))
		for key := range targetTagKeys {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		return fmt.Errorf("target tags define %d unique keys, maximum is %d: %s", len(keys), maxTagKeys, strings.Join(keys, ", "))
	}

	return nil
}

func validateTags(field string, tags map[string]string) error {
	if len(tags) > maxTagKeys {
		return fmt.Errorf("%s defines %d keys, maximum is %d", field, len(tags), maxTagKeys)
	}
	keys := make([]string, 0, len(tags))
	for key := range tags {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := tags[key]
		if !tagNamePattern.MatchString(key) || strings.HasPrefix(key, "__") {
			return fmt.Errorf("%s contains invalid key %q", field, key)
		}
		if _, reserved := reservedTagNames[key]; reserved {
			return fmt.Errorf("%s contains reserved key %q", field, key)
		}
		if len(value) > maxTagValueLength {
			return fmt.Errorf("%s value for key %q exceeds %d bytes", field, key, maxTagValueLength)
		}
	}
	return nil
}
