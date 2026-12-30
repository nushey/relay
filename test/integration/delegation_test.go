package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nushey/relay/internal/app"
	"github.com/nushey/relay/internal/bridge"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/testkit"
	"github.com/nushey/relay/internal/tui"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "mcp" {
		check(bridge.Serve(context.Background()) == nil, "serve Relay MCP")
		return
	}
	switch strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") {
	case "codex":
		simulateCodex()
	case "claude":
		simulateClaude()
	default:
		os.Exit(m.Run())
	}
}

func TestDelegationAcrossProcesses(t *testing.T) {
	installSimulatedCLIs(t)
	ctx := t.Context()
	discovery := registry.DiscoverAll(ctx)
	if want := map[string][]string{"codex": {"requested-model"}, "claude": {"detected-provider-model"}}; !reflect.DeepEqual(discovery.Models, want) {
		t.Fatalf("models = %v, unavailable = %v", discovery.Models, discovery.Unavailable)
	}
	c := session.New(discovery.Models)
	codex, err := registry.Open(ctx, harness.Options{Executable: "relay", Endpoint: "bridge-endpoint", Secret: "bridge-secret"}, "codex", "requested-model", "")
	if err != nil {
		t.Fatal(err)
	}
	defer codex.Close()
	var id, handoff string
	turnEnded := false
	turn := func(ctx context.Context, input string) (string, error) {
		if id == "" {
			job, err := c.Delegate(session.Request{Model: discovery.Models["claude"][0], Task: "Change the file"})
			if err != nil {
				return "", err
			}
			id = job.ID
			answer, err := codex.Turn(ctx, input)
			turnEnded = true
			return answer, err
		}
		job, err := c.Lookup(id)
		if err != nil || !strings.Contains(input, id) || job.Result != "finished" || job.Observed != "observed-provider-model" {
			return "", fmt.Errorf("handoff = %q, job = %+v, err = %w", input, job, err)
		}
		handoff = input
		return codex.Turn(ctx, input)
	}
	run := func(ctx context.Context, job session.Job, task string) (string, string, error) {
		if !turnEnded || codex.Model() != "reported-model" {
			return "", "", errors.New("worker started before Codex finished")
		}
		return runClaude(ctx, job, task)
	}
	c.Hooks = runHooks(run)
	c.Hooks = runHooks(run)
	answer, err := c.Chat(ctx, "delegate", turn, func(session.Job) {})
	if err != nil || handoff == "" || answer != "answer to "+handoff {
		t.Fatalf("answer = %q, handoff = %q, err = %v", answer, handoff, err)
	}
}

func TestDelegationEffortAcrossProcesses(t *testing.T) {
	installSimulatedCLIs(t)
	ctx := t.Context()
	discovery := registry.DiscoverAll(ctx)
	specs := map[string][]session.ModelSpec{}
	for name, models := range discovery.Specs {
		for _, model := range models {
			specs[name] = append(specs[name], session.ModelSpec{ID: model.ID, Aliases: model.Aliases, Effort: session.EffortSpec(model.Effort)})
		}
	}
	c := session.New(discovery.Models)
	c.Aliases = discovery.Aliases
	c.SetModelSpecs(specs)
	for name, want := range map[string]struct {
		model string
		spec  session.EffortSpec
	}{
		"codex":  {"requested-model", session.EffortSpec{Levels: []string{"low", "high", "ultra"}, Default: "low"}},
		"claude": {"detected-provider-model", session.EffortSpec{Levels: []string{"low", "high", "max"}}},
	} {
		if got := c.Efforts(name, want.model); !reflect.DeepEqual(got, want.spec) {
			t.Fatalf("%s effort = %+v, unavailable = %v", name, got, discovery.Unavailable)
		}
	}
	codex, err := registry.Open(ctx, harness.Options{Effort: "high"}, "codex", "requested-model", "")
	if err != nil {
		t.Fatal(err)
	}
	defer codex.Close()
	if codex.Effort() != "high" {
		t.Fatalf("codex effort = %q", codex.Effort())
	}
	var id string
	turn := func(ctx context.Context, input string) (string, error) {
		if id == "" {
			request := session.Request{Model: "detected-alias", Task: "Change the file", Effort: "ultra"}
			want := `unsupported effort "ultra" for claude/detected-alias; supported: low, high, max`
			if _, err := c.Delegate(request); err == nil || err.Error() != want {
				return "", fmt.Errorf("rejection = %w", err)
			}
			request.Model, request.Effort = "detected-provider-model", "high"
			job, err := c.Delegate(request)
			if err != nil {
				return "", err
			}
			id = job.ID
		}
		return codex.Turn(ctx, input)
	}
	c.Hooks = runHooks(runClaude)
	if _, err := c.Chat(ctx, "delegate", turn, func(session.Job) {}); err != nil {
		t.Fatal(err)
	}
	job, err := c.Lookup(id)
	if err != nil || job.Effort != "high" || job.Result != "finished --effort=high" {
		t.Fatalf("job = %+v, err = %v", job, err)
	}
}

