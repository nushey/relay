package bridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/nushey/relay/internal/session"
)

type Channel struct {
	Endpoint string
	Secret   string
}

type delegateRequest struct {
	Harness string `json:"harness,omitempty"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty" jsonschema:"reasoning effort level supported by the target model; omit for the model default"`
	Task    string `json:"task"`
	Context string `json:"context,omitempty"`
	Access  string `json:"access,omitempty" jsonschema:"read for work that changes no files, write (default) otherwise"`
}

type query struct {
	ID string `json:"id"`
}

type catalog struct {
	Models map[string][]string `json:"models"`
}

type delegation struct {
	ID            string   `json:"id"`
	Harness       string   `json:"harness"`
	Model         string   `json:"model"`
	Effort        string   `json:"effort,omitempty"`
	Observed      string   `json:"observed_model,omitempty"`
	State         string   `json:"state"`
	Result        string   `json:"result,omitempty"`
	Denied        []string `json:"denied_actions,omitempty"`
	Access        string   `json:"access,omitempty"`
	ConflictFiles []string `json:"conflict_files,omitempty"`
	WorktreePath  string   `json:"worktree_path,omitempty"`
	PatchPath     string   `json:"patch_path,omitempty"`
}

func public(j session.Job, secret string) delegation {
	redact := func(text string) string {
		for _, s := range []string{j.Native, secret} {
			if s != "" {
				text = strings.ReplaceAll(text, s, "[redacted]")
			}
		}
		return text
	}
	redactAll := func(list []string) []string {
		var out []string
		for _, text := range list {
			out = append(out, redact(text))
		}
		return out
	}
	result := strings.TrimSpace(redact(j.Result))
	if j.Error != "" && j.State != session.StateCompleted {
		result = ""
	}
	return delegation{
		ID:            j.ID,
		Harness:       redact(j.Harness),
		Model:         redact(j.Model),
		Effort:        redact(j.Effort),
		Observed:      redact(j.Observed),
		State:         string(j.State),
		Result:        result,
		Denied:        redactAll(j.Denied),
		Access:        redact(string(j.Access)),
		ConflictFiles: redactAll(j.ConflictFiles),
		WorktreePath:  redact(j.WorktreePath),
		PatchPath:     redact(j.PatchPath),
	}
}

func Listen(c *session.Coordinator) (Channel, func() error, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return Channel{}, nil, err
	}
	channel := Channel{"http://" + ln.Addr().String(), rand.Text()}
	server := &http.Server{ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second}
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+channel.Secret)) != 1 {
			http.Error(w, "invalid session", http.StatusForbidden)
			return
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		var response any
		var err error
		switch r.URL.Path {
		case "/list_models":
			response = catalog{Models: c.Models()}
		case "/delegate":
			var req delegateRequest
			if err = decoder.Decode(&req); err == nil {
				var job session.Job
				job, err = c.Delegate(session.Request{
					Harness: req.Harness,
					Model:   req.Model,
					Effort:  req.Effort,
					Task:    req.Task,
					Context: req.Context,
					Access:  session.Access(req.Access),
				})
				response = public(job, channel.Secret)
			}
		case "/agent_status", "/agent_result":
			var q query
			if err = decoder.Decode(&q); err == nil {
				var job session.Job
				job, err = c.Lookup(q.ID)
				if r.URL.Path == "/agent_status" {
					job.Result, job.Error, job.Denied, job.WorktreePath, job.PatchPath = "", "", nil, "", ""
				}
				response = public(job, channel.Secret)
			}
		case "/session_history":
			var req session.HistoryRequest
			if err = decoder.Decode(&req); err == nil {
				response, err = c.SessionHistory(req, channel.Secret)
			}
			if err != nil && !errors.Is(err, session.ErrHistoryCursor) {
				err = session.ErrHistoryUnavailable
			}
		default:
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(response)
	})
	go server.Serve(ln)
	return channel, server.Close, nil
}

func (ch Channel) call(ctx context.Context, name string, input, output any) error {
	payload, err := json.Marshal(input)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ch.Endpoint+"/"+name, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	if req.URL.Scheme != "http" || req.URL.Hostname() != "127.0.0.1" || ch.Secret == "" {
		return errors.New("invalid Relay endpoint")
	}
	req.Header.Set("Authorization", "Bearer "+ch.Secret)
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		message, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("%s: %s", name, strings.TrimSpace(string(message)))
	}
	return json.NewDecoder(resp.Body).Decode(output)
}
