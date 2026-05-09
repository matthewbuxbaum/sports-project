package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// SportYAML is one entry from config/sports.yaml.
type SportYAML struct {
	Key         string `yaml:"key"`
	Label       string `yaml:"label"`
	ESPNSport   string `yaml:"espn_sport"`
	ESPNLeague  string `yaml:"espn_league"`
	Active      bool   `yaml:"active"`
	SeasonPhase string `yaml:"season_phase"`
}

// SeasonYAML is one entry from config/seasons.yaml.
type SeasonYAML struct {
	Current string    `yaml:"current"`
	Start   time.Time `yaml:"start"`
}

// LoadSports parses config/sports.yaml.
func LoadSports(path string) ([]SportYAML, error) {
	if path == "" {
		path = "config/sports.yaml"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var doc struct {
		Sports []SportYAML `yaml:"sports"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return doc.Sports, nil
}

// LoadSeasons parses config/seasons.yaml as a map keyed by sport.
func LoadSeasons(path string) (map[string]SeasonYAML, error) {
	if path == "" {
		path = "config/seasons.yaml"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		// Seasons file is optional; return empty map.
		if os.IsNotExist(err) {
			return map[string]SeasonYAML{}, nil
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	out := map[string]SeasonYAML{}
	if err := yaml.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return out, nil
}
