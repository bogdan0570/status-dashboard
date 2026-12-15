package schemas

import "time"

type Config struct {
	Targets []Target `yaml:"targets"`
}

type Settings struct {
	Interval time.Duration `yaml:"interval"`
}

type Target struct {
	Name         string        `yaml:"name"`
	Type         string        `yaml:"type"`
	Adress       string        `yaml:"address"`
	Timeout      time.Duration `yaml:"timeout"`
	MaxLatency   time.Duration `yaml:"maxLatency,omitempty"`
	ExpectStatus string        `yaml:"expectStatus,omitempty"`
	ExpectText   string        `yaml:"expectText,omitempty"`
}
