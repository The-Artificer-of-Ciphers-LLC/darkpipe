// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package compose

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// ComposeFile represents a docker-compose.yml file
type ComposeFile struct {
	Version  string                       `yaml:"version"`
	Services map[string]*ComposeService   `yaml:"services"`
	Networks map[string]*ComposeNetwork   `yaml:"networks"`
	Volumes  map[string]*ComposeVolume    `yaml:"volumes,omitempty"`
	Secrets  map[string]*ComposeSecret    `yaml:"secrets,omitempty"`
}

// ComposeService represents a service in docker-compose
type ComposeService struct {
	Image         string                 `yaml:"image,omitempty"`
	Build         *ComposeBuild          `yaml:"build,omitempty"`
	ContainerName string                 `yaml:"container_name,omitempty"`
	Restart       string                 `yaml:"restart,omitempty"`
	Init          bool                   `yaml:"init,omitempty"`
	SecurityOpt   []string               `yaml:"security_opt,omitempty"`
	CapDrop       []string               `yaml:"cap_drop,omitempty"`
	CapAdd        []string               `yaml:"cap_add,omitempty"`
	GroupAdd      []string               `yaml:"group_add,omitempty"`
	ReadOnly      bool                   `yaml:"read_only,omitempty"`
	Tmpfs         []string               `yaml:"tmpfs,omitempty"`
	Command       []string               `yaml:"command,omitempty"`
	Ports         []string               `yaml:"ports,omitempty"`
	Environment   ComposeEnvironment     `yaml:"environment,omitempty"`
	Volumes       []string               `yaml:"volumes,omitempty"`
	Networks      []string               `yaml:"networks,omitempty"`
	DependsOn     ComposeDependsOn       `yaml:"depends_on,omitempty"`
	Secrets       []string               `yaml:"secrets,omitempty"`
	Devices       []string               `yaml:"devices,omitempty"`
	ExtraHosts    []string               `yaml:"extra_hosts,omitempty"`
	HealthCheck   *ComposeHealthCheck    `yaml:"healthcheck,omitempty"`
	Deploy        *ComposeDeploy         `yaml:"deploy,omitempty"`
	Profiles      []string               `yaml:"profiles,omitempty"`
}

// ComposeBuild represents build configuration
type ComposeBuild struct {
	Context    string `yaml:"context"`
	Dockerfile string `yaml:"dockerfile"`
}

// ComposeHealthCheck represents health check configuration
type ComposeHealthCheck struct {
	Test        []string `yaml:"test"`
	Interval    string   `yaml:"interval"`
	Timeout     string   `yaml:"timeout"`
	Retries     int      `yaml:"retries"`
	StartPeriod string   `yaml:"start_period,omitempty"`
}

// ComposeDeploy represents deployment configuration
type ComposeDeploy struct {
	Resources *ComposeResources `yaml:"resources,omitempty"`
}

// ComposeResources represents resource limits
type ComposeResources struct {
	Limits       *ComposeResourceLimits `yaml:"limits,omitempty"`
	Reservations *ComposeResourceLimits `yaml:"reservations,omitempty"`
}

// ComposeResourceLimits represents resource limit values
type ComposeResourceLimits struct {
	Memory string `yaml:"memory,omitempty"`
	CPUs   string `yaml:"cpus,omitempty"`
}

// ComposeNetwork represents a network in docker-compose
type ComposeNetwork struct {
	Driver string `yaml:"driver,omitempty"`
}

// ComposeVolume represents a volume in docker-compose
type ComposeVolume struct {
	Driver string `yaml:"driver,omitempty"`
}

// ComposeSecret represents a secret in docker-compose
type ComposeSecret struct {
	File string `yaml:"file"`
}

// ComposeEnvironment supports both YAML mappings (KEY: VAL) and YAML
// sequences (- KEY=VAL) when unmarshaling docker-compose files.
type ComposeEnvironment map[string]string

// UnmarshalYAML decodes either a mapping node or a sequence of KEY=VALUE strings.
func (e *ComposeEnvironment) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.MappingNode:
		var m map[string]string
		if err := value.Decode(&m); err != nil {
			return err
		}
		*e = m
		return nil
	case yaml.SequenceNode:
		var items []string
		if err := value.Decode(&items); err != nil {
			return err
		}
		m := make(map[string]string, len(items))
		for _, item := range items {
			k, v, _ := strings.Cut(item, "=")
			m[k] = v
		}
		*e = m
		return nil
	default:
		return fmt.Errorf("environment: unexpected YAML node kind %v", value.Kind)
	}
}

// ComposeDependsOnCondition represents a structured depends_on condition in docker-compose.
type ComposeDependsOnCondition struct {
	Condition string `yaml:"condition"`
}

// ComposeDependsOn supports both short-form string lists (["redis"]) and
// long-form condition maps ({"rspamd": {Condition: "service_healthy"}}) in YAML.
type ComposeDependsOn struct {
	Services   []string
	Conditions map[string]ComposeDependsOnCondition
}

// IsZero reports whether no dependencies are configured.
func (d ComposeDependsOn) IsZero() bool {
	return len(d.Services) == 0 && len(d.Conditions) == 0
}

// Has reports whether service is listed in either short or long form.
func (d ComposeDependsOn) Has(service string) bool {
	for _, s := range d.Services {
		if s == service {
			return true
		}
	}
	_, ok := d.Conditions[service]
	return ok
}

// Condition returns the condition for service if configured in long form.
func (d ComposeDependsOn) Condition(service string) (string, bool) {
	c, ok := d.Conditions[service]
	if !ok {
		return "", false
	}
	return c.Condition, true
}

// MarshalYAML encodes ComposeDependsOn as a string slice when only plain
// service names are present, or as a condition map when conditions are set.
func (d ComposeDependsOn) MarshalYAML() (any, error) {
	if len(d.Conditions) == 0 {
		return d.Services, nil
	}
	merged := make(map[string]ComposeDependsOnCondition, len(d.Services)+len(d.Conditions))
	for _, s := range d.Services {
		merged[s] = ComposeDependsOnCondition{Condition: "service_started"}
	}
	for k, v := range d.Conditions {
		merged[k] = v
	}
	return merged, nil
}

// UnmarshalYAML decodes either a YAML sequence of service names or a mapping of
// service names to condition objects.
func (d *ComposeDependsOn) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.SequenceNode:
		var services []string
		if err := value.Decode(&services); err != nil {
			return err
		}
		d.Services = services
		d.Conditions = nil
		return nil
	case yaml.MappingNode:
		var conditions map[string]ComposeDependsOnCondition
		if err := value.Decode(&conditions); err != nil {
			return err
		}
		d.Services = nil
		d.Conditions = conditions
		return nil
	default:
		return fmt.Errorf("depends_on: unexpected YAML node kind %v", value.Kind)
	}
}
