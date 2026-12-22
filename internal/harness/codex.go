package harness

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

var ErrCodexQuota = errors.New("Codex quota exhausted")

type Codex struct {
	cmd      *exec.Cmd
	cancel   context.CancelFunc
	close    sync.Once
	input    *json.Encoder
	output   *json.Decoder
	options  Options
	threadID string
	model    string
	nextID   int
	early    []codexMessage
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

type codexDiagnostics struct {
	sqliteFailed bool
}

func (d *codexDiagnostics) Write(line []byte) (int, error) {
	if bytes.Contains(line, []byte("failed to initialize sqlite state runtime")) {
		d.sqliteFailed = true
	}
	return len(line), nil
}

type codexTurn struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  *struct {
		Message string          `json:"message"`
		Info    json.RawMessage `json:"codexErrorInfo"`
	} `json:"error"`
}

func StartCodex(ctx context.Context, executable, endpoint, secret, model string, approve func(string) bool) (*Codex, error) {
	return OpenCodex(ctx, Options{Executable: executable, Endpoint: endpoint, Secret: secret, Approve: approve}, model, "")
}

func OpenCodex(ctx context.Context, options Options, model, resume string) (*Codex, error) {
	return openCodex(ctx, exec.CommandContext, options, model, resume)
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
	processCtx, cancel := context.WithCancel(ctx)
	cmd := command(processCtx, "codex", "app-server", "--stdio")
	var diagnostics codexDiagnostics
	cmd.Stderr = &diagnostics
	cmd.WaitDelay = 5 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start Codex: %w", err)
	}
	context.AfterFunc(processCtx, func() {
		_ = stdin.Close()
		_ = stdout.Close()
	})

	c := &Codex{cmd: cmd, cancel: cancel, input: json.NewEncoder(stdin), output: json.NewDecoder(stdout), options: options}
	if err := c.initialize(ctx); err != nil {
		c.Close()
		if diagnostics.sqliteFailed {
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
	if err := c.send(map[string]any{"method": "initialized"}); err != nil {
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
		return errors.New("Codex requires an active ChatGPT sign-in")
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
		server := "mcp_servers.relay_" + strings.ToLower(rand.Text())
		params["config"] = map[string]any{server: map[string]any{
			"command":  executable,
			"args":     []string{"mcp"},
			"env":      map[string]string{"RELAY_ENDPOINT": endpoint, "RELAY_SECRET": c.options.Secret},
			"required": true,
		}}
	}
	if model != "" {
		params["model"] = model
	}
	var thread struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model string `json:"model"`
	}
	if err := c.call(ctx, method, params, &thread); err != nil {
		return err
	}
	if resume != "" && thread.Thread.ID != resume {
		return fmt.Errorf("%w: Codex did not return the requested thread ID", ErrSessionNotFound)
	}
	if thread.Thread.ID == "" {
		return errors.New("Codex did not return a thread ID")
	}
	if model != "" && thread.Model != "" && thread.Model != model {
		return fmt.Errorf("Codex selected %q for requested model %q", thread.Model, model)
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

func (c *Codex) Close() {
	c.close.Do(func() {
		c.cancel()
		_ = c.cmd.Wait()
	})
}

func CodexModels(ctx context.Context) ([]string, error) {
	return codexModels(ctx, exec.CommandContext)
}

func codexModels(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd) ([]string, error) {
	c, err := startCodex(ctx, command, Options{})
	if err != nil {
		return nil, err
	}
	defer c.Close()

	params := map[string]any{"includeHidden": false}
	seen := make(map[string]bool)
	cursors := make(map[string]bool)
	var models []string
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
			return nil, err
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
				models = append(models, model)
				seen[model] = true
			}
		}
		if page.NextCursor == "" {
			return models, nil
		}
		if cursors[page.NextCursor] {
			return nil, errors.New("Codex repeated a model list cursor")
		}
		cursors[page.NextCursor] = true
		params["cursor"] = page.NextCursor
	}
}

