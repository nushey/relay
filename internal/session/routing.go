package session

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

var ErrQuota = errors.New("quota exhausted; choose a target to continue")

type EffortSpec struct {
	Levels  []string
	Default string
}

type ModelSpec struct {
	ID      string
	Aliases []string
	Effort  EffortSpec
}

func (c *Coordinator) SetModelSpecs(specs map[string][]ModelSpec) {
	c.efforts = make(map[string]map[string]EffortSpec, len(specs))
	for name, models := range specs {
		index := make(map[string]EffortSpec)
		for _, model := range models {
			for _, alias := range model.Aliases {
				index[alias] = model.Effort
			}
		}
		for _, model := range models {
			index[model.ID] = model.Effort
		}
		c.efforts[name] = index
	}
}

func (c *Coordinator) Efforts(name, model string) EffortSpec {
	spec := c.efforts[name][model]
	spec.Levels = slices.Clone(spec.Levels)
	return spec
}

func (c *Coordinator) ValidateEffort(name, model, effort string) error {
	if effort == "" {
		return nil
	}
	levels := c.Efforts(name, model).Levels
	if len(levels) == 0 {
		return fmt.Errorf("%s/%s does not support effort; omit it", name, model)
	}
	if !slices.Contains(levels, effort) {
		return fmt.Errorf("unsupported effort %q for %s/%s; supported: %s", effort, name, model, strings.Join(levels, ", "))
	}
	return nil
}

func (c *Coordinator) Available(name, model string) bool {
	return slices.Contains(c.models[name], model) || slices.Contains(c.Aliases[name], model)
}

func (c *Coordinator) Target(value string) (string, string, error) {
	if value == "" {
		return "", "", errors.New("target unavailable: empty")
	}
	if name, model, ok := strings.Cut(value, "/"); ok {
		if model == "" || !c.Available(name, model) {
			return "", "", fmt.Errorf("target unavailable: %s", value)
		}
		return name, model, nil
	}
	var found string
	for _, name := range slices.Sorted(maps.Keys(c.models)) {
		if c.Available(name, value) {
			if found != "" {
				return "", "", fmt.Errorf("ambiguous model %q; specify harness/model", value)
			}
			found = name
		}
	}
	if found == "" {
		return "", "", fmt.Errorf("target unavailable: %s", value)
	}
	return found, value, nil
}

func (c *Coordinator) resolve(r Request) (string, string, error) {
	if r.Model == "" {
		return "", "", errors.New("no target specified")
	}
	if r.Harness == "" {
		return c.Target(r.Model)
	}
	return c.Target(r.Harness + "/" + r.Model)
}
