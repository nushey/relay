package session

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

var ErrQuota = errors.New("quota exhausted; choose a target to continue")

type Preferences map[string]string

func ValidDefaultKey(key string) bool {
	switch key {
	case "plan", "implement", "review", "*":
		return true
	}
	return false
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
	if r.Automatic || r.Model == "" {
		if r.Role != "" {
			if value := c.Defaults[r.Role]; value != "" {
				return c.Target(value)
			}
		}
		if value := c.Defaults["*"]; value != "" {
			return c.Target(value)
		}
	}
	if r.Model == "" {
		return "", "", errors.New("no target specified and no default configured")
	}
	if r.Harness == "" {
		return c.Target(r.Model)
	}
	return c.Target(r.Harness + "/" + r.Model)
}
