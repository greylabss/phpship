// Package router proxies public app traffic to the live deployment container
// by Host header: <slug>.<domain> goes to production,
// <slug>--<deployment-id>.<domain> pins one deployment.
package router

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"

	"phpship/internal/store"
)

// Router is an http.Handler that reverse-proxies to deployment containers.
type Router struct {
	Store *store.Store
	// Domain is the apps wildcard parent, e.g. "apps.example.com".
	Domain string
}

func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	target, err := rt.resolve(host)
	if err != nil {
		code := http.StatusServiceUnavailable
		if errors.Is(err, errUnknownHost) {
			code = http.StatusNotFound
		}
		http.Error(w, err.Error(), code)
		return
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = r.Host
			pr.SetXForwarded()
		},
	}
	proxy.ServeHTTP(w, r)
}

var errUnknownHost = errors.New("unknown host")

// resolve maps a Host header to the container URL serving it.
func (rt *Router) resolve(host string) (*url.URL, error) {
	domain := strings.ToLower(rt.Domain)
	name := strings.TrimSuffix(host, "."+domain)
	if name == host {
		// Bare domain or foreign host.
		if host == domain {
			return nil, errUnknownHost
		}
		return nil, errUnknownHost
	}
	slug, pin, _ := strings.Cut(name, "--")
	p, err := rt.Store.ProjectBySlug(slug)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errUnknownHost
		}
		return nil, err
	}
	var dep *store.Deployment
	if pin != "" {
		id, perr := strconv.ParseInt(pin, 10, 64)
		if perr != nil {
			return nil, errUnknownHost
		}
		dep, err = rt.Store.DeploymentByID(id)
		if err != nil || dep.ProjectID != p.ID {
			return nil, errUnknownHost
		}
	} else {
		dep, err = rt.Store.ProductionDeployment(p.ID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, errors.New("no live deployment for " + slug)
			}
			return nil, err
		}
	}
	if dep.Port == 0 {
		return nil, errors.New("deployment has no running container")
	}
	return &url.URL{Scheme: "http", Host: "127.0.0.1:" + strconv.Itoa(dep.Port)}, nil
}