const (
	interruptedRequest = "build the parser"
	interruptedPath    = "internal/parser/interrupted_7f3a9c.go"
)

func TestInterruptedTurnHandoffAcrossProcesses(t *testing.T) {
	installSimulatedCLIs(t)
	testkit.IsolateConfig(t)
	t.Chdir(t.TempDir())
	ctx := t.Context()
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	var replies []string
	run := func(args []string, inputs ...string) {
		t.Helper()
		ask := func(prompt tui.Prompt) string {
			if prompt.Kind == tui.Select && len(prompt.Options) > 0 {
				return prompt.Options[0].Value
			}
			if len(inputs) == 0 {
				return "/exit"
			}
			input := inputs[0]
			inputs = inputs[1:]
			return input
		}
		ui := tui.UI{Emit: func(e tui.Entry) {
			if e.Role == tui.RoleOrchestrator {
				replies = append(replies, e.Text)
			}
		}}
		if err := app.Run(ctx, args, ask, ui); err != nil {
			t.Fatal(err)
		}
	}

	run([]string{"codex/requested-model"}, interruptedRequest)
	listed := onlySession(t)
	if listed.Principal == nil {
		t.Fatalf("session = %+v, want it paused", listed)
	}
	pause := listed.Principal
	wantAttempts := []session.Attempt{{Harness: "codex", Model: "requested-model", Activity: []session.Activity{
		{Action: "edit", Done: true, Paths: []string{interruptedPath}},
		{Action: "command"},
		{Action: "web"},
	}}}
	if !reflect.DeepEqual(pause.Attempts, wantAttempts) {
		t.Fatalf("saved attempts = %+v, want %+v", pause.Attempts, wantAttempts)
	}
	if !strings.HasSuffix(pause.Input, "\n\n"+interruptedRequest) {
		t.Fatalf("saved pending input = %q", pause.Input)
	}
	saved := readSavedSession(t, listed.ID)

	run([]string{"resume"}, "/model claude/detected-provider-model")
	if len(replies) != 1 {
		t.Fatalf("replies = %q, want the replacement's echo of its input", replies)
	}
	received := replies[0]

	for _, line := range []string{
		"- Finished edit " + interruptedPath + "\n",
		"- Started command (outcome unknown)",
		"- Started web (outcome unknown)",
	} {
		if !strings.Contains(received, line) {
			t.Errorf("replacement input lacks %q:\n%s", line, received)
		}
	}
	if count := strings.Count(received, interruptedRequest); count != 1 || !strings.HasSuffix(received, "\n\n"+pause.Input) {
		t.Errorf("pending request appears %d times, want once at the end:\n%s", count, received)
	}
	encodedRoot, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	excluded := []string{"raw-command-argument", "raw-search-query", "Command: ", "Edit: ", "Web search: "}
	for label, check := range map[string]struct{ text, root string }{
		"saved session":     {saved, strings.Trim(string(encodedRoot), `"`)},
		"replacement input": {received, root},
	} {
		for _, secret := range append(excluded, check.root) {
			if strings.Contains(check.text, secret) {
				t.Errorf("%s contains %q:\n%s", label, secret, check.text)
			}
		}
	}
}

const (
	simulatedRouting   = "RELAY_SIM_ROUTING"
	simulatedExhausted = "RELAY_SIM_EXHAUSTED"
	routingProbe       = "probe the routes"
)

type routingCall struct {
	Text   string
	Failed bool
}

type routingReport struct {
	Catalog                                           session.Catalog
	Role, Override, ExhaustedRoute, ExhaustedExplicit routingCall
}

