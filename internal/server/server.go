// Package server is the local web interface and the worker that sorts mail.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MoniruzzamanMoni/inbox-copilot/internal/mail"
	"github.com/MoniruzzamanMoni/inbox-copilot/internal/ollama"
	"github.com/MoniruzzamanMoni/inbox-copilot/internal/store"
	"github.com/MoniruzzamanMoni/inbox-copilot/internal/triage"
)

const perEmail = 3 * time.Minute

// How many emails are taken from an .mbox file.
const (
	DefaultNewest = 200
	MaxNewest     = 2000
)

// Config sets up a Server.
type Config struct {
	Store  *store.Store
	Ollama *ollama.Client
	Web    fs.FS
	Today  string // YYYY-MM-DD; empty = the real date
	Demo   bool
	Think  bool
}

// Server holds the worker and the open pages.
type Server struct {
	cfg Config
	mux *http.ServeMux

	mu      sync.Mutex
	cancel  context.CancelFunc // set while sorting
	done    chan struct{}
	current string // email being read
	total   int
	run     []string // emails finished in this run, in order
	runNo   int
	problem string // why the last run stopped
	pages   map[chan struct{}]bool
}

// New returns a ready Server.
func New(cfg Config) *Server {
	s := &Server{cfg: cfg, mux: http.NewServeMux(), pages: map[chan struct{}]bool{}}
	s.mux.Handle("GET /", http.FileServerFS(cfg.Web))
	s.mux.HandleFunc("GET /api/state", s.state)
	s.mux.HandleFunc("GET /api/models", s.models)
	s.mux.HandleFunc("GET /api/events", s.events)
	s.mux.HandleFunc("POST /api/sort", s.sort)
	s.mux.HandleFunc("POST /api/stop", s.stop)
	s.mux.HandleFunc("POST /api/model", s.setModel)
	s.mux.HandleFunc("POST /api/import", s.importMail)
	s.mux.HandleFunc("POST /api/reset", s.reset)
	if cfg.Demo {
		s.mux.HandleFunc("POST /api/demo/save", s.demoSave)
		s.mux.HandleFunc("POST /api/demo/reset", s.demoReset)
	}
	return s
}

// ServeHTTP lets only this computer's own pages in: other websites can't read
// the mail or start work, even by pointing their name at 127.0.0.1.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !isLocal(r.Host) {
		http.Error(w, "open this app at http://localhost", http.StatusForbidden)
		return
	}
	if o := r.Header.Get("Origin"); o != "" {
		if u, err := url.Parse(o); err != nil || u.Host != r.Host {
			http.Error(w, "other websites can't use this app", http.StatusForbidden)
			return
		}
	}
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	s.mux.ServeHTTP(w, r)
}

func isLocal(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func read(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(v); err != nil {
		fail(w, http.StatusBadRequest, errors.New("the request isn't valid JSON"))
		return false
	}
	return true
}

func (s *Server) state(w http.ResponseWriter, _ *http.Request) {
	today := s.cfg.Today
	if today == "" {
		today = time.Now().Format("2006-01-02")
	}
	items := s.cfg.Store.Items()
	s.mu.Lock()
	defer s.mu.Unlock()
	reply(w, map[string]any{
		"today": today, "demo": s.cfg.Demo, "model": s.cfg.Store.Model(), "saved_run": s.cfg.Store.HasBackup(),
		"running": s.cancel != nil, "current": s.current, "total": s.total, "run": append([]string{}, s.run...), "run_no": s.runNo,
		"problem": s.problem, "emails": items,
	})
}

func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	list, err := s.cfg.Ollama.Models(ctx)
	if err != nil {
		fail(w, http.StatusBadGateway, errors.New("Ollama isn't answering. Start Ollama, then try again."))
		return
	}
	reply(w, list)
}

func (s *Server) notify() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.pages {
		select {
		case c <- struct{}{}:
		default: // that page already has an update waiting
		}
	}
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	f, ok := w.(http.Flusher)
	if !ok {
		fail(w, http.StatusInternalServerError, errors.New("live updates aren't supported"))
		return
	}
	c := make(chan struct{}, 1)
	s.mu.Lock()
	s.pages[c] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pages, c)
		s.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprint(w, "data: hello\n\n")
	f.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-c:
			fmt.Fprint(w, "data: changed\n\n")
			f.Flush()
		}
	}
}

