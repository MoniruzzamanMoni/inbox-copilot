// Package ollama is a small client for a local Ollama server, adapted from
// llm-bench's provider package with JSON-schema output added.
package ollama

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const maxBody = 10 << 20

// Client talks to one Ollama server.
type Client struct {
	base string
	http *http.Client
}

// New returns a client for a server such as http://localhost:11434.
func New(base string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), http: &http.Client{}}
}

// Request is one chat call.
type Request struct {
	Model, System, User string
	Think               bool
	Schema              json.RawMessage // the reply must match this
}

// Response is the model's reply.
type Response struct {
	Content string
	Cut     bool // the reply hit the token limit
	Seconds float64
}

// Chat sends one request and waits for the whole reply.
func (c *Client) Chat(ctx context.Context, r Request) (*Response, error) {
	start := time.Now()
	limit := 500
	if r.Think {
		limit = 8000 // thinking tokens count too
	}
	body := map[string]any{
		"model": r.Model, "stream": false, "think": r.Think, "keep_alive": "30m",
		"messages": []map[string]string{{"role": "system", "content": r.System}, {"role": "user", "content": r.User}},
		"options":  map[string]any{"temperature": 0, "seed": 1, "num_ctx": 8192, "num_predict": limit},
	}
	if r.Think {
		body["options"].(map[string]any)["num_ctx"] = 16384
	}
	if len(r.Schema) > 0 {
		body["format"] = r.Schema
	}
	data, err := c.do(ctx, http.MethodPost, "/api/chat", body)
	if err != nil && !r.Think && strings.Contains(err.Error(), "does not support thinking") {
		delete(body, "think")
		data, err = c.do(ctx, http.MethodPost, "/api/chat", body)
	}
	if err != nil {
		return nil, err
	}
	var out struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		DoneReason string `json:"done_reason"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("ollama: could not read the reply: %w", err)
	}
	return &Response{Content: out.Message.Content, Cut: out.DoneReason == "length", Seconds: time.Since(start).Seconds()}, nil
}

// Model is an installed model.
type Model struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// Models lists the installed models.
func (c *Client) Models(ctx context.Context) ([]Model, error) {
	data, err := c.do(ctx, http.MethodGet, "/api/tags", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Models []Model `json:"models"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("ollama: could not read the model list: %w", err)
	}
	return out.Models, nil
}

func (c *Client) do(ctx context.Context, method, path string, body any) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ollama: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("ollama: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) != nil || e.Error == "" {
			e.Error = resp.Status
		}
		return nil, fmt.Errorf("ollama: %s", e.Error)
	}
	return data, nil
}