func TestDelegationRoutingAcrossProcesses(t *testing.T) {
	r := newRecovery(t)
	configured := r.run([]string{codexTarget}, "",
		"/route code-review "+claudeTarget+" high",
		"/route research "+codexTarget+" high")
	if len(configured.turns) != 0 {
		t.Fatalf("turns = %+v, want /route to leave the conversation alone\n%s", configured.turns, configured.output)
	}

	reset := time.Now().Add(time.Hour).Truncate(time.Second).UTC()
	path := filepath.Join(t.TempDir(), "routing.json")
	t.Setenv(simulatedExhausted, strconv.FormatInt(reset.Unix(), 10))
	t.Setenv(simulatedRouting, path)
	warmed := make(chan struct{})
	warn := sync.OnceFunc(func() { close(warmed) })
	var mu sync.Mutex
	var output strings.Builder
	sent := false
	ask := func(prompt tui.Prompt) string {
		if prompt.Kind != tui.Chat {
			t.Errorf("unexpected prompt: %q", prompt.Text)
			return ""
		}
		if sent {
			return "/exit"
		}
		sent = true
		select {
		case <-warmed:
		case <-time.After(15 * time.Second):
			mu.Lock()
			defer mu.Unlock()
			t.Fatalf("no codex quota warning from startup warming\n%s", output.String())
		}
		return routingProbe
	}
	ui := tui.UI{Emit: func(e tui.Entry) {
		mu.Lock()
		defer mu.Unlock()
		output.WriteString(e.Text + "\n")
		if strings.HasPrefix(e.Text, "Warning: codex") && strings.Contains(e.Text, "0% left") {
			warn()
		}
	}}
	if err := app.Run(t.Context(), []string{codexTarget}, ask, ui); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read routing report: %v\n%s", err, output.String())
	}
	var report routingReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	catalog := report.Catalog
	if want := map[string][]string{"codex": {"requested-model"}, "claude": {"detected-provider-model"}}; !reflect.DeepEqual(catalog.Models, want) {
		t.Errorf("models = %v", catalog.Models)
	}
	if got := catalog.Efforts["claude"]["detected-provider-model"].Levels; !slices.Equal(got, []string{"low", "high", "max"}) {
		t.Errorf("efforts = %+v", catalog.Efforts)
	}
	if catalog.Active.Harness+"/"+catalog.Active.Model != codexTarget {
		t.Errorf("active = %+v", catalog.Active)
	}
	if quota := catalog.Quota["codex"]; !quota.Exhausted || !quota.ResetsAt.Equal(reset) || !reflect.DeepEqual(quota.Remaining, map[string]int{"5h": 0}) {
		t.Errorf("quota = %+v", catalog.Quota)
	}
	wantRoutes := map[session.RouteRole]session.RouteStatus{
		session.RouteCodeReview: {Route: session.Route{Model: claudeTarget, Effort: "high"}, Available: true},
		session.RouteResearch:   {Route: session.Route{Model: codexTarget, Effort: "high"}, Available: true, Exhausted: true},
	}
	if !reflect.DeepEqual(catalog.Routes, wantRoutes) {
		t.Errorf("routes = %+v, want %+v", catalog.Routes, wantRoutes)
	}
	for label, call := range map[string]routingCall{"role": report.Role, "override": report.Override} {
		if call.Failed {
			t.Errorf("%s delegation rejected: %s", label, call.Text)
		}
	}
	for label, call := range map[string]routingCall{"exhausted route": report.ExhaustedRoute, "exhausted explicit": report.ExhaustedExplicit} {
		for _, want := range []string{"quota exhausted for " + codexTarget, "resets " + reset.Format(time.RFC3339), "other available alternatives (quota unverified): " + claudeTarget} {
			if !call.Failed || !strings.Contains(call.Text, want) {
				t.Errorf("%s = %+v, want rejection containing %q", label, call, want)
			}
		}
	}

	jobs := jobsByTask(r.saved())
	role, override := jobs[workerPrefix+"role"], jobs[workerPrefix+"override"]
	if len(jobs) != 2 {
		t.Fatalf("jobs = %+v, want only the accepted delegations\n%s", jobs, output.String())
	}
	if role.Harness+"/"+role.Model != claudeTarget || role.Effort != "high" || role.Result != "simulated report --effort=high" {
		t.Errorf("role job = %+v", role)
	}
	if override.Harness+"/"+override.Model != claudeTarget || override.Effort != "" || override.Result != "simulated report" {
		t.Errorf("override job = %+v", override)
	}
	logged, err := os.ReadFile(r.log)
	if err != nil {
		t.Fatal(err)
	}
	launched := map[string]int{}
	for decoder := json.NewDecoder(bytes.NewReader(logged)); decoder.More(); {
		var turn simulatedTurn
		if err := decoder.Decode(&turn); err != nil {
			t.Fatal(err)
		}
		launched[turn.CLI]++
	}
	if want := map[string]int{"codex": 2, "claude": 2}; !reflect.DeepEqual(launched, want) {
		t.Errorf("turns by CLI = %v, want %v", launched, want)
	}
}

func probeRoutes(server mcpServer, path string) {
	ctx := context.Background()
	command := exec.Command(server.Command, server.Args...)
	command.Env = os.Environ()
	for key, value := range server.Env {
		command.Env = append(command.Env, key+"="+value)
	}
	command.Stderr = os.Stderr
	client, err := mcp.NewClient(&mcp.Implementation{Name: "simulated-codex", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: command}, nil)
	check(err == nil, "connect to Relay MCP: %v", err)
	defer client.Close()

	call := func(tool string, arguments map[string]any) routingCall {
		result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: arguments})
		check(err == nil && len(result.Content) == 1, "%s: %v: %+v", tool, err, result)
		text, ok := result.Content[0].(*mcp.TextContent)
		check(ok, "unexpected %s content: %+v", tool, result.Content[0])
		return routingCall{text.Text, result.IsError}
	}
	delegate := func(name string, target map[string]any) routingCall {
		target["task"], target["access"] = workerPrefix+name, "read"
		return call("delegate", target)
	}
	var report routingReport
	listed := call("list_models", map[string]any{})
	err = json.Unmarshal([]byte(listed.Text), &report.Catalog)
	check(!listed.Failed && err == nil, "decode catalog: %v: %s", err, listed.Text)
	report.Role = delegate("role", map[string]any{"role": "code-review"})
	report.Override = delegate("override", map[string]any{"role": "research", "harness": "claude", "model": "detected-provider-model"})
	report.ExhaustedRoute = delegate("exhausted-route", map[string]any{"role": "research"})
	report.ExhaustedExplicit = delegate("exhausted-explicit", map[string]any{"harness": "codex", "model": "requested-model"})
	data, err := json.Marshal(report)
	check(err == nil, "encode routing report: %v", err)
	err = os.WriteFile(path, data, 0o600)
	check(err == nil, "write routing report: %v", err)
}

