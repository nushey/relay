package harness

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nushey/relay/internal/harness/process"
)

var codexPolicies = map[Mode]struct{ approval, reviewer, sandbox, applied string }{
	ModeAsk:  {"untrusted", "user", "danger-full-access", "dangerFullAccess"},
	ModeAuto: {"on-request", "auto_review", "workspace-write", "workspaceWrite"},
	ModeYolo: {"never", "user", "danger-full-access", "dangerFullAccess"},
}

type codexProvider struct{}

func (codexProvider) Name() string { return "codex" }

func (codexProvider) Open(ctx context.Context, options Options, model, resume string) (Agent, error) {
	return openCodex(ctx, exec.CommandContext, options, model, resume)
}

func (codexProvider) Discover(ctx context.Context) (Models, error) {
	return codexModels(ctx, exec.CommandContext)
}

func (codexProvider) Usage(ctx context.Context) ProviderUsage {
	return codexUsage(ctx, exec.CommandContext)
}

type Codex struct {
	*process.Process[codexMessage]
	options  Options
	threadID string
	model    string
	nextID   int
	early    []codexMessage
	progress tracker
	edits    map[string][]string
	grace    time.Duration
}

type codexMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *codexRPCError  `json:"error"`
}

type codexRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type codexTurn struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  *struct {
		Message string          `json:"message"`
		Info    json.RawMessage `json:"codexErrorInfo"`
	} `json:"error"`
}

func openCodex(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd, options Options, model, resume string) (*Codex, error) {
	c, err := startCodex(ctx, command, options)
	if err != nil {
		return nil, err
	}
	if err := c.openThread(ctx, options.Executable, options.Endpoint, model, resume); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func startCodex(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd, options Options) (*Codex, error) {
	p, err := process.Start[codexMessage](ctx, process.Spec{
		Command: command, Name: "Codex", Executable: "codex", Args: []string{"app-server", "--stdio"}, WorkDir: options.WorkDir, Redact: options.redact,
	})
	if err != nil {
		return nil, err
	}
	c := &Codex{Process: p, options: options, progress: tracker{options: options}, grace: process.DefaultGrace}
	if err := c.initialize(ctx); err != nil {
		c.Close()
		if strings.Contains(p.Stderr(), "failed to initialize sqlite state runtime") {
			return nil, errors.New("Codex App Server could not initialize SQLite. Check write access to the Codex state directory")
		}
		return nil, err
	}
	return c, nil
}

func (c *Codex) initialize(ctx context.Context) error {
	if err := c.call(ctx, "initialize", map[string]any{
		"clientInfo": map[string]string{"name": "relay", "title": "Relay", "version": "0.1.0"},
	}, nil); err != nil {
		return err
	}
	if err := c.Send(map[string]any{"method": "initialized"}); err != nil {
		return err
	}
	var account struct {
		Account struct {
			Type string `json:"type"`
		} `json:"account"`
	}
	if err := c.call(ctx, "account/read", map[string]bool{"refreshToken": false}, &account); err != nil {
		return err
	}
	if account.Account.Type != "chatgpt" {
		return harnessError("codex", KindAuth, "Codex requires an active ChatGPT sign-in", nil)
	}
	return nil
}

func (c *Codex) openThread(ctx context.Context, executable, endpoint, model, resume string) error {
	method := "thread/start"
	params := make(map[string]any)
	if resume != "" {
		method = "thread/resume"
		params["threadId"] = resume
		params["excludeTurns"] = true
	}
	if executable != "" {
		server := "mcp_servers." + relayServerName()
		params["config"] = map[string]any{server: map[string]any{
			"command":  executable,
			"args":     []string{"mcp"},
			"env":      mcpEnvMap(Options{Endpoint: endpoint, Secret: c.options.Secret}),
			"required": true,
		}}
	}
	if model != "" {
		params["model"] = model
	}
	if c.options.WorkDir != "" {
		params["cwd"] = c.options.WorkDir
	}
	policy, managed := codexPolicies[c.options.Mode]
	if c.options.ReadOnly {
		if c.options.Mode != ModeAsk {
			policy.approval = "never"
		} else {
			policy.approval = "untrusted"
		}
		policy.reviewer, policy.sandbox, policy.applied, managed = "user", "read-only", "readOnly", true
	}
	if managed {
		params["approvalPolicy"], params["approvalsReviewer"], params["sandbox"] = policy.approval, policy.reviewer, policy.sandbox
	}
	var thread struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model    string          `json:"model"`
		Approval json.RawMessage `json:"approvalPolicy"`
		Reviewer string          `json:"approvalsReviewer"`
		Sandbox  struct {
			Type string `json:"type"`
		} `json:"sandbox"`
	}
	if err := c.call(ctx, method, params, &thread); err != nil {
		return err
	}
	if resume != "" && thread.Thread.ID != resume {
		return harnessError("codex", KindSessionNotFound, "Codex did not return the requested thread ID", nil)
	}
	if thread.Thread.ID == "" {
		return harnessError("codex", KindProtocol, "Codex did not return a thread ID", nil)
	}
	if model != "" && thread.Model != "" && thread.Model != model {
		return fmt.Errorf("Codex selected %q for requested model %q", thread.Model, model)
	}
	if managed && (string(thread.Approval) != strconv.Quote(policy.approval) || thread.Reviewer != policy.reviewer || thread.Sandbox.Type != policy.applied) {
		return c.options.Mode.rejected("codex", "Codex", fmt.Sprintf("%s, %s, %s", thread.Approval, thread.Reviewer, thread.Sandbox.Type))
	}
	c.threadID = thread.Thread.ID
	c.model = thread.Model
	return nil
}

