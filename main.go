// Inbox Copilot sorts your email with a model that runs on your own computer.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/MoniruzzamanMoni/inbox-copilot/internal/eval"
	"github.com/MoniruzzamanMoni/inbox-copilot/internal/mail"
	"github.com/MoniruzzamanMoni/inbox-copilot/internal/ollama"
	"github.com/MoniruzzamanMoni/inbox-copilot/internal/server"
	"github.com/MoniruzzamanMoni/inbox-copilot/internal/store"
)

//go:embed web
var webFiles embed.FS

//go:embed demo
var demoFiles embed.FS

const demoDay = "2026-12-14"

func main() {
	var err error
	if len(os.Args) > 1 && os.Args[1] == "eval" {
		err = runEval(os.Args[2:])
	} else {
		err = serve(os.Args[1:])
	}
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "inbox-copilot:", err)
		os.Exit(1)
	}
}

func ollamaURL() string {
	h := os.Getenv("OLLAMA_HOST")
	switch {
	case h == "" || strings.HasPrefix(h, "0.0.0.0"):
		return "http://localhost:11434"
	case strings.Contains(h, "://"):
		return h
	case !strings.Contains(h, ":"):
		return "http://" + h + ":11434"
	}
	return "http://" + h
}

func serve(args []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	f := flag.NewFlagSet("inbox-copilot", flag.ContinueOnError)
	demo := f.Bool("demo", false, "use the made-up demo emails, kept apart from your own mail")
	src := f.String("mail", "", "import an .eml or .mbox file, or every such file in a folder")
	newest := f.Int("newest", server.DefaultNewest, "how many emails to take from an .mbox file, newest first")
	spam := f.Bool("spam", false, "also take the Spam folder from a Gmail .mbox file")
	data := f.String("data", filepath.Join(home, ".inbox-copilot"), "where emails and results are kept")
	today := f.String("today", "", "pretend today is this date (YYYY-MM-DD); -demo uses "+demoDay)
	port := f.Int("port", 8090, "port on this computer")
	model := f.String("model", "", "Ollama model to use")
	think := f.Bool("think", false, "let the model think first (slower)")
	base := f.String("ollama", ollamaURL(), "Ollama address")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *newest < 1 || *newest > server.MaxNewest {
		return fmt.Errorf("-newest must be between 1 and %d", server.MaxNewest)
	}
	opt := mail.Options{Newest: *newest, Spam: *spam}
	if *demo {
		*data = filepath.Join(*data, "demo")
		if *today == "" {
			*today = demoDay
		}
	}
	if *today != "" {
		if _, err := time.Parse("2006-01-02", *today); err != nil {
			return errors.New("-today must look like 2026-12-14")
		}
	}
	st, err := store.Open(*data)
	if err != nil {
		return err
	}
	if *demo {
		sub, _ := fs.Sub(demoFiles, "demo/mail")
		if err := load(st, sub, ".", opt); err != nil {
			return err
		}
	}
	if *src != "" {
		info, err := os.Stat(*src)
		if err != nil {
			return err
		}
		dir, name := *src, "."
		if !info.IsDir() {
			dir, name = filepath.Dir(*src), filepath.Base(*src)
		}
		if err := load(st, os.DirFS(dir), name, opt); err != nil {
			return err
		}
	}
	if *model != "" {
		if err := st.SetModel(*model); err != nil {
			return err
		}
	}
	web, _ := fs.Sub(webFiles, "web")
	h := server.New(server.Config{Store: st, Ollama: ollama.New(*base), Web: web, Today: *today, Demo: *demo, Think: *think})
	// Only this computer can connect.
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		return err
	}
	fmt.Printf("Inbox Copilot is open at http://localhost:%d (Ctrl+C to stop)\n", *port)
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() { <-ctx.Done(); srv.Close() }()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// load imports one file, or every .eml and .mbox file directly in files when
// name is ".".
func load(st *store.Store, files fs.FS, name string, opt mail.Options) error {
	names := []string{name}
	if name == "." {
		entries, err := fs.ReadDir(files, ".")
		if err != nil {
			return err
		}
		names = nil
		for _, e := range entries {
			if ext := strings.ToLower(filepath.Ext(e.Name())); !e.IsDir() && (ext == ".eml" || ext == ".mbox") {
				names = append(names, e.Name())
			}
		}
	}
	var list []*mail.Email
	for _, n := range names {
		imp, err := loadFile(files, n, opt)
		if err != nil {
			fmt.Printf("skipped %s: %v\n", n, err)
			continue
		}
		if imp.Seen > 1 {
			fmt.Printf("%s: %d messages, took the newest %d (left out %d sent, spam or trash, %d older, %d unreadable)\n",
				n, imp.Seen, len(imp.Emails), imp.Skipped, imp.Older, imp.Broken)
		}
		list = append(list, imp.Emails...)
	}
	n, err := st.Add(list)
	fmt.Printf("%d emails read, %d new\n", len(list), n)
	return err
}

func loadFile(files fs.FS, name string, opt mail.Options) (*mail.Import, error) {
	f, err := files.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return mail.Read(f, opt)
}

func runEval(args []string) error {
	f := flag.NewFlagSet("inbox-copilot eval", flag.ContinueOnError)
	models := f.String("models", "", "Ollama models to score, separated by commas")
	bench := f.String("bench", "", "llm-bench's profiles/inbox-copilot folder or an exported bench file (default: the demo emails)")
	think := f.Bool("think", false, "let the models think first (slower)")
	verbose := f.Bool("v", false, "list every miss")
	out := f.String("out", "", "also save the results to this JSON file")
	base := f.String("ollama", ollamaURL(), "Ollama address")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *models == "" {
		return errors.New("say which models to score, for example: inbox-copilot eval -models granite4.2:3b,gemma4:e4b")
	}
	var cases []eval.Case
	var err error
	if *bench != "" {
		cases, err = eval.Bench(*bench)
	} else {
		sub, _ := fs.Sub(demoFiles, "demo")
		cases, err = eval.Demo(sub)
	}
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var reports []*eval.Report
	for _, m := range strings.Split(*models, ",") {
		m = strings.TrimSpace(m)
		r, err := eval.Run(ctx, ollama.New(*base), m, *think, cases, func(n int) {
			fmt.Fprintf(os.Stderr, "\r%s: %d of %d emails", m, n, len(cases))
		})
		fmt.Fprintln(os.Stderr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", m, err)
			continue
		}
		reports = append(reports, r)
	}
	if len(reports) == 0 {
		return errors.New("no model could be scored")
	}
	fmt.Printf("\n%-24s", "Model")
	for _, g := range eval.Groups {
		fmt.Printf("%-12s", g)
	}
	fmt.Println("Per email")
	for _, r := range reports {
		fmt.Printf("%-24s", r.Model)
		for _, g := range eval.Groups {
			cell := "-"
			if s := r.Scores[g]; s.Total > 0 {
				cell = fmt.Sprintf("%d/%d", s.Pass, s.Total)
			}
			fmt.Printf("%-12s", cell)
		}
		fmt.Printf("%.1f s\n", r.Median)
	}
	if *verbose {
		for _, r := range reports {
			fmt.Printf("\n%s missed:\n", r.Model)
			for _, x := range r.Failures {
				fmt.Println("  " + x)
			}
		}
	}
	if *out != "" {
		b, err := json.MarshalIndent(reports, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(*out, b, 0o644)
	}
	return nil
}