type mcpServer struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
}

const (
	simulatedLog   = "RELAY_SIM_LOG"
	simulatedQuota = "RELAY_SIM_QUOTA"

	delegatePrefix = "delegate: "
	workerPrefix   = "survey-"
	reportHeader   = "Relay delegation batch finished:"
	codeModeCue    = "Relay work mode: Code."
	handoffHeader  = "Relay handoff from a previous thread:"

	codexTarget    = "codex/requested-model"
	claudeTarget   = "claude/detected-provider-model"
	pendingRequest = "rename the lexer"
)

type simulatedTurn struct {
	CLI, Model, Input string
}

type recovery struct {
	t   *testing.T
	log string
}

type recoveryRun struct {
	turns  []simulatedTurn
	output string
	menus  [][]string
}

func newRecovery(t *testing.T) recovery {
	installSimulatedCLIs(t)
	testkit.IsolateConfig(t)
	t.Chdir(t.TempDir())
	log := filepath.Join(t.TempDir(), "turns.jsonl")
	t.Setenv(simulatedLog, log)
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	return recovery{t, log}
}

func (r recovery) run(args []string, quota string, steps ...string) recoveryRun {
	t := r.t
	t.Helper()
	t.Setenv(simulatedQuota, quota)
	if err := os.WriteFile(r.log, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var result recoveryRun
	var mu sync.Mutex
	ask := func(prompt tui.Prompt) string {
		if prompt.Kind == tui.Select && prompt.Text == "Resume session" {
			return prompt.Options[0].Value
		}
		var values []string
		for _, option := range prompt.Options {
			values = append(values, option.Value)
		}
		if prompt.Kind == tui.Select {
			result.menus = append(result.menus, values)
		}
		if len(steps) == 0 {
			if prompt.Kind != tui.Chat {
				t.Errorf("unexpected prompt: %q %q", prompt.Text, values)
				return ""
			}
			return "/exit"
		}
		step := steps[0]
		steps = steps[1:]
		number, numbered := strings.CutPrefix(step, "#")
		switch {
		case prompt.Kind == tui.Chat && !numbered:
			return step
		case prompt.Kind == tui.Select && numbered:
			if i, err := strconv.Atoi(number); err == nil && i > 0 && i <= len(values) {
				return values[i-1]
			}
		case prompt.Kind == tui.Select && slices.Contains(values, step):
			return step
		}
		t.Errorf("step %q does not answer %q %q", step, prompt.Text, values)
		return ""
	}
	ui := tui.UI{Emit: func(e tui.Entry) {
		mu.Lock()
		defer mu.Unlock()
		result.output += e.Text + "\n"
	}}
	if err := app.Run(t.Context(), args, ask, ui); err != nil {
		t.Fatal(err)
	}
	if len(steps) != 0 {
		t.Fatalf("unused steps = %q\n%s", steps, result.output)
	}
	data, err := os.ReadFile(r.log)
	if err != nil {
		t.Fatal(err)
	}
	for decoder := json.NewDecoder(bytes.NewReader(data)); decoder.More(); {
		var turn simulatedTurn
		if err := decoder.Decode(&turn); err != nil {
			t.Fatal(err)
		}
		result.turns = append(result.turns, turn)
	}
	return result
}

func (r recovery) saved() session.History {
	t := r.t
	t.Helper()
	var saved session.History
	if err := json.Unmarshal([]byte(readSavedSession(t, onlySession(t).ID)), &saved); err != nil {
		t.Fatal(err)
	}
	return saved
}

func onlySession(t *testing.T) session.History {
	t.Helper()
	store, err := session.OpenStore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	sessions, _, err := store.List()
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %+v, err = %v, want one", sessions, err)
	}
	return sessions[0]
}

func (r recovery) pausedPrincipal() session.Pause {
	t := r.t
	t.Helper()
	first := r.run([]string{codexTarget}, pendingRequest, pendingRequest)
	saved := r.saved()
	if len(first.turns) != 1 || saved.Principal == nil || !strings.HasSuffix(saved.Principal.Input, "\n\n"+pendingRequest) {
		t.Fatalf("turns = %+v, pause = %+v\n%s", first.turns, saved.Principal, first.output)
	}
	return *saved.Principal
}