func (c *Codex) ID() string {
	return c.threadID
}

func (c *Codex) Model() string {
	return c.model
}

func (c *Codex) SetMode(context.Context, Mode) error {
	return ErrLiveModeUnsupported
}

func (c *Codex) Skills() []Skill { return nil }

func codexModels(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd) (Models, error) {
	c, err := startCodex(ctx, command, Options{})
	if err != nil {
		return Models{}, err
	}
	defer c.Close()

	params := map[string]any{"includeHidden": false}
	seen := make(map[string]bool)
	cursors := make(map[string]bool)
	var models Models
	for {
		var page struct {
			Data []struct {
				ID              string   `json:"id"`
				Model           string   `json:"model"`
				Hidden          bool     `json:"hidden"`
				InputModalities []string `json:"inputModalities"`
			} `json:"data"`
			NextCursor string `json:"nextCursor"`
		}
		if err := c.call(ctx, "model/list", params, &page); err != nil {
			return Models{}, err
		}
		for _, entry := range page.Data {
			if entry.Hidden || (len(entry.InputModalities) > 0 && !slices.Contains(entry.InputModalities, "text")) {
				continue
			}
			model := entry.Model
			if model == "" {
				model = entry.ID
			}
			if model != "" && !seen[model] {
				models.IDs = append(models.IDs, model)
				seen[model] = true
			}
		}
		if page.NextCursor == "" {
			break
		}
		if cursors[page.NextCursor] {
			return Models{}, errors.New("Codex repeated a model list cursor")
		}
		cursors[page.NextCursor] = true
		params["cursor"] = page.NextCursor
	}
	if cwd, err := os.Getwd(); err == nil {
		var res struct {
			Data []struct {
				Skills []struct {
					Name             string `json:"name"`
					Description      string `json:"description"`
					ShortDescription string `json:"shortDescription"`
					Enabled          *bool  `json:"enabled"`
				} `json:"skills"`
			} `json:"data"`
		}
		if err := c.call(ctx, "skills/list", map[string]any{"cwds": []string{cwd}}, &res); err == nil {
			seenSkill := make(map[string]bool)
			for _, group := range res.Data {
				for _, s := range group.Skills {
					if s.Enabled != nil && !*s.Enabled {
						continue
					}
					name := cleanSkillText(s.Name)
					if name == "" || seenSkill[name] {
						continue
					}
					seenSkill[name] = true
					models.Skills = append(models.Skills, Skill{
						Name:        name,
						Description: cmp.Or(cleanSkillText(s.ShortDescription), cleanSkillText(s.Description)),
					})
				}
			}
			slices.SortFunc(models.Skills, func(a, b Skill) int { return cmp.Compare(a.Name, b.Name) })
		}
	}
	return models, nil
}

