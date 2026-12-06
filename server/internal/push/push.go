// Package push tells StavStore apps that the index changed, through UnifiedPush endpoints
// (docs/ARCHITECTURE.md "Push"). The message carries no data: it only makes the app sync now.
package push

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"stavstore/server/internal/store"
)

const (
	// MaxEndpoints caps the table; registration is unauthenticated.
	MaxEndpoints = 100
	// MaxFailures consecutive failed deliveries remove an endpoint.
	MaxFailures = 10
	maxURLLen   = 512
	// Message is the push body. The app ignores the content.
	Message = "sync"
)

// Notifier validates and delivers to endpoints.
type Notifier struct {
	Store  *store.Store
	Hosts  []string // allowed endpoint hosts, lower case
	Client *http.Client
	Log    *slog.Logger
	mu     sync.Mutex // one delivery round at a time

	validate func(string) error // tests only; nil = Validate
}

// Enabled reports whether any endpoint host is allowed.
func (n *Notifier) Enabled() bool { return n != nil && len(n.Hosts) > 0 }

// Validate checks that raw is an allowed endpoint URL. A Hosts entry "host" allows https://host (default
// port); an entry with a scheme, "http://10.0.2.2:18090", allows exactly that origin (LAN/test ntfy).
// No credentials. The allow-list keeps the unauthenticated register endpoint from making the server POST
// anywhere else.
func (n *Notifier) Validate(raw string) error {
	if len(raw) > maxURLLen {
		return errors.New("endpoint too long")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Opaque != "" ||
		u.Fragment != "" || u.Hostname() == "" {
		return errors.New("endpoint must be an http(s) URL")
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if port == "" {
		port = map[string]string{"https": "443", "http": "80"}[u.Scheme]
	}
	for _, h := range n.Hosts {
		if !strings.Contains(h, "://") {
			if u.Scheme == "https" && port == "443" && host == h {
				return nil
			}
			continue
		}
		o, err := url.Parse(h)
		if err != nil {
			continue
		}
		op := o.Port()
		if op == "" {
			op = map[string]string{"https": "443", "http": "80"}[o.Scheme]
		}
		if o.Scheme == u.Scheme && strings.ToLower(o.Hostname()) == host && op == port {
			return nil
		}
	}
	return fmt.Errorf("endpoint origin %s://%s not allowed", u.Scheme, u.Host)
}

// NotifyAll sends Message to every endpoint. 404/410 (gone) or MaxFailures consecutive failures remove it.
func (n *Notifier) NotifyAll(ctx context.Context) {
	n.mu.Lock()
	defer n.mu.Unlock()
	eps, err := n.Store.PushEndpoints()
	if err != nil {
		n.Log.Error("push: list endpoints", "err", err)
		return
	}
	var ok, failed, removed int
	for _, ep := range eps {
		check := n.Validate
		if n.validate != nil {
			check = n.validate
		}
		if check(ep.URL) != nil { // PUSH_HOSTS changed since it was registered
			n.Store.RemovePushEndpoint(ep.URL)
			removed++
			continue
		}
		code, err := n.send(ctx, ep.URL)
		switch {
		case err == nil && code/100 == 2:
			n.Store.PushDelivered(ep.URL, true)
			ok++
		case code == http.StatusNotFound || code == http.StatusGone:
			n.Store.RemovePushEndpoint(ep.URL)
			removed++
		default:
			failed++
			n.Log.Warn("push: delivery failed", "endpoint", redact(ep.URL), "status", code, "err", err)
			if ep.Failures+1 >= MaxFailures {
				n.Store.RemovePushEndpoint(ep.URL)
				removed++
			} else {
				n.Store.PushDelivered(ep.URL, false)
			}
		}
	}
	n.Log.Info("push sent", "endpoints", len(eps), "ok", ok, "failed", failed, "removed", removed)
}

func (n *Notifier) send(ctx context.Context, endpoint string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(Message))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("TTL", "86400") // RFC 8030: keep a day if the phone is offline
	req.Header.Set("Urgency", "normal")
	resp, err := n.Client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, nil
}

// redact keeps scheme and host: the path is the endpoint's secret.
func redact(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "?"
	}
	return u.Scheme + "://" + u.Host + "/…"
}