func jobsByTask(history session.History) map[string]session.Job {
	jobs := map[string]session.Job{}
	for _, job := range history.Jobs {
		jobs[job.Task] = job
	}
	return jobs
}

func pausedIDs(history session.History) []string {
	var ids []string
	for _, pause := range history.PausedJobs {
		ids = append(ids, pause.Job)
	}
	return slices.Sorted(slices.Values(ids))
}

func TestCancelledOrchestratorPauseStaysCancelledAcrossProcesses(t *testing.T) {
	r := newRecovery(t)

	cancelled := r.run([]string{codexTarget}, pendingRequest, pendingRequest, "/recover", "#3")
	if saved := r.saved(); len(cancelled.turns) != 1 || saved.Principal != nil || saved.Paused != nil || len(saved.PausedJobs) != 0 {
		t.Fatalf("turns = %+v, saved = %+v\n%s", cancelled.turns, saved, cancelled.output)
	}

	next := r.run([]string{"resume"}, "", "/recover", "write the docs")
	if len(next.menus) != 0 || !strings.Contains(next.output, "Nothing is paused.") {
		t.Errorf("menus = %q\n%s", next.menus, next.output)
	}
	if len(next.turns) != 1 || next.turns[0].CLI != "codex" || !strings.HasSuffix(next.turns[0].Input, "\n\nwrite the docs") || strings.Contains(next.turns[0].Input, pendingRequest) {
		t.Fatalf("turns = %+v, want only the new message", next.turns)
	}
	if saved := r.saved(); saved.Principal != nil {
		t.Fatalf("saved pause = %+v", saved.Principal)
	}
}

func TestRecoverSwitchDeliversPendingInputOnceAcrossProcesses(t *testing.T) {
	r := newRecovery(t)
	pause := r.pausedPrincipal()

	switched := r.run([]string{"resume"}, "", "/recover", "#1", claudeTarget, "#1", "and the tests")
	if len(switched.turns) != 2 {
		t.Fatalf("turns = %+v, want the pending input and one follow-up\n%s", switched.turns, switched.output)
	}
	replacement, followUp := switched.turns[0], switched.turns[1]
	if replacement.CLI != "claude" || !strings.HasPrefix(replacement.Input, codeModeCue) || !strings.Contains(replacement.Input, "\n\n"+handoffHeader+"\n") || strings.Count(replacement.Input, handoffHeader) != 1 {
		t.Errorf("replacement turn = %+v, want one handoff", replacement)
	}
	if !strings.HasSuffix(replacement.Input, "\n\n"+pause.Input) || strings.Count(replacement.Input, pendingRequest) != 1 {
		t.Errorf("replacement input does not end with the only copy of the pending input:\n%s", replacement.Input)
	}
	if followUp.CLI != "claude" || strings.Contains(followUp.Input, handoffHeader) || strings.Contains(followUp.Input, pendingRequest) {
		t.Errorf("follow-up = %+v, want no handoff or pending input", followUp)
	}
	if saved := r.saved(); saved.Principal != nil || saved.Harness+"/"+saved.Model != claudeTarget {
		t.Fatalf("saved target = %s/%s, pause = %+v", saved.Harness, saved.Model, saved.Principal)
	}
}

func TestPausedBatchReviewRetriesWithoutWorkersAcrossProcesses(t *testing.T) {
	r := newRecovery(t)
	first := r.run([]string{codexTarget}, reportHeader, delegatePrefix+"alpha")
	before := r.saved()
	job := jobsByTask(before)[workerPrefix+"alpha"]
	if before.Principal == nil || !slices.Equal(before.Principal.Batch, []string{job.ID}) || job.State != session.StateCompleted {
		t.Fatalf("pause = %+v, job = %+v\n%s", before.Principal, job, first.output)
	}

	retried := r.run([]string{"resume"}, "", "/recover", "#2")
	for _, want := range []string{"Review the completed batch", job.ID} {
		if !strings.Contains(retried.output, want) {
			t.Errorf("recovery output lacks %q:\n%s", want, retried.output)
		}
	}
	if len(retried.turns) != 1 || retried.turns[0].CLI != "codex" || !strings.HasPrefix(retried.turns[0].Input, codeModeCue) || !strings.HasSuffix(retried.turns[0].Input, "\n\n"+before.Principal.Input) || strings.Count(retried.turns[0].Input, reportHeader) != 1 {
		t.Fatalf("turns = %+v, want only the saved report %q", retried.turns, before.Principal.Input)
	}
	after := r.saved()
	if after.Principal != nil || !reflect.DeepEqual(after.Jobs, before.Jobs) {
		t.Fatalf("pause = %+v, jobs = %+v, want %+v", after.Principal, after.Jobs, before.Jobs)
	}
}