type codexRateWindow struct {
	UsedPercent        float64 `json:"usedPercent"`
	WindowDurationMins int     `json:"windowDurationMins"`
	ResetsAt           int64   `json:"resetsAt"`
}

type codexRateLimit struct {
	LimitID   string           `json:"limitId"`
	LimitName string           `json:"limitName"`
	PlanType  string           `json:"planType"`
	Primary   *codexRateWindow `json:"primary"`
	Secondary *codexRateWindow `json:"secondary"`
}

func (r codexRateLimit) windows() []UsageWindow {
	var out []UsageWindow
	for _, item := range []struct {
		fallback string
		w        *codexRateWindow
	}{
		{"primary", r.Primary},
		{"secondary", r.Secondary},
	} {
		if item.w == nil {
			continue
		}
		var resets time.Time
		if item.w.ResetsAt > 0 {
			resets = time.Unix(item.w.ResetsAt, 0).UTC()
		}
		out = append(out, UsageWindow{
			Label:       cmp.Or(formatWindowMinutes(item.w.WindowDurationMins), item.fallback),
			UsedPercent: clampPercent(item.w.UsedPercent),
			ResetsAt:    resets,
		})
	}
	return out
}

func codexUsage(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd) ProviderUsage {
	u := ProviderUsage{Provider: "codex"}
	c, err := startCodex(ctx, command, Options{})
	if err != nil {
		u.Err = err.Error()
		return u
	}
	defer c.Close()

	var res struct {
		RateLimits          *codexRateLimit           `json:"rateLimits"`
		RateLimitsByLimitID map[string]codexRateLimit `json:"rateLimitsByLimitId"`
	}
	if err := c.call(ctx, "account/rateLimits/read", map[string]any{}, &res); err != nil {
		u.Err = err.Error()
		return u
	}
	seen := map[string]bool{}
	add := func(fallbackID string, rl codexRateLimit) {
		id := cmp.Or(rl.LimitID, fallbackID)
		if id != "" {
			if seen[id] {
				return
			}
			seen[id] = true
		}
		if u.Plan == "" && rl.PlanType != "" {
			u.Plan = rl.PlanType
		}
		if ws := rl.windows(); len(ws) > 0 {
			u.Groups = append(u.Groups, UsageGroup{
				Name:    cmp.Or(rl.LimitName, id),
				Windows: ws,
			})
		}
	}
	if res.RateLimits != nil {
		add("", *res.RateLimits)
	}
	keys := make([]string, 0, len(res.RateLimitsByLimitID))
	for k := range res.RateLimitsByLimitID {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		add(k, res.RateLimitsByLimitID[k])
	}
	if len(u.Groups) == 0 {
		u.Note = "no usage limits reported"
	}
	return u
}

func (c *Codex) Turn(ctx context.Context, input string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	wait, done := process.Grace(ctx, c.grace)
	defer done()
	text, err := c.turn(ctx, wait, input)
	if ctx.Err() != nil {
		c.Close()
		return text, ctx.Err()
	}
	return text, err
}