func (s *Server) sort(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"` // read this one again; empty = everything unsorted
	}
	if !read(w, r, &in) {
		return
	}
	model := s.cfg.Store.Model()
	if model == "" {
		fail(w, http.StatusConflict, errors.New("choose a model first"))
		return
	}
	var queue []store.Item
	for _, it := range s.cfg.Store.Items() {
		if it.ID == in.ID || (in.ID == "" && it.Result == nil) {
			queue = append(queue, it)
		}
	}
	if len(queue) == 0 {
		fail(w, http.StatusConflict, errors.New("every email is already sorted"))
		return
	}
	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		fail(w, http.StatusConflict, errors.New("already sorting"))
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.cancel, s.done, s.total, s.run, s.problem = cancel, done, len(queue), nil, ""
	s.runNo++
	s.mu.Unlock()
	go func() {
		defer close(done)
		problem := s.work(ctx, model, queue)
		s.mu.Lock()
		s.cancel, s.current, s.problem = nil, "", problem
		s.mu.Unlock()
		cancel()
		s.notify()
	}()
	reply(w, map[string]int{"queued": len(queue)})
}

// work reads emails one at a time: small local models are fastest that way.
func (s *Server) work(ctx context.Context, model string, queue []store.Item) string {
	for _, it := range queue {
		s.mu.Lock()
		s.current = it.ID
		s.mu.Unlock()
		s.notify()
		ectx, cancel := context.WithTimeout(ctx, perEmail)
		res, err := triage.Run(ectx, s.cfg.Ollama, model, s.cfg.Think, it.Email)
		late := ectx.Err() == context.DeadlineExceeded
		cancel()
		if ctx.Err() != nil {
			return ""
		}
		msg := ""
		switch {
		case err == nil:
		case errors.Is(err, triage.ErrUnreadable) || late:
			msg = "The model couldn't read this email."
		default:
			return "Sorting stopped. " + err.Error() // Ollama is down or the model is missing
		}
		if err := s.cfg.Store.SetResult(it.ID, res, msg); err != nil {
			return "Sorting stopped, because results can't be saved: " + err.Error()
		}
		s.mu.Lock()
		s.run = append(s.run, it.ID)
		s.mu.Unlock()
	}
	return ""
}

// halt stops the worker and waits until it has finished.
func (s *Server) halt() {
	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

func (s *Server) stop(w http.ResponseWriter, _ *http.Request) {
	s.halt()
	reply(w, map[string]bool{"ok": true})
}

func (s *Server) setModel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Model string `json:"model"`
	}
	if !read(w, r, &in) {
		return
	}
	s.halt()
	if err := s.cfg.Store.SetModel(strings.TrimSpace(in.Model)); err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	s.notify()
	reply(w, map[string]bool{"ok": true})
}

func (s *Server) importMail(w http.ResponseWriter, r *http.Request) {
	opt := mail.Options{Newest: DefaultNewest, Spam: r.URL.Query().Get("spam") == "1"}
	if v := r.URL.Query().Get("newest"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxNewest {
			fail(w, http.StatusBadRequest, fmt.Errorf("choose between 1 and %d emails", MaxNewest))
			return
		}
		opt.Newest = n
	}
	mr, err := r.MultipartReader()
	if err != nil {
		fail(w, http.StatusBadRequest, errors.New("send .eml or .mbox files"))
		return
	}
	var list []*mail.Email
	problems := []string{}
	skipped, older, broken := 0, 0, 0
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			fail(w, http.StatusBadRequest, errors.New("the upload was cut off"))
			return
		}
		imp, err := mail.Read(p, opt)
		if err != nil {
			problems = append(problems, p.FileName()+": "+err.Error())
			continue
		}
		list = append(list, imp.Emails...)
		skipped, older, broken = skipped+imp.Skipped, older+imp.Older, broken+imp.Broken
	}
	n, err := s.cfg.Store.Add(list)
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	s.notify()
	reply(w, map[string]any{"added": n, "known": len(list) - n, "skipped": skipped, "older": older, "broken": broken, "problems": problems})
}

func (s *Server) demoSave(w http.ResponseWriter, _ *http.Request) {
	if err := s.cfg.Store.Backup(); err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	s.notify()
	reply(w, map[string]bool{"ok": true})
}

// reset clears every result and keeps the emails, so they can be sorted again.
func (s *Server) reset(w http.ResponseWriter, _ *http.Request) { s.clear(w, -1) }

// demoReset restores the saved run, but leaves the newest few unsorted.
func (s *Server) demoReset(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Live int `json:"live"`
	}
	if !read(w, r, &in) {
		return
	}
	s.clear(w, max(in.Live, 0))
}

func (s *Server) clear(w http.ResponseWriter, live int) {
	s.halt()
	if err := s.cfg.Store.Reset(live); err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	s.mu.Lock()
	s.problem, s.run = "", nil
	s.mu.Unlock()
	s.notify()
	reply(w, map[string]bool{"ok": true})
}
