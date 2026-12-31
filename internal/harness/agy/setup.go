package agy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/nushey/relay/internal/harness"
)

type acpCapabilities struct {
	Load    bool `json:"loadSession"`
	Session struct {
		Resume *struct{} `json:"resume"`
	} `json:"sessionCapabilities"`
}

func (a *agent) setup(ctx context.Context, model, resume string) error {
	capabilities, err := a.initialize(ctx)
	if err != nil {
		return err
	}
	state, err := a.openSession(ctx, capabilities, resume)
	if err != nil {
		return err
	}
	if err := a.adoptSession(state, resume); err != nil {
		return err
	}
	if err := a.setMode(ctx, state); err != nil {
		return err
	}
	state, err = a.selectModel(ctx, state, model)
	if err != nil {
		return err
	}
	a.adoptEffort(state.thoughtLevelOptions())
	if a.options.Effort == "" {
		return nil
	}
	return a.applyEffort(ctx, a.options.Effort)
}

func (a *agent) initialize(ctx context.Context) (acpCapabilities, error) {
	var initialization struct {
		Protocol int             `json:"protocolVersion"`
		Agent    acpCapabilities `json:"agentCapabilities"`
	}
	if err := a.call(ctx, "initialize", map[string]any{
		"protocolVersion": 1, "clientCapabilities": map[string]any{}, "clientInfo": map[string]string{"name": "relay", "version": "0.1.0"},
	}, &initialization); err != nil {
		return acpCapabilities{}, err
	}
	if initialization.Protocol != 1 {
		return acpCapabilities{}, fmt.Errorf("unsupported Antigravity ACP protocol version %d", initialization.Protocol)
	}
	return initialization.Agent, nil
}

func (a *agent) sessionParams() (map[string]any, error) {
	cwd := a.options.WorkDir
	if cwd == "" {
		var err error
		if cwd, err = os.Getwd(); err != nil {
			return nil, err
		}
	}
	servers := []map[string]any{}
	if a.options.Executable != "" {
		servers = append(servers, map[string]any{
			"name": harness.MCPServerName(), "command": a.options.Executable, "args": []string{"mcp"},
			"env": mcpEnvList(a.options),
		})
	}
	return map[string]any{"cwd": cwd, "mcpServers": servers}, nil
}

func (a *agent) openSession(ctx context.Context, capabilities acpCapabilities, resume string) (acpModelState, error) {
	params, err := a.sessionParams()
	if err != nil {
		return acpModelState{}, err
	}
	method := "session/new"
	if resume != "" {
		switch {
		case capabilities.Session.Resume != nil:
			method = "session/resume"
		case capabilities.Load:
			method = "session/load"
		default:
			return acpModelState{}, harness.NewError("agy", harness.KindSessionNotFound, "Antigravity does not support restoring ACP sessions", nil)
		}
		params["sessionId"] = resume
	}
	var state acpModelState
	err = a.call(ctx, method, params, &state)
	var rpcErr *acpRPCError
	if method == "session/resume" && capabilities.Load && errors.As(err, &rpcErr) && rpcErr.code == -32603 {
		method = "session/load"
		state = acpModelState{}
		err = a.call(ctx, method, params, &state)
	}
	if resume != "" && errors.As(err, &rpcErr) && rpcErr.code == -32002 {
		return acpModelState{}, harness.NewError("agy", harness.KindSessionNotFound, err.Error(), err)
	}
	if err != nil {
		return acpModelState{}, err
	}
	return state, nil
}

func (a *agent) adoptSession(state acpModelState, resume string) error {
	id := state.SessionID
	if resume != "" && id == "" {
		id = resume
	}
	if resume != "" && id != resume {
		return harness.NewError("agy", harness.KindSessionNotFound, "Antigravity returned a different session ID", nil)
	}
	if id == "" {
		return harness.NewError("agy", harness.KindProtocol, "Antigravity returned an unexpected session ID", nil)
	}
	var offered []string
	for _, m := range state.Modes.Available {
		if m.ID != "" {
			offered = append(offered, m.ID)
		}
	}
	a.stateMu.Lock()
	a.id = id
	a.availableModes = offered
	a.stateMu.Unlock()
	return nil
}

func (a *agent) selectModel(ctx context.Context, state acpModelState, model string) (acpModelState, error) {
	config, current, models := state.modelOptions()
	a.models, a.modelConfig = models, config
	a.model.Store(current)
	if model == "" || model == current {
		return state, nil
	}
	if len(models) > 0 && !slices.ContainsFunc(models, func(spec harness.ModelSpec) bool { return spec.ID == model }) {
		return state, fmt.Errorf("Antigravity model %q is unavailable", model)
	}
	method := "session/set_model"
	params := map[string]any{"sessionId": a.ID(), "modelId": model}
	if config != "" {
		method = "session/set_config_option"
		params = map[string]any{"sessionId": a.ID(), "configId": config, "value": model}
	}
	a.model.Store("")
	state = acpModelState{}
	if err := a.call(ctx, method, params, &state); err != nil {
		return state, err
	}
	_, observed, _ := state.modelOptions()
	if observed != "" {
		a.model.Store(observed)
	}
	if a.Model() != "" && a.Model() != model {
		return state, fmt.Errorf("Antigravity selected %q for requested model %q", a.Model(), model)
	}
	return state, nil
}

func (a *agent) adoptEffort(config, current string, levels []string) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	a.thoughtConfig, a.effort, a.efforts = config, current, levels
}

func (a *agent) applyEffort(ctx context.Context, effort string) error {
	a.stateMu.RLock()
	sessionID, config, offered := a.id, a.thoughtConfig, a.efforts
	a.stateMu.RUnlock()
	if config == "" || !slices.Contains(offered, effort) {
		return effortRejected(effort, "available: "+strings.Join(offered, ", "), nil)
	}
	var state acpModelState
	if err := a.call(ctx, "session/set_config_option", map[string]string{"sessionId": sessionID, "configId": config, "value": effort}, &state); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return effortRejected(effort, err.Error(), err)
	}
	observedConfig, observed, levels := state.thoughtLevelOptions()
	if observed != effort {
		return effortRejected(effort, fmt.Sprintf("observed %q", observed), nil)
	}
	a.adoptEffort(observedConfig, observed, levels)
	return nil
}

func effortRejected(effort, detail string, cause error) error {
	return harness.NewError("agy", harness.KindEffortRejected, fmt.Sprintf("Antigravity did not apply the %s effort: %s", effort, detail), cause)
}

func (a *agent) SetEffort(ctx context.Context, effort string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if effort == "" || a.ID() == "" {
		return harness.ErrLiveEffortUnsupported
	}
	wait, done := a.Grace(ctx, a.grace)
	defer done()
	err := a.applyEffort(wait, effort)
	if err != nil && ctx.Err() != nil && !a.Alive() {
		return ctx.Err()
	}
	return err
}

func (a *agent) Effort() string {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.effort
}

func (a *agent) effortSpec() harness.EffortSpec {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return harness.EffortSpec{Levels: slices.Clone(a.efforts), Default: a.effort}
}

func mcpEnvList(o harness.Options) []map[string]string {
	return []map[string]string{
		{"name": "RELAY_ENDPOINT", "value": o.Endpoint},
		{"name": "RELAY_SECRET", "value": o.Secret},
	}
}