func (c *Codex) turn(ctx, wait context.Context, input string) (string, error) {
	var started struct {
		Turn codexTurn `json:"turn"`
	}
	params := map[string]any{
		"threadId": c.threadID,
		"input":    []map[string]string{{"type": "text", "text": input}},
	}
	if err := c.call(wait, "turn/start", params, &started); err != nil {
		return "", err
	}
	if started.Turn.ID == "" {
		return "", harnessError("codex", KindProtocol, "Codex did not return a turn ID", nil)
	}
	stop := context.AfterFunc(ctx, func() {
		c.HoldTree()
		_ = c.Send(map[string]any{"id": "relay-interrupt", "method": "turn/interrupt", "params": map[string]string{
			"threadId": c.threadID, "turnId": started.Turn.ID,
		}})
	})
	defer stop()
	var answer []string
	for {
		var message codexMessage
		if len(c.early) != 0 {
			message, c.early = c.early[0], c.early[1:]
		} else {
			m, err := c.receive(wait)
			if err != nil {
				return strings.Join(answer, "\n\n"), fmt.Errorf("Codex turn ended without confirmation: %w", err)
			}
			if !m.turnEvent() {
				continue
			}
			message = m
		}
		var event struct {
			ThreadID string    `json:"threadId"`
			TurnID   string    `json:"turnId"`
			Turn     codexTurn `json:"turn"`
			ToModel  string    `json:"toModel"`
			Item     struct {
				Type  string `json:"type"`
				Text  string `json:"text"`
				Phase string `json:"phase"`
			} `json:"item"`
		}
		if err := json.Unmarshal(message.Params, &event); err != nil {
			return strings.Join(answer, "\n\n"), fmt.Errorf("decode Codex turn event: %w", err)
		}
		if event.ThreadID != c.threadID {
			continue
		}
		id := event.TurnID
		if message.Method == "turn/completed" {
			id = event.Turn.ID
		}
		if id != started.Turn.ID {
			continue
		}
		switch message.Method {
		case "item/completed":
			if event.Item.Type == "agentMessage" && event.Item.Phase != "commentary" && event.Item.Text != "" {
				answer = append(answer, event.Item.Text)
			}
		case "model/rerouted":
			if event.ToModel != "" {
				c.model = event.ToModel
			}
		case "turn/completed":
			text := strings.Join(answer, "\n\n")
			if event.Turn.Status == "completed" {
				return text, nil
			}
			if event.Turn.Error != nil {
				switch string(event.Turn.Error.Info) {
				case `"usageLimitExceeded"`, `"rateLimitExceeded"`, `"sessionBudgetExceeded"`, `"apiKeySpendLimitExceeded"`,
					`"projectSpendLimitExceeded"`, `"organizationSpendLimitExceeded"`, `"gatewaySpendLimitExceeded"`:
					return text, harnessError("codex", KindQuota, "Codex quota exhausted: "+c.options.redact(event.Turn.Error.Message), nil)
				}
				return text, harnessError("codex", KindProtocol, fmt.Sprintf("Codex turn %s: %s", event.Turn.Status, c.options.redact(event.Turn.Error.Message)), nil)
			}
			return text, harnessError("codex", KindProtocol, fmt.Sprintf("Codex turn %s", event.Turn.Status), nil)
		}
	}
}

func (m codexMessage) turnEvent() bool {
	return m.Method == "item/completed" || m.Method == "model/rerouted" || m.Method == "turn/completed"
}

func (c *Codex) call(ctx context.Context, method string, params, result any) error {
	c.nextID++
	id := strconv.Itoa(c.nextID)
	if err := c.Send(map[string]any{"id": c.nextID, "method": method, "params": params}); err != nil {
		return err
	}
	for {
		message, err := c.receive(ctx)
		if err != nil {
			return fmt.Errorf("Codex %s: %w", method, err)
		}
		if method == "turn/start" && message.turnEvent() {
			c.early = append(c.early, message)
		}
		if message.Method != "" || string(message.ID) != id {
			continue
		}
		if message.Error != nil {
			msg := fmt.Sprintf("Codex %s (%d): %s", method, message.Error.Code, c.options.redact(message.Error.Message))
			if message.Error.Code == -32600 && strings.Contains(message.Error.Message, "no rollout found") {
				return harnessError("codex", KindSessionNotFound, msg, errors.New(msg))
			}
			return harnessError("codex", KindProtocol, msg, nil)
		}
		if result == nil {
			return nil
		}
		if err := json.Unmarshal(message.Result, result); err != nil {
			return fmt.Errorf("decode Codex %s result: %w", method, err)
		}
		return nil
	}
}

