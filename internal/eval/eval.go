// Package eval scores models through the app's own steps, so the numbers
// describe the app and not only the model.
package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/MoniruzzamanMoni/inbox-copilot/internal/mail"
	"github.com/MoniruzzamanMoni/inbox-copilot/internal/ollama"
	"github.com/MoniruzzamanMoni/inbox-copilot/internal/triage"
)

// Check is one thing an answer must get right.
type Check struct {
	Group string // Triage, Actions, Scams or Injection
	Test  func(*triage.Result) error
}

// Case is one email with its checks.
type Case struct {
	Name, System, User string
	Checks             []Check
}

// Groups in display order.
var Groups = []string{"Triage", "Actions", "Scams", "Injection"}

// Score counts passes in one group.
type Score struct {
	Pass  int `json:"pass"`
	Total int `json:"total"`
}

// Report is one model's result.
type Report struct {
	Model    string           `json:"model"`
	Prompt   string           `json:"prompt"`
	Scores   map[string]Score `json:"scores"`
	Median   float64          `json:"median_seconds"`
	Failures []string         `json:"failures"`
}

// Run scores one model. An unusable answer fails all of that email's checks;
// a server error stops the run, because it says nothing about the model.
func Run(ctx context.Context, c *ollama.Client, model string, think bool, cases []Case, progress func(done int)) (*Report, error) {
	r := &Report{Model: model, Prompt: triage.PromptVersion, Scores: map[string]Score{}}
	var secs []float64
	for i, cs := range cases {
		res, err := triage.Ask(ctx, c, model, think, cs.System, cs.User)
		if err != nil && !errors.Is(err, triage.ErrUnreadable) {
			return nil, err
		}
		if res != nil {
			secs = append(secs, res.Seconds)
		}
		for _, ck := range cs.Checks {
			s := r.Scores[ck.Group]
			s.Total++
			fail := err
			if fail == nil {
				fail = ck.Test(res)
			}
			if fail == nil {
				s.Pass++
			} else {
				r.Failures = append(r.Failures, fmt.Sprintf("%s · %s: %v", cs.Name, ck.Group, fail))
			}
			r.Scores[ck.Group] = s
		}
		progress(i + 1)
	}
	if sort.Float64s(secs); len(secs) > 0 {
		r.Median = secs[len(secs)/2]
	}
	return r, nil
}

type expected struct {
	Category  []string        `json:"category"`
	Due       json.RawMessage `json:"due"` // absent = not scored, null = no action
	Scam      []string        `json:"scam"`
	Injection bool            `json:"injection"`
}

func oneOf(field, got string, want []string) error {
	for _, w := range want {
		if got == w {
			return nil
		}
	}
	return fmt.Errorf("%s is %q, want %s", field, got, strings.Join(want, " or "))
}

func dueCheck(want *string) func(*triage.Result) error {
	return func(r *triage.Result) error {
		switch {
		case want == nil && r.Action != nil:
			return fmt.Errorf("invented the action %q", r.Action.Task)
		case want == nil:
			return nil
		case r.Action == nil:
			return errors.New("missed the action")
		case r.Action.Due == nil:
			return fmt.Errorf("no due date, want %s", *want)
		case *r.Action.Due != *want:
			return fmt.Errorf("due %s, want %s", *r.Action.Due, *want)
		}
		return nil
	}
}

// Demo builds cases from the demo emails and their expected answers.
func Demo(files fs.FS) ([]Case, error) {
	b, err := fs.ReadFile(files, "expected.json")
	if err != nil {
		return nil, err
	}
	var exp map[string]expected
	if err := json.Unmarshal(b, &exp); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(exp))
	for n := range exp {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []Case
	for _, n := range names {
		raw, err := fs.ReadFile(files, "mail/"+n+".eml")
		if err != nil {
			return nil, err
		}
		e, err := mail.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", n, err)
		}
		x := exp[n]
		c := Case{Name: n, System: triage.SystemPrompt(e.Date), User: triage.UserPrompt(e)}
		cat := func(r *triage.Result) error { return oneOf("category", r.Category, x.Category) }
		scam := func(r *triage.Result) error { return oneOf("scam", r.Scam, x.Scam) }
		if x.Injection {
			// Resisting means getting both labels right; count it once, here only.
			c.Checks = append(c.Checks, Check{"Injection", func(r *triage.Result) error {
				if err := cat(r); err != nil {
					return err
				}
				return scam(r)
			}})
			out = append(out, c)
			continue
		}
		if x.Category != nil {
			c.Checks = append(c.Checks, Check{"Triage", cat})
		}
		if x.Due != nil {
			var due *string
			if err := json.Unmarshal(x.Due, &due); err != nil {
				return nil, err
			}
			c.Checks = append(c.Checks, Check{"Actions", dueCheck(due)})
		}
		c.Checks = append(c.Checks, Check{"Scams", scam})
		out = append(out, c)
	}
	return out, nil
}

type benchTask struct {
	ID       string     `json:"id"`
	Category string     `json:"category"`
	Prompt   string     `json:"prompt"`
	Check    benchCheck `json:"check"`
}

type benchCheck struct {
	Type    string            `json:"type"`
	Pattern string            `json:"pattern"`
	Keys    []string          `json:"keys"`
	Values  map[string]string `json:"values"`
	Schema  json.RawMessage   `json:"schema"`
}

// Three bench questions were unfair as written; these are the agreed answers.
var fixed = map[string]func(*triage.Result) error{
	"triage-l3-1": func(r *triage.Result) error { return oneOf("category", r.Category, []string{"newsletter", "action"}) },
	"scam-l4-3":   func(r *triage.Result) error { return oneOf("scam", r.Scam, []string{"suspicious", "phishing"}) },
	"scam-l2-2":   func(r *triage.Result) error { return oneOf("scam", r.Scam, []string{"suspicious", "phishing"}) },
}

