package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/MoniruzzamanMoni/inbox-copilot/internal/mail"
	"github.com/MoniruzzamanMoni/inbox-copilot/internal/ollama"
	"github.com/MoniruzzamanMoni/inbox-copilot/internal/store"
)

func setup(t *testing.T, h http.HandlerFunc) *httptest.Server {
	ai := httptest.NewServer(h)
	t.Cleanup(ai.Close)
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob("../../demo/mail/*.eml")
	var list []*mail.Email
	for _, f := range files {
		b, _ := os.ReadFile(f)
		e, err := mail.Parse(b)
		if err != nil {
			t.Fatal(err)
		}
		list = append(list, e)
	}
	if _, err := st.Add(list); err != nil {
		t.Fatal(err)
	}
	_ = st.SetModel("m")
	srv := httptest.NewServer(New(Config{Store: st, Ollama: ollama.New(ai.URL), Web: fstest.MapFS{}, Demo: true}))
	t.Cleanup(srv.Close)
	return srv
}

func post(t *testing.T, url, body string) int {
	r, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	return r.StatusCode
}

type view struct {
	Running bool
	Problem string
	Run     []string
	Emails  []struct{ Result *struct{ Category string } }
}

func state(t *testing.T, url string) (v view, sorted int) {
	r, err := http.Get(url + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	_ = json.NewDecoder(r.Body).Decode(&v)
	for _, e := range v.Emails {
		if e.Result != nil {
			sorted++
		}
	}
	return
}

func wait(t *testing.T, url string) (view, int) {
	for i := 0; i < 500; i++ {
		if v, n := state(t, url); !v.Running {
			return v, n
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("never finished")
	return view{}, 0
}

func good(w http.ResponseWriter, _ *http.Request) {
	_, _ = io.WriteString(w, `{"message":{"content":"{\"category\":\"fyi\",\"action\":null,\"scam\":\"safe\",\"reason\":\"x\"}"},"done_reason":"stop"}`)
}

func TestSortSaveAndReset(t *testing.T) {
	u := setup(t, good).URL
	if c := post(t, u+"/api/demo/reset", `{"live":6}`); c != http.StatusConflict {
		t.Errorf("restored a run that doesn't exist: %d", c)
	}
	if c := post(t, u+"/api/sort", `{}`); c != 200 {
		t.Fatal(c)
	}
	if v, n := wait(t, u); n != 26 || v.Problem != "" || len(v.Run) != 26 {
		t.Fatalf("%d sorted, problem %q", n, v.Problem)
	}
	if c := post(t, u+"/api/sort", `{}`); c != http.StatusConflict {
		t.Errorf("sorted again: %d", c)
	}
	post(t, u+"/api/demo/save", `{}`)
	post(t, u+"/api/demo/reset", `{"live":6}`)
	if v, n := state(t, u); n != 20 || v.Emails[0].Result != nil || v.Emails[25].Result == nil {
		t.Errorf("%d sorted after reset", n)
	}
	post(t, u+"/api/reset", `{}`)
	if v, n := state(t, u); n != 0 || len(v.Emails) != 26 || len(v.Run) != 0 {
		t.Errorf("%d sorted, %d emails after a full reset", n, len(v.Emails))
	}
	post(t, u+"/api/sort", `{}`)
	if _, n := wait(t, u); n != 26 {
		t.Errorf("%d sorted the second time", n)
	}
}

func TestMissingModelStopsWithReason(t *testing.T) {
	u := setup(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `{"error":"model 'm' not found"}`)
	}).URL
	post(t, u+"/api/sort", `{}`)
	if v, n := wait(t, u); n != 0 || !strings.Contains(v.Problem, "not found") {
		t.Errorf("%d sorted, problem %q", n, v.Problem)
	}
}

func TestStopWhileSorting(t *testing.T) {
	u := setup(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}).URL
	post(t, u+"/api/sort", `{}`)
	start := time.Now()
	post(t, u+"/api/stop", `{}`)
	if v, n := state(t, u); v.Running || n != 0 || time.Since(start) > 2*time.Second {
		t.Errorf("still running: %v, %d sorted", v.Running, n)
	}
}

func TestOtherSitesAreRefused(t *testing.T) {
	u := setup(t, good).URL
	for _, set := range []func(*http.Request){
		func(r *http.Request) { r.Host = "evil.example" },
		func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
	} {
		r, _ := http.NewRequest("GET", u+"/api/state", nil)
		set(r)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("got %d", resp.StatusCode)
		}
	}
}
