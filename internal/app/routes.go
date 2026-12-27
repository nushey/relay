package app

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

const clearRoute = "-"

func (a *app) routeCommand(args string) error {
	fields := strings.Fields(args)
	if len(fields) > 3 {
		return errors.New("usage: /route [role [CLI/model [effort]|-]]")
	}
	routes := a.coord.Routes()
	if routes == nil {
		routes = map[session.RouteRole]session.Route{}
	}
	var role session.RouteRole
	if len(fields) > 0 {
		role = session.RouteRole(fields[0])
	} else if role = a.askRouteRole(routes); role == "" {
		return nil
	}
	if !slices.Contains(session.RouteRoles(), role) {
		var roles []string
		for _, known := range session.RouteRoles() {
			roles = append(roles, string(known))
		}
		return fmt.Errorf("unknown role %q; use one of: %s", role, strings.Join(roles, ", "))
	}
	var choice string
	if len(fields) > 1 {
		choice = fields[1]
	} else if choice = a.askRouteTarget(role, routes[role]); choice == "" {
		return nil
	}
	if choice == clearRoute && len(fields) < 3 {
		delete(routes, role)
		if err := a.saveRoutes(routes); err != nil {
			return err
		}
		a.system("Route · " + string(role) + " cleared.")
		return nil
	}
	name, model, err := a.coord.Target(choice)
	if err != nil {
		return err
	}
	var effort string
	if len(fields) == 3 {
		effort = fields[2]
		if err := a.coord.ValidateEffort(name, model, effort); err != nil {
			return err
		}
	} else {
		var ok bool
		if effort, ok = a.chooseEffort(name, model, routes[role].Effort); !ok {
			return nil
		}
	}
	route := session.Route{Model: name + "/" + model, Effort: effort}
	routes[role] = route
	if err := a.saveRoutes(routes); err != nil {
		return err
	}
	a.system("Route · " + string(role) + " · " + formatRoute(route))
	return nil
}

func (a *app) askRouteRole(routes map[session.RouteRole]session.Route) session.RouteRole {
	var options []tui.SelectOption
	for _, role := range session.RouteRoles() {
		status := "not set"
		if route, ok := routes[role]; ok {
			status = formatRoute(route)
			if _, _, err := a.coord.Target(route.Model); err != nil {
				status += " (unavailable)"
			}
		}
		options = append(options, tui.SelectOption{Label: string(role) + " · " + status, Value: string(role)})
	}
	return session.RouteRole(a.prompter.ask(tui.Prompt{Kind: tui.Select, Text: "Route · Select role", Options: options}))
}

func (a *app) askRouteTarget(role session.RouteRole, saved session.Route) string {
	var options []tui.SelectOption
	if saved.Model != "" {
		options = append(options, tui.SelectOption{Label: "(clear route)", Value: clearRoute})
	}
	for _, target := range a.modelList() {
		options = append(options, tui.SelectOption{Label: target, Value: target, Active: target == saved.Model})
	}
	return a.prompter.ask(tui.Prompt{Kind: tui.Select, Text: "Route · " + string(role), Options: options})
}

func formatRoute(route session.Route) string {
	if route.Effort == "" {
		return route.Model
	}
	return route.Model + " (" + route.Effort + ")"
}

func (a *app) saveRoutes(routes map[session.RouteRole]session.Route) error {
	if err := a.store.SaveRoutes(routes); err != nil {
		return err
	}
	a.coord.SetRoutes(routes)
	return nil
}

func (a *app) loadRoutes() map[session.RouteRole]session.Route {
	routes, err := a.store.Routes()
	if err != nil {
		a.fail("Warning: could not read saved routes: " + err.Error())
		return nil
	}
	return routes
}

func (a *app) routingState() session.RuntimeState {
	h := a.conversation.snapshot()
	return session.RuntimeState{
		Active: session.ActiveTarget{Harness: h.Harness, Model: cmp.Or(h.Model, h.Observed), Effort: a.conversation.effectiveEffort()},
		Quota:  a.limits.quotaSnapshot(time.Now()),
	}
}