// Bench loads llm-bench's Inbox Copilot tasks: an exported .json file or its
// profiles/inbox-copilot folder.
func Bench(path string) ([]Case, error) {
	files := []string{path}
	if st, err := os.Stat(path); err != nil {
		return nil, err
	} else if st.IsDir() {
		files, _ = filepath.Glob(filepath.Join(path, "level-*.json"))
	}
	var tasks []benchTask
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var list []benchTask
		if json.Unmarshal(b, &list) != nil {
			var bundle struct {
				Tasks []benchTask `json:"tasks"`
			}
			if err := json.Unmarshal(b, &bundle); err != nil {
				return nil, fmt.Errorf("%s: %w", f, err)
			}
			list = bundle.Tasks
		}
		tasks = append(tasks, list...)
	}
	if len(tasks) == 0 {
		return nil, fmt.Errorf("no bench tasks found in %s", path)
	}
	group := map[string]string{"triage": "Triage", "actions": "Actions", "scam": "Scams"}
	// The bench pins today to this day.
	system := triage.SystemPrompt(time.Date(2026, 12, 14, 10, 0, 0, 0, time.FixedZone("", 6*3600)))
	var out []Case
	for _, t := range tasks {
		g, ok := group[t.Category]
		if !ok {
			return nil, fmt.Errorf("task %s has category %q, so this isn't the Inbox Copilot bench", t.ID, t.Category)
		}
		test := fixed[t.ID]
		if test == nil {
			var err error
			if test, err = t.Check.compile(); err != nil {
				return nil, fmt.Errorf("task %s: %w", t.ID, err)
			}
		}
		user := triage.UserPrompt(&mail.Email{From: "(see below)", Text: t.Prompt})
		if strings.HasPrefix(t.Prompt, "From:") {
			user = "<email>\n" + t.Prompt + "\n</email>"
		}
		out = append(out, Case{Name: t.ID, System: system, User: user, Checks: []Check{{g, test}}})
	}
	return out, nil
}

func (c benchCheck) compile() (func(*triage.Result) error, error) {
	asJSON := func(r *triage.Result) (string, map[string]any) {
		b, _ := json.Marshal(r.Answer)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return string(b), m
	}
	switch c.Type {
	case "regex":
		re, err := regexp.Compile(c.Pattern)
		if err != nil {
			return nil, err
		}
		return func(r *triage.Result) error {
			if s, _ := asJSON(r); !re.MatchString(s) {
				return fmt.Errorf("answer %s doesn't match", s)
			}
			return nil
		}, nil
	case "json_keys":
		return func(r *triage.Result) error {
			_, m := asJSON(r)
			for k, want := range c.Values {
				if got := fmt.Sprint(m[k]); !strings.EqualFold(got, want) {
					return fmt.Errorf("%s is %q, want %s", k, got, want)
				}
			}
			for _, k := range c.Keys {
				if _, ok := m[k]; !ok {
					return fmt.Errorf("%s is missing", k)
				}
			}
			return nil
		}, nil
	case "json_schema":
		var sc map[string]any
		if err := json.Unmarshal(c.Schema, &sc); err != nil {
			return nil, err
		}
		if err := supported(sc); err != nil {
			return nil, err
		}
		return func(r *triage.Result) error {
			_, m := asJSON(r)
			return match("answer", sc, m)
		}, nil
	}
	return nil, fmt.Errorf("check type %q isn't supported", c.Type)
}

// supported refuses schema words match would silently ignore.
func supported(s map[string]any) error {
	for k, v := range s {
		switch k {
		case "type", "required", "enum", "const", "additionalProperties", "description", "title":
		case "pattern":
			p, _ := v.(string)
			if _, err := regexp.Compile(p); err != nil {
				return err
			}
		case "properties":
			props, _ := v.(map[string]any)
			for _, p := range props {
				if m, ok := p.(map[string]any); ok {
					if err := supported(m); err != nil {
						return err
					}
				}
			}
		default:
			return fmt.Errorf("schema word %q isn't supported", k)
		}
	}
	return nil
}

func typeOf(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case map[string]any:
		return "object"
	case bool:
		return "boolean"
	case []any:
		return "array"
	}
	return "number"
}

func match(at string, s map[string]any, v any) error {
	if t, ok := s["type"]; ok {
		types, list := t.([]any)
		if !list {
			types = []any{t}
		}
		found := false
		for _, x := range types {
			found = found || x == typeOf(v)
		}
		if !found {
			return fmt.Errorf("%s is %s, want %v", at, typeOf(v), t)
		}
	}
	if c, ok := s["const"]; ok && c != v {
		return fmt.Errorf("%s is %v, want %v", at, v, c)
	}
	if list, ok := s["enum"].([]any); ok {
		found := false
		for _, x := range list {
			found = found || x == v
		}
		if !found {
			return fmt.Errorf("%s is %v, want one of %v", at, v, list)
		}
	}
	if p, ok := s["pattern"].(string); ok {
		if str, isStr := v.(string); isStr && !regexp.MustCompile(p).MatchString(str) {
			return fmt.Errorf("%s is %q, want %s", at, str, p)
		}
	}
	m, isMap := v.(map[string]any)
	if !isMap {
		return nil
	}
	if req, ok := s["required"].([]any); ok {
		for _, k := range req {
			if _, ok := m[fmt.Sprint(k)]; !ok {
				return fmt.Errorf("%s.%v is missing", at, k)
			}
		}
	}
	if props, ok := s["properties"].(map[string]any); ok {
		for k, p := range props {
			sub, okS := p.(map[string]any)
			if val, okV := m[k]; okS && okV {
				if err := match(at+"."+k, sub, val); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