func (c *Codex) Turn(ctx context.Context, input string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	stop := context.AfterFunc(ctx, c.cancel)
	defer stop()
	var started struct {
		Turn codexTurn `json:"turn"`
	}
	params := map[string]any{
		"threadId": c.threadID,
		"input":    []map[string]string{{"type": "text", "text": input}},
	}
	if err := c.call(ctx, "turn/start", params, &started); err != nil {
		return "", err
	}
	if started.Turn.ID == "" {
		return "", errors.New("Codex did not return a turn ID")
	}
	var answer []string
	for {
		var message codexMessage
		if len(c.early) != 0 {
			message, c.early = c.early[0], c.early[1:]
		} else {
			m, err := c.receive(ctx)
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
					return text, fmt.Errorf("%w: %s", ErrCodexQuota, c.redact(event.Turn.Error.Message))
				}
				return text, fmt.Errorf("Codex turn %s: %s", event.Turn.Status, c.redact(event.Turn.Error.Message))
			}
			return text, fmt.Errorf("Codex turn %s", event.Turn.Status)
		}
	}
}

func (m codexMessage) turnEvent() bool {
	return m.Method == "item/completed" || m.Method == "model/rerouted" || m.Method == "turn/completed"
}

func (c *Codex) call(ctx context.Context, method string, params, result any) error {
	c.nextID++
	id := strconv.Itoa(c.nextID)
	if err := c.send(map[string]any{"id": c.nextID, "method": method, "params": params}); err != nil {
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
			err := fmt.Errorf("Codex %s (%d): %s", method, message.Error.Code, c.redact(message.Error.Message))
			if message.Error.Code == -32600 && strings.Contains(message.Error.Message, "no rollout found") {
				return fmt.Errorf("%w: %w", ErrSessionNotFound, err)
			}
			return err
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
		var message codexMessage
		if err := c.output.Decode(&message); err != nil {
			if ctx.Err() != nil {
				return message, ctx.Err()
			}
			if errors.Is(err, io.EOF) {
				return message, errors.New("Codex process closed its output")
			}
			return message, fmt.Errorf("read Codex output: %w", err)
		}
		if len(message.ID) == 0 || message.Method == "" {
			return message, nil
		}
		if err := c.answerRequest(message); err != nil {
			return message, err
		}
	}
}

func (c *Codex) answerRequest(message codexMessage) error {
	reply := map[string]any{"id": message.ID}
	switch message.Method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		decision := "decline"
		if c.options.Approve != nil && c.options.Approve(c.redact(message.Method+" "+string(message.Params))) {
			decision = "accept"
		}
		reply["result"] = map[string]string{"decision": decision}
	case "item/permissions/requestApproval":
		var request struct {
			Permissions json.RawMessage `json:"permissions"`
		}
		if err := json.Unmarshal(message.Params, &request); err != nil {
			return fmt.Errorf("decode Codex permissions request: %w", err)
		}
		granted := json.RawMessage(`{}`)
		if len(request.Permissions) > 0 && c.options.Approve != nil && c.options.Approve(c.redact(message.Method+" "+string(message.Params))) {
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
			return fmt.Errorf("decode Codex user input request: %w", err)
		}
		questions := make([]Question, len(request.Questions))
		for i, q := range request.Questions {
			questions[i] = Question{ID: q.ID, Header: c.redact(q.Header), Text: c.redact(q.Question), Choices: q.Options, Other: q.IsOther, Secret: q.IsSecret}
		}
		var answers map[string][]string
		ok := false
		if len(questions) > 0 && c.options.Ask != nil {
			answers, ok = c.options.Ask(questions)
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
		}
		if err := json.Unmarshal(message.Params, &request); err != nil {
			return fmt.Errorf("decode Codex elicitation request: %w", err)
		}
		if c.options.Notify != nil {
			c.options.Notify(c.redact(fmt.Sprintf("Codex MCP server %s requested input that Relay cannot collect: %s", request.ServerName, request.Message)))
		}
		reply["result"] = map[string]any{"action": "cancel", "content": nil, "_meta": nil}
	default:
		reply["error"] = codexRPCError{Code: -32601, Message: "Unsupported Codex server request"}
	}
	return c.send(reply)
}

func (c *Codex) send(message map[string]any) error {
	if err := c.input.Encode(message); err != nil {
		return fmt.Errorf("write Codex request: %w", err)
	}
	return nil
}

func (c *Codex) redact(message string) string {
	if c.options.Secret == "" {
		return message
	}
	return strings.ReplaceAll(message, c.options.Secret, "[redacted]")
}