func TestPausedWorkersRecoverIndividuallyAcrossProcesses(t *testing.T) {
	r := newRecovery(t)
	first := r.run([]string{codexTarget}, workerPrefix+"beta,"+workerPrefix+"gamma", delegatePrefix+"alpha,beta,gamma")
	before := r.saved()
	jobs := jobsByTask(before)
	alpha, beta, gamma := jobs[workerPrefix+"alpha"], jobs[workerPrefix+"beta"], jobs[workerPrefix+"gamma"]
	paused := slices.Sorted(slices.Values([]string{beta.ID, gamma.ID}))
	if before.Principal != nil || !slices.Equal(pausedIDs(before), paused) || alpha.State != session.StateCompleted || alpha.Result == "" {
		t.Fatalf("saved = %+v\n%s", before, first.output)
	}

	recovered := r.run([]string{"resume"}, "",
		"/recover", "#5",
		"/recover", "#3", gamma.ID, "#3",
		"/recover", "#2")
	if len(recovered.menus) != 5 {
		t.Fatalf("menus = %q\n%s", recovered.menus, recovered.output)
	}
	if listed := slices.Sorted(slices.Values(recovered.menus[2])); !slices.Equal(listed, paused) {
		t.Errorf("restored choices = %q, want %q", listed, paused)
	}
	if len(recovered.turns) != 2 {
		t.Fatalf("turns = %+v, want one worker and one report\n%s", recovered.turns, recovered.output)
	}
	worker, report := recovered.turns[0], recovered.turns[1]
	if worker.CLI != "claude" || worker.Model != beta.Model || !strings.HasSuffix(worker.Input, "\n\n"+beta.Task) {
		t.Errorf("worker turn = %+v, want %s on %s", worker, beta.Task, beta.Model)
	}
	if report.CLI != "codex" || !strings.Contains(report.Input, reportHeader) {
		t.Errorf("report turn = %+v", report)
	}
	after := r.saved()
	jobs = jobsByTask(after)
	if !reflect.DeepEqual(jobs[alpha.Task], alpha) {
		t.Errorf("completed sibling = %+v, want %+v", jobs[alpha.Task], alpha)
	}
	if jobs[beta.Task].State != session.StateCompleted || jobs[gamma.Task].State != session.StateCancelled {
		t.Errorf("beta = %+v, gamma = %+v", jobs[beta.Task], jobs[gamma.Task])
	}
	if len(after.PausedJobs) != 0 || after.Principal != nil || after.Harness != before.Harness || after.Model != before.Model {
		t.Fatalf("saved = %+v", after)
	}
}

func TestStayPausedDeliversNothingAcrossProcesses(t *testing.T) {
	r := newRecovery(t)
	pause := r.pausedPrincipal()

	stayed := r.run([]string{"resume"}, "", "/recover", "#4")
	if len(stayed.menus) != 1 || len(stayed.turns) != 0 {
		t.Fatalf("menus = %q, turns = %+v\n%s", stayed.menus, stayed.turns, stayed.output)
	}
	if saved := r.saved(); saved.Principal == nil || !reflect.DeepEqual(*saved.Principal, pause) {
		t.Fatalf("saved pause = %+v, want %+v", saved.Principal, pause)
	}
}

