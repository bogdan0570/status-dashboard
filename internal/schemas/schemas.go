package schemas

import "time"

type Config struct {
	Targets []Target `yaml:"targets"`
}

// Settings is the contents of config.yaml.
type Settings struct {
	Interval time.Duration `yaml:"interval"`
}

type Target struct {
	Name    string        `yaml:"name"`
	Type    string        `yaml:"type"`
	Adress  string        `yaml:"address"`
	Timeout time.Duration `yaml:"timeout"`
	// MaxLatency is optional (0 = off). When a check takes at least this
	// long, the target counts as slow and an alert is sent.
	MaxLatency time.Duration `yaml:"maxLatency,omitempty"`
}
