package push

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync/atomic"
	"testing"

	"stavstore/server/internal/store"
)

func newNotifier(t *testing.T, hosts ...string) *Notifier {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &Notifier{Store: st, Hosts: hosts, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestValidate(t *testing.T) {
	n := newNotifier(t, "ntfy.stav.cc", "http://10.0.2.2:18090")
	for raw, ok := range map[string]bool{
		"https://ntfy.stav.cc/upAbc123?up=1":     true,
		"https://NTFY.stav.cc/upAbc":             true,
		"https://ntfy.stav.cc:443/up":             true,
		"http://ntfy.stav.cc/upAbc":              false,
		"https://ntfy.stav.cc:8443/upAbc":        false,
		"https://user:pw@ntfy.stav.cc/upAbc":     false,
		"https://ntfy.stav.cc.evil.com/up":        false,
		"https://evil.com/?h=ntfy.stav.cc":        false,
		"https://192.168.1.15/up":                 false,
		"":                                        false,
		"https://ntfy.stav.cc/" + string(make([]byte, 600)): false,
		"http://10.0.2.2:18090/upAbc?up=1":      true,
		"http://10.0.2.2/upAbc":                  false,
		"https://10.0.2.2:18090/upAbc":           false,
		"http://ntfy.stav.cc:18090/upAbc":        false,
	} {
		if err := n.Validate(raw); (err == nil) != ok {
			t.Errorf("Validate(%q) = %v, want ok=%v", raw, err, ok)
		}
	}
}

func TestNotifyAll(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if b, _ := io.ReadAll(r.Body); string(b) != Message || r.Method != http.MethodPost || r.Header.Get("TTL") == "" {
			t.Errorf("bad request: %s %q ttl=%q", r.Method, b, r.Header.Get("TTL"))
		}
		switch r.URL.Path {
		case "/gone":
			w.WriteHeader(http.StatusGone)
		case "/fail":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	n := newNotifier(t, u.Hostname())
	n.Client = srv.Client()
	// httptest listens on a random port; Validate only allows 443, so store the endpoints directly
	// and check that NotifyAll drops them as not allowed, then allow the port for the delivery test.
	base := srv.URL
	for _, p := range []string{"/ok", "/gone", "/fail"} {
		if err := n.Store.AddPushEndpoint(base+p, MaxEndpoints); err != nil {
			t.Fatal(err)
		}
	}
	n.NotifyAll(context.Background())
	if eps, _ := n.Store.PushEndpoints(); len(eps) != 0 || hits.Load() != 0 {
		t.Fatalf("non-443 endpoints must be dropped unsent: %d left, %d hits", len(eps), hits.Load())
	}

	n.Hosts = []string{u.Hostname()}
	validate := n.validate
	n.validate = func(raw string) error { return nil }
	defer func() { n.validate = validate }()
	for _, p := range []string{"/ok", "/gone", "/fail"} {
		n.Store.AddPushEndpoint(base+p, MaxEndpoints)
	}
	n.NotifyAll(context.Background())
	eps, _ := n.Store.PushEndpoints()
	got := map[string]store.PushEndpoint{}
	for _, e := range eps {
		got[e.URL] = e
	}
	if _, ok := got[base+"/gone"]; ok {
		t.Error("410 endpoint not removed")
	}
	if e := got[base+"/ok"]; e.LastOK.IsZero() || e.Failures != 0 {
		t.Errorf("ok endpoint: %+v", e)
	}
	if e := got[base+"/fail"]; e.Failures != 1 {
		t.Errorf("failing endpoint: %+v", e)
	}
	for i := 1; i < MaxFailures; i++ {
		n.NotifyAll(context.Background())
	}
	if eps, _ := n.Store.PushEndpoints(); len(eps) != 1 {
		t.Errorf("after %d failures: %d endpoints left, want 1", MaxFailures, len(eps))
	}
}

func TestStoreCap(t *testing.T) {
	n := newNotifier(t, "h")
	for i := 0; i < 3; i++ {
		if err := n.Store.AddPushEndpoint("https://h/"+string(rune('a'+i)), 3); err != nil {
			t.Fatal(err)
		}
	}
	if err := n.Store.AddPushEndpoint("https://h/z", 3); err != store.ErrPushFull {
		t.Fatalf("want ErrPushFull, got %v", err)
	}
	if err := n.Store.AddPushEndpoint("https://h/a", 3); err != nil {
		t.Fatalf("re-register at cap: %v", err)
	}
}