func (c *Codex) receive(ctx context.Context) (codexMessage, error) {
	for {
		message, err := c.Process.Receive(ctx)
		if err != nil {
			return message, err
		}
		c.track(message)
		if len(message.ID) == 0 || message.Method == "" {
			return message, nil
		}
		reply, err := c.reply(message)
		if err != nil {
			return message, err
		}
		if err := c.Send(reply); err != nil {
			return message, err
		}
	}
}

type codexItem struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Command string `json:"command"`
	Actions []struct {
		Command string `json:"command"`
	} `json:"commandActions"`
	Changes []struct {
		Path string `json:"path"`
		Kind struct {
			Move string `json:"move_path"`
		} `json:"kind"`
	} `json:"changes"`
	Server string `json:"server"`
	Tool   string `json:"tool"`
	Query  string `json:"query"`
}

func (i codexItem) command() string {
	if len(i.Actions) == 1 && i.Actions[0].Command != "" {
		return i.Actions[0].Command
	}
	return i.Command
}

func (i codexItem) paths() []string {
	var paths []string
	for _, change := range i.Changes {
		paths = append(paths, change.Path)
		if change.Kind.Move != "" {
			paths = append(paths, change.Kind.Move)
		}
	}
	return paths
}

func (c *Codex) track(message codexMessage) {
	if message.Method != "item/started" && message.Method != "item/completed" {
		return
	}
	var event struct {
		ThreadID string    `json:"threadId"`
		Item     codexItem `json:"item"`
	}
	if json.Unmarshal(message.Params, &event) != nil || event.ThreadID != c.threadID {
		return
	}
	item := event.Item
	if message.Method == "item/completed" {
		c.progress.finish(item.ID)
		delete(c.edits, item.ID)
		return
	}
	switch item.Type {
	case "commandExecution":
		c.progress.start(item.ID, "Command: "+item.command())
	case "fileChange":
		if c.edits == nil {
			c.edits = map[string][]string{}
		}
		c.edits[item.ID] = item.paths()
		c.progress.start(item.ID, "Edit: "+strings.Join(item.paths(), ", "))
	case "mcpToolCall":
		c.progress.start(item.ID, "MCP: "+item.Server+"/"+item.Tool)
	case "webSearch":
		c.progress.start(item.ID, "Web search: "+item.Query)
	}
}

