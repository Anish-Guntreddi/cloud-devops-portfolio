// Package proxy reverse-proxies /proxy/{app}/* to the current live container's
// host port, giving every app a stable URL that always points at its live
// version.
package proxy

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/store"
)

// TargetLookup resolves the current live host port for an app.
type TargetLookup interface {
	CurrentLive(ctx context.Context, app string) (store.Deploy, error)
}

// Handler serves /proxy/{app}/* requests.
type Handler struct {
	lookup TargetLookup
}

// New constructs a proxy Handler.
func New(lookup TargetLookup) *Handler { return &Handler{lookup: lookup} }

// ServeHTTP implements http.Handler. The expected path is /proxy/{app}/{rest...}.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	app, rest, ok := parsePath(r.URL.Path)
	if !ok {
		http.Error(w, "bad proxy path; expected /proxy/{app}/...", http.StatusBadRequest)
		return
	}

	d, err := h.lookup.CurrentLive(r.Context(), app)
	if err != nil {
		http.Error(w, fmt.Sprintf("no live deploy for app %q", app), http.StatusServiceUnavailable)
		return
	}
	if d.HostPort == 0 {
		http.Error(w, fmt.Sprintf("live deploy for app %q has no host port", app), http.StatusServiceUnavailable)
		return
	}

	target, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", d.HostPort))

	// Use Rewrite (not Director) so headers we set survive and inbound hop
	// headers are stripped by the standard library.
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			// Upstream should see "/rest", not "/proxy/{app}/rest".
			pr.Out.URL.Path = "/" + rest
			pr.Out.URL.RawPath = ""
			pr.Out.Host = target.Host
			pr.Out.Header.Set("X-Deploylite-App", app)
			pr.Out.Header.Set("X-Deploylite-Version", d.Version)
		},
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, e error) {
			http.Error(rw, fmt.Sprintf("proxy error: %v", e), http.StatusBadGateway)
		},
	}

	rp.ServeHTTP(w, r)
}

// parsePath splits "/proxy/{app}/{rest...}" into (app, rest, ok). rest has no
// leading slash and may be empty.
func parsePath(p string) (app, rest string, ok bool) {
	p = strings.TrimPrefix(p, "/proxy/")
	if p == "" {
		return "", "", false
	}
	parts := strings.SplitN(p, "/", 2)
	app = parts[0]
	if app == "" {
		return "", "", false
	}
	if len(parts) == 2 {
		rest = parts[1]
	}
	return app, rest, true
}
