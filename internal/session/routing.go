package session

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

var ErrQuota = errors.New("quota exhausted; choose a target to continue")

var errUnavailable = errors.New("target unavailable")

type RouteRole string

const (
	RouteImplementation   RouteRole = "implementation"
	RouteCodeReview       RouteRole = "code-review"
	RouteAcceptanceReview RouteRole = "acceptance-review"
	RouteResearch         RouteRole = "research"
)

func RouteRoles() []RouteRole {
	return []RouteRole{RouteImplementation, RouteCodeReview, RouteAcceptanceReview, RouteResearch}
}

type Route struct {
	Model  string `json:"model"`
	Effort string `json:"effort,omitempty"`
}

type RouteStatus struct {
	Route
	Available         bool   `json:"available"`
	Exhausted         bool   `json:"exhausted"`
	UnsupportedEffort string `json:"unsupported_effort,omitempty"`
}

type ActiveTarget struct {
	Harness string `json:"harness,omitempty"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
}

type Quota struct {
	Remaining map[string]int            `json:"remaining,omitempty"`
	Groups    map[string]map[string]int `json:"groups,omitempty"`
	Exhausted bool                      `json:"exhausted"`
	ResetsAt  time.Time                 `json:"resets_at,omitzero"`
}

type RuntimeState struct {
	Active ActiveTarget
	Quota  map[string]Quota
}

type Catalog struct {
	Models  map[string][]string              `json:"models"`
	Efforts map[string]map[string]EffortSpec `json:"efforts"`
	Active  ActiveTarget                     `json:"active"`
	Quota   map[string]Quota                 `json:"quota"`
	Routes  map[RouteRole]RouteStatus        `json:"routes"`
}

type EffortSpec struct {
	Levels  []string `json:"levels"`
	Default string   `json:"default,omitempty"`
}

type ModelSpec struct {
	ID          string
	DisplayName string
	Aliases     []string
	Effort      EffortSpec
}

func (c *Coordinator) SetModelSpecs(specs map[string][]ModelSpec) {
	c.modelSpecs = make(map[string]map[string]ModelSpec, len(specs))
	for name, models := range specs {
		index := make(map[string]ModelSpec)
		for _, model := range models {
			for _, alias := range model.Aliases {
				index[alias] = model
			}
		}
		for _, model := range models {
			index[model.ID] = model
		}
		c.modelSpecs[name] = index
	}
}

func (c *Coordinator) DisplayName(name, model string) string {
	return c.modelSpecs[name][model].DisplayName
}

func (c *Coordinator) Efforts(name, model string) EffortSpec {
	spec := c.modelSpecs[name][model].Effort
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

func (c *Coordinator) SetRoutes(routes map[RouteRole]Route) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.routes = maps.Clone(routes)
}

func (c *Coordinator) Routes() map[RouteRole]Route {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.routes)
}

func (c *Coordinator) runtimeState() RuntimeState {
	if c.Runtime == nil {
		return RuntimeState{}
	}
	return c.Runtime()
}

func (c *Coordinator) Catalog() Catalog {
	state := c.runtimeState()
	catalog := Catalog{
		Models:  c.Models(),
		Efforts: map[string]map[string]EffortSpec{},
		Active:  state.Active,
		Quota:   map[string]Quota{},
		Routes:  map[RouteRole]RouteStatus{},
	}
	maps.Copy(catalog.Quota, state.Quota)
	for name, models := range c.models {
		for _, model := range models {
			spec := c.Efforts(name, model)
			if len(spec.Levels) == 0 {
				continue
			}
			if catalog.Efforts[name] == nil {
				catalog.Efforts[name] = map[string]EffortSpec{}
			}
			catalog.Efforts[name][model] = spec
		}
	}
	routes := c.Routes()
	for _, role := range RouteRoles() {
		route, ok := routes[role]
		if !ok {
			continue
		}
		status := RouteStatus{Route: route}
		if name, model, err := c.Target(route.Model); err == nil {
			status.Available, status.Exhausted = true, state.Quota[name].Exhausted
			if c.ValidateEffort(name, model, route.Effort) != nil {
				status.Effort, status.UnsupportedEffort = "", route.Effort
			}
		}
		catalog.Routes[role] = status
	}
	return catalog
}

func (c *Coordinator) Available(name, model string) bool {
	return slices.Contains(c.models[name], model) || slices.Contains(c.Aliases[name], model)
}

func (c *Coordinator) Target(value string) (string, string, error) {
	if value == "" {
		return "", "", fmt.Errorf("%w: empty", errUnavailable)
	}
	if name, model, ok := strings.Cut(value, "/"); ok {
		if model == "" || !c.Available(name, model) {
			return "", "", fmt.Errorf("%w: %s", errUnavailable, value)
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
		return "", "", fmt.Errorf("%w: %s", errUnavailable, value)
	}
	return found, value, nil
}

func (c *Coordinator) resolve(r Request) (name, model, effort string, err error) {
	if r.Harness != "" || r.Model != "" || r.Role == "" {
		if r.Model == "" {
			return "", "", "", errors.New("no target specified")
		}
		value := r.Model
		if r.Harness != "" {
			value = r.Harness + "/" + r.Model
		}
		name, model, err = c.Target(value)
		return name, model, r.Effort, err
	}
	if !slices.Contains(RouteRoles(), r.Role) {
		var roles []string
		for _, role := range RouteRoles() {
			roles = append(roles, string(role))
		}
		return "", "", "", fmt.Errorf("unknown role %q; use one of: %s", r.Role, strings.Join(roles, ", "))
	}
	route, ok := c.routes[r.Role]
	if !ok {
		return "", "", "", fmt.Errorf("no route configured for role %q; specify a model or configure it with /route", r.Role)
	}
	if name, model, err = c.Target(route.Model); err != nil {
		return "", "", "", err
	}
	effort = r.Effort
	if effort == "" && c.ValidateEffort(name, model, route.Effort) == nil {
		effort = route.Effort
	}
	return name, model, effort, nil
}

func (c *Coordinator) rejection(cause error, quota map[string]Quota) error {
	var healthy, unverified []string
	for _, name := range slices.Sorted(maps.Keys(c.models)) {
		if quota[name].Exhausted {
			continue
		}
		for _, model := range c.models[name] {
			if quota[name].confirmed() {
				healthy = append(healthy, name+"/"+model)
			} else {
				unverified = append(unverified, name+"/"+model)
			}
		}
	}
	var alternatives []string
	if len(healthy) > 0 {
		alternatives = append(alternatives, "confirmed healthy alternatives: "+strings.Join(healthy, ", "))
	}
	if len(unverified) > 0 {
		alternatives = append(alternatives, "other available alternatives (quota unverified): "+strings.Join(unverified, ", "))
	}
	if len(alternatives) == 0 {
		alternatives = []string{"available alternatives: none"}
	}
	return fmt.Errorf("%w; %s. Do not silently replace a model the user requested; ask the user", cause, strings.Join(alternatives, "; "))
}

func (q Quota) confirmed() bool {
	for _, left := range q.Remaining {
		if left <= 0 {
			return false
		}
	}
	return !q.Exhausted && len(q.Remaining) > 0 && len(q.Groups) == 0
}

func exhausted(name, model string, quota Quota) error {
	reset := ", reset unknown (run /usage to refresh)"
	if !quota.ResetsAt.IsZero() {
		reset = ", resets " + quota.ResetsAt.Format(time.RFC3339)
	}
	return fmt.Errorf("quota exhausted for %s/%s (provider %s)%s", name, model, name, reset)
}