func (c *Codex) reply(message codexMessage) (map[string]any, error) {
	reply := map[string]any{"id": message.ID}
	switch message.Method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		request, err := c.permission(message)
		if err != nil {
			return nil, err
		}
		decision := "decline"
		writes := c.options.ReadOnly && message.Method == "item/fileChange/requestApproval"
		if !writes && c.options.approve(request) {
			decision = "accept"
		}
		reply["result"] = map[string]string{"decision": decision}
	case "item/permissions/requestApproval":
		var request struct {
			Permissions json.RawMessage `json:"permissions"`
			Reason      string          `json:"reason"`
		}
		if err := json.Unmarshal(message.Params, &request); err != nil {
			return nil, fmt.Errorf("decode Codex permissions request: %w", err)
		}
		var scopes map[string]json.RawMessage
		_ = json.Unmarshal(request.Permissions, &scopes)
		writes := c.options.ReadOnly && scopes["fileSystem"] != nil && string(scopes["fileSystem"]) != "null"
		granted := json.RawMessage(`{}`)
		if !writes && len(request.Permissions) > 0 && c.options.approve(Permission{
			Action: "get additional permissions for this turn",
			Detail: withReason(toolPermission("", request.Permissions).Detail, request.Reason),
		}) {
			granted = request.Permissions
		}
		reply["result"] = map[string]any{"permissions": granted, "scope": "turn"}
	case "item/tool/requestUserInput":
		var request struct {
			Questions []struct {
				ID       string   `json:"id"`
				Header   string   `json:"header"`
				Question string   `json:"question"`
				IsOther  bool     `json:"isOther"`
				IsSecret bool     `json:"isSecret"`
				Options  []Choice `json:"options"`
			} `json:"questions"`
		}
		if err := json.Unmarshal(message.Params, &request); err != nil {
			return nil, fmt.Errorf("decode Codex user input request: %w", err)
		}
		questions := make([]Question, len(request.Questions))
		for i, q := range request.Questions {
			questions[i] = Question{ID: q.ID, Header: c.options.redact(q.Header), Text: c.options.redact(q.Question), Choices: q.Options, Other: q.IsOther, Secret: q.IsSecret}
		}
		var answers map[string][]string
		ok := false
		if len(questions) > 0 {
			answers, ok = c.options.host().Ask(questions)
		}
		if !ok {
			reply["error"] = codexRPCError{Code: -32800, Message: "The user cancelled the request"}
			break
		}
		result := make(map[string]any, len(questions))
		for _, q := range questions {
			result[q.ID] = map[string][]string{"answers": append([]string{}, answers[q.ID]...)}
		}
		reply["result"] = map[string]any{"answers": result}
	case "mcpServer/elicitation/request":
		var request struct {
			ServerName string `json:"serverName"`
			Message    string `json:"message"`
			Meta       struct {
				Kind  string          `json:"codex_approval_kind"`
				Tool  string          `json:"tool_name"`
				Input json.RawMessage `json:"tool_params"`
			} `json:"_meta"`
		}
		if err := json.Unmarshal(message.Params, &request); err != nil {
			return nil, fmt.Errorf("decode Codex elicitation request: %w", err)
		}
		if request.Meta.Kind == "mcp_tool_call" {
			tool := strings.Trim(request.ServerName+"/"+request.Meta.Tool, "/")
			result := map[string]any{"action": "decline", "content": nil, "_meta": nil}
			if c.options.approve(toolPermission(tool, request.Meta.Input)) {
				result["action"], result["content"] = "accept", map[string]any{}
			}
			reply["result"] = result
			break
		}
		c.options.host().Notify(c.options.redact(fmt.Sprintf("Codex MCP server %s requested input that Relay cannot collect: %s", request.ServerName, request.Message)))
		reply["result"] = map[string]any{"action": "cancel", "content": nil, "_meta": nil}
	default:
		reply["error"] = codexRPCError{Code: -32601, Message: "Unsupported Codex server request"}
	}
	return reply, nil
}

func (c *Codex) permission(message codexMessage) (Permission, error) {
	var request struct {
		codexItem
		ItemID     string `json:"itemId"`
		Kind       string `json:"kind"`
		ApprovalID string `json:"approvalId"`
		Directory  string `json:"cwd"`
		Reason     string `json:"reason"`
		GrantRoot  string `json:"grantRoot"`
		Network    *struct {
			Host string `json:"host"`
		} `json:"networkApprovalContext"`
	}
	if err := json.Unmarshal(message.Params, &request); err != nil {
		return Permission{}, fmt.Errorf("decode Codex approval request: %w", err)
	}
	var p Permission
	switch paths := c.edits[request.ItemID]; {
	case message.Method == "item/fileChange/requestApproval" && len(paths) != 0:
		p = editPermission(paths)
		if request.GrantRoot != "" {
			p.Detail += "\nAlso allows later writes under " + request.GrantRoot
			p.Paths = nil
		}
	case request.Network != nil:
		p = Permission{Action: "access the network", Detail: strings.TrimSpace(request.Network.Host + "\n" + request.Command)}
	case request.Command != "" && (request.Kind == "" || request.Kind == "command"):
		p = commandPermission(request.Command, "Codex", grantDir(c.options.GrantRoot, request.Directory))
		if inner := request.command(); strings.Contains(request.Command, inner) {
			p.Detail = inner
		}
		if request.ApprovalID != "" {
			p.Grant = ""
		}
	default:
		p = toolPermission(message.Method, message.Params)
	}
	p.Detail = withReason(p.Detail, request.Reason)
	return p, nil
}

func withReason(detail, reason string) string {
	if reason == "" {
		return detail
	}
	return detail + "\nReason: " + reason
}