func readSavedSession(t *testing.T, id string) string {
	t.Helper()
	config, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	matches, err := filepath.Glob(filepath.Join(config, "relay", "projects", "*", id+".json"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("saved session files = %q, err = %v", matches, err)
	}
	data, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func runClaude(ctx context.Context, job session.Job, task string) (string, string, error) {
	options := harness.Options{Effort: job.Effort, Host: harnesstest.Host{OnApprove: func(harness.Permission) bool { return true }}}
	agent, err := registry.Open(ctx, options, "claude", job.Model, "")
	if err != nil {
		return "", "", err
	}
	defer agent.Close()
	text, err := agent.Turn(ctx, task)
	return text, agent.Model(), err
}

func installSimulatedCLIs(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN",
		"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
	} {
		t.Setenv(key, "")
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for _, name := range []string{"codex", "claude"} {
		path := filepath.Join(dir, name)
		if runtime.GOOS == "windows" {
			path += ".exe"
		}
		if err := os.WriteFile(path, binary, 0o755); err != nil {
			t.Fatal(err)
		}
		if found, err := exec.LookPath(name); err != nil || filepath.Dir(found) != dir {
			t.Fatalf("%s resolves to %q instead of the simulated CLI: %v", name, found, err)
		}
	}
}

func check(ok bool, format string, args ...any) {
	if !ok {
		fmt.Fprintf(os.Stderr, format+"\n", args...)
		os.Exit(2)
	}
}

func simulateCodex() {
	check(reflect.DeepEqual(os.Args[1:], []string{"app-server", "--stdio"}), "unexpected Codex arguments: %q", os.Args[1:])
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	write := func(message map[string]any) {
		err := out.Encode(message)
		check(err == nil, "write Codex message: %v", err)
	}
	var model string
	var relay mcpServer
	for turns := 0; ; {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Model    string                     `json:"model"`
				Approval string                     `json:"approvalPolicy"`
				Config   map[string]json.RawMessage `json:"config"`
				ThreadID string                     `json:"threadId"`
				Input    []struct {
					Text string `json:"text"`
				} `json:"input"`
			} `json:"params"`
		}
		if in.Decode(&request) != nil {
			return
		}
		reply := func(result any) { write(map[string]any{"id": request.ID, "result": result}) }
		switch request.Method {
		case "initialize":
			reply(map[string]any{})
		case "initialized":
		case "account/read":
			reply(map[string]any{"account": map[string]string{"type": "chatgpt"}})
		case "model/list":
			reply(map[string]any{"data": []map[string]any{{
				"model":                     "requested-model",
				"supportedReasoningEfforts": []map[string]string{{"reasoningEffort": "low"}, {"reasoningEffort": "high"}, {"reasoningEffort": "ultra"}},
				"defaultReasoningEffort":    "low",
			}}})
		case "skills/list":
			reply(map[string]any{})
		case "account/rateLimits/read":
			limits := map[string]any{}
			if reset := os.Getenv(simulatedExhausted); reset != "" {
				at, err := strconv.ParseInt(reset, 10, 64)
				check(err == nil, "quota reset: %v", err)
				limits["rateLimits"] = map[string]any{"primary": map[string]any{"usedPercent": 100, "windowDurationMins": 300, "resetsAt": at}}
			}
			reply(limits)
		case "thread/start", "thread/resume":
			check(request.Params.Model == "requested-model" && len(request.Params.Config) == 1, "unexpected thread: %+v", request.Params)
			var effort string
			if raw, ok := request.Params.Config["model_reasoning_effort"]; ok {
				err := json.Unmarshal(raw, &effort)
				check(err == nil && effort == "high", "unexpected Codex effort: %s", raw)
			}
			model = request.Params.Model
			for key, raw := range request.Params.Config {
				if strings.HasPrefix(key, "mcp_servers.") {
					err := json.Unmarshal(raw, &relay)
					check(err == nil, "decode MCP server: %v", err)
				}
			}
			thread := map[string]any{"thread": map[string]string{"id": "thread-1"}, "model": "requested-model", "reasoningEffort": effort}
			if request.Params.Approval != "" {
				check(request.Params.Approval == "untrusted", "unexpected approval policy: %q", request.Params.Approval)
				thread["approvalPolicy"], thread["approvalsReviewer"] = "untrusted", "user"
				thread["sandbox"] = map[string]string{"type": "dangerFullAccess"}
			}
			reply(thread)
		case "turn/start":
			check(request.Params.ThreadID == "thread-1" && len(request.Params.Input) == 1, "unexpected turn: %+v", request.Params)
			turns++
			turnID := fmt.Sprintf("turn-%d", turns)
			notify := func(method string, params map[string]any) {
				params["threadId"], params["turnId"] = "thread-1", turnID
				write(map[string]any{"method": method, "params": params})
			}
			reply(map[string]any{"turn": map[string]string{"id": turnID, "status": "inProgress"}})
			input := request.Params.Input[0].Text
			quota := record("codex", model, input)
			fail := func() {
				notify("turn/completed", map[string]any{"turn": map[string]any{"id": turnID, "status": "failed",
					"error": map[string]string{"message": "limit reached", "codexErrorInfo": "usageLimitExceeded"}}})
			}
			if quota {
				fail()
				continue
			}
			if strings.HasSuffix(request.Params.Input[0].Text, interruptedRequest) {
				dir, err := os.Getwd()
				check(err == nil, "Codex working directory: %v", err)
				for _, item := range []map[string]any{
					{"id": "edit-1", "type": "fileChange", "changes": []map[string]string{{"path": filepath.Join(dir, interruptedPath)}}},
					{"id": "command-1", "type": "commandExecution", "command": "printf raw-command-argument"},
					{"id": "search-1", "type": "webSearch", "query": "raw-search-query"},
				} {
					notify("item/started", map[string]any{"item": item})
				}
				notify("item/completed", map[string]any{"item": map[string]any{"id": "edit-1", "type": "fileChange"}})
				fail()
				continue
			}
			if path := os.Getenv(simulatedRouting); path != "" && strings.HasSuffix(input, routingProbe) {
				probeRoutes(relay, path)
			}
			if names, ok := strings.CutPrefix(input[strings.LastIndex(input, "\n")+1:], delegatePrefix); ok {
				for name := range strings.SplitSeq(names, ",") {
					delegate(relay.Env, workerPrefix+name)
				}
			}
			notify("model/rerouted", map[string]any{"toModel": "reported-model"})
			notify("item/completed", map[string]any{"item": map[string]string{"type": "agentMessage", "text": "answer to " + request.Params.Input[0].Text}})
			notify("turn/completed", map[string]any{"turn": map[string]string{"id": turnID, "status": "completed"}})
		default:
			check(false, "unexpected Codex method: %s", request.Method)
		}
	}
}

func simulateClaude() {
	args := os.Args[1:]
	if reflect.DeepEqual(args, []string{"auth", "status"}) {
		fmt.Println(`{"loggedIn":true,"authMethod":"claude.ai"}`)
		return
	}
	in := json.NewDecoder(os.Stdin)
	var request struct {
		Type    string `json:"type"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	err := in.Decode(&request)
	check(err == nil, "read Claude request: %v", err)
	if request.Type == "control_request" {
		check(slices.Contains(args, "--no-session-persistence"), "unexpected discovery arguments: %q", args)
		fmt.Println(`{"type":"control_response","response":{"subtype":"success","request_id":"relay-init","response":{"models":[{"value":"detected-alias","resolvedModel":"detected-provider-model","supportsEffort":true,"supportedEffortLevels":["low","high","max"]},{"value":"detected-provider-model"}]}}}`)
	} else if strings.Contains(request.Message.Content, interruptedRequest) {
		result, err := json.Marshal(request.Message.Content)
		check(err == nil, "encode Claude result: %v", err)
		fmt.Printf(`{"type":"result","subtype":"success","result":%s}`+"\n", result)
	} else if principal := slices.Contains(args, "--mcp-config"); principal || strings.Contains(request.Message.Content, workerPrefix) {
		var model string
		for _, arg := range args {
			if value, ok := strings.CutPrefix(arg, "--model="); ok {
				model = value
			}
		}
		quota := record("claude", model, request.Message.Content)
		if report := os.Getenv(simulatedHistory); principal && report != "" {
			readHistory(args, report)
		}
		if quota {
			fmt.Println(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected"}}`)
			fmt.Println(`{"type":"result","subtype":"error_during_execution","is_error":true}`)
		} else {
			fmt.Printf(`{"type":"result","subtype":"success","result":%q}`+"\n", withEffort("simulated report", args))
		}
		return
	} else {
		check(request.Type == "user" && strings.Contains(request.Message.Content, "Change the file"), "unexpected Claude request: %+v", request)
		check(slices.Contains(args, "--model=detected-provider-model") && !slices.Contains(args, "--mcp-config"), "unexpected worker arguments: %q", args)
		fmt.Println(`{"type":"control_request","request_id":"edit-1","request":{"subtype":"can_use_tool","tool_name":"Edit","input":{"file_path":"file.txt"}}}`)
		var reply struct {
			Response struct {
				ID       string `json:"request_id"`
				Response struct {
					Behavior string `json:"behavior"`
				} `json:"response"`
			} `json:"response"`
		}
		err := in.Decode(&reply)
		check(err == nil && reply.Response.ID == "edit-1" && reply.Response.Response.Behavior == "allow", "unexpected approval: %+v, %v", reply, err)
		fmt.Println(`{"type":"system","subtype":"init","model":"configured-only"}`)
		fmt.Println(`{"type":"assistant","message":{"model":"observed-provider-model"}}`)
		fmt.Printf(`{"type":"result","subtype":"success","result":%q}`+"\n", withEffort("finished", args))
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func withEffort(result string, args []string) string {
	for _, arg := range args {
		if strings.HasPrefix(arg, "--effort") {
			result += " " + arg
		}
	}
	return result
}

func record(cli, model, input string) (quota bool) {
	if path := os.Getenv(simulatedLog); path != "" {
		line, err := json.Marshal(simulatedTurn{cli, model, input})
		check(err == nil, "encode turn: %v", err)
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		check(err == nil, "open turn log: %v", err)
		_, err = file.Write(append(line, '\n'))
		check(err == nil && file.Close() == nil, "write turn log: %v", err)
	}
	markers := os.Getenv(simulatedQuota)
	return markers != "" && slices.ContainsFunc(strings.Split(markers, ","), func(marker string) bool { return strings.Contains(input, marker) })
}

func delegate(relay map[string]string, task string) {
	body, err := json.Marshal(map[string]string{"harness": "claude", "model": "detected-provider-model", "task": task, "access": "read"})
	check(err == nil, "encode delegation: %v", err)
	request, err := http.NewRequest(http.MethodPost, relay["RELAY_ENDPOINT"]+"/delegate", bytes.NewReader(body))
	check(err == nil, "delegation request: %v", err)
	request.Header.Set("Authorization", "Bearer "+relay["RELAY_SECRET"])
	response, err := http.DefaultClient.Do(request)
	check(err == nil, "delegate: %v", err)
	defer response.Body.Close()
	check(response.StatusCode == http.StatusOK, "delegate status: %s", response.Status)
}

type runHooks func(context.Context, session.Job, string) (string, string, error)

func (runHooks) Prepare(context.Context, []session.Job) (session.BatchPlan, error) {
	return session.BatchPlan{}, nil
}

func (h runHooks) Run(ctx context.Context, _ session.BatchPlan, job session.Job, task string) (string, string, error) {
	return h(ctx, job, task)
}

func (runHooks) Integrate(context.Context, session.BatchPlan, []session.Job) (session.BatchOutcome, error) {
	return session.BatchOutcome{}, nil
}
