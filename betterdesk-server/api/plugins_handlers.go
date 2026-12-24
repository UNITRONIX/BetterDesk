package api

// Plugin surface: a read-only inventory of the manifests loaded from the
// plugins directory, and the proxy that exposes each plugin's backend service
// under /api/plugins/{id}/... . Plugins themselves are installed on the server
// filesystem; hook secrets and service environment values are never returned.

import (
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/plugins"
	"github.com/unitronix/betterdesk-server/routereg"
)

func (s *Server) registerPluginRoutes(rs *routereg.Set) {
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/plugins", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleListPlugins))
	// Plugin service proxy. Each route is session-only at the class layer and
	// re-checks the plugin's own service.permission inside the handler, because
	// the required permission is declared per plugin.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/plugins/{rest...}", "none", s.handlePluginProxy)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/plugins/{rest...}", "none", s.handlePluginProxy)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/plugins/{rest...}", "none", s.handlePluginProxy)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PATCH /api/plugins/{rest...}", "none", s.handlePluginProxy)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/plugins/{rest...}", "none", s.handlePluginProxy)
}

type pluginPageView struct {
	Slug       string `json:"slug"`
	Path       string `json:"path"`
	Title      string `json:"title"`
	Section    string `json:"section,omitempty"`
	Permission string `json:"permission,omitempty"`
	NavSection string `json:"nav_section,omitempty"`
}

type pluginHookView struct {
	Events []string `json:"events"`
	URL    string   `json:"url"`
}

type pluginInjectView struct {
	Slots        []string `json:"slots,omitempty"`
	SettingsTabs []string `json:"settings_tabs,omitempty"`
}

type pluginServiceView struct {
	Mode       string `json:"mode"`
	Permission string `json:"permission"`
	Running    bool   `json:"running"`
	URL        string `json:"url,omitempty"`
	PID        int    `json:"pid,omitempty"`
	Restarts   int    `json:"restarts,omitempty"`
	Error      string `json:"error,omitempty"`
}

type pluginView struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Version     string             `json:"version"`
	Description string             `json:"description,omitempty"`
	Author      string             `json:"author,omitempty"`
	Homepage    string             `json:"homepage,omitempty"`
	Status      string             `json:"status"`
	Error       string             `json:"error,omitempty"`
	Pages       []pluginPageView   `json:"pages"`
	Hooks       *pluginHookView    `json:"hooks,omitempty"`
	Inject      *pluginInjectView  `json:"inject,omitempty"`
	Service     *pluginServiceView `json:"service,omitempty"`
}

func (s *Server) handleListPlugins(w http.ResponseWriter, r *http.Request) {
	views := []pluginView{}
	if s.pluginRegistry != nil {
		for _, p := range s.pluginRegistry.Plugins() {
			view := pluginView{
				ID:          p.Manifest.ID,
				Name:        p.Manifest.Name,
				Version:     p.Manifest.Version,
				Description: p.Manifest.Description,
				Author:      p.Manifest.Author,
				Homepage:    p.Manifest.Homepage,
				Status:      string(p.Status),
				Error:       p.Error,
				Pages:       []pluginPageView{},
			}
			for _, pg := range p.Pages {
				view.Pages = append(view.Pages, pluginPageView{
					Slug:       pg.Slug,
					Path:       pg.Path,
					Title:      pg.Title,
					Section:    pg.Section,
					Permission: pg.Permission,
					NavSection: pg.NavSection,
				})
			}
			if p.Manifest.Hooks != nil {
				view.Hooks = &pluginHookView{
					Events: append([]string(nil), p.Manifest.Hooks.Events...),
					URL:    p.Manifest.Hooks.URL,
				}
			}
			if p.Injection != nil {
				inject := &pluginInjectView{}
				for _, slot := range p.Injection.Slots {
					inject.Slots = append(inject.Slots, slot.Name)
				}
				for _, tab := range p.Injection.SettingsTabs {
					inject.SettingsTabs = append(inject.SettingsTabs, tab.ID)
				}
				view.Inject = inject
			}
			if p.Manifest.Service != nil {
				view.Service = s.pluginServiceView(p)
			}
			views = append(views, view)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"plugins": views})
}

func (s *Server) pluginServiceView(p plugins.Plugin) *pluginServiceView {
	perm := p.Manifest.Service.Permission
	if perm == "" {
		perm = plugins.DefaultServicePermission
	}
	view := &pluginServiceView{Mode: "managed", Permission: perm}
	if p.Manifest.Service.URL != "" {
		view.Mode = "external"
	}
	if status, ok := s.pluginRegistry.ServiceStatus(p.Manifest.ID); ok {
		view.Mode = status.Mode
		view.Permission = status.Permission
		view.Running = status.Running
		view.PID = status.PID
		view.Restarts = status.Restarts
		view.Error = status.Error
		if status.URL != "" {
			view.URL = status.URL
		} else if view.Mode == "external" {
			view.URL = p.Manifest.Service.URL
		}
	} else if view.Mode == "external" {
		view.URL = p.Manifest.Service.URL
	}
	return view
}

// handlePluginProxy resolves /api/plugins/{id}/{path} against the plugin's
// running service and then enforces the plugin's own permission gate.
func (s *Server) handlePluginProxy(w http.ResponseWriter, r *http.Request) {
	if s.pluginRegistry == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "plugin service not found"})
		return
	}
	rest := strings.TrimPrefix(r.PathValue("rest"), "/")
	pluginID, _, _ := strings.Cut(rest, "/")
	if pluginID == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "plugin id required"})
		return
	}
	pl, ok := s.pluginRegistry.Plugin(pluginID)
	if !ok || pl.Manifest.Service == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "plugin service not found"})
		return
	}
	endpoint := s.pluginRegistry.ServiceEndpoint(pluginID)
	if endpoint == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "plugin service unavailable"})
		return
	}
	perm := pl.Manifest.Service.Permission
	if perm == "" {
		perm = plugins.DefaultServicePermission
	}
	s.requirePermission(perm, func(w http.ResponseWriter, r *http.Request) {
		s.proxyPluginRequest(w, r, pluginID, endpoint)
	})(w, r)
}

func (s *Server) proxyPluginRequest(w http.ResponseWriter, r *http.Request, pluginID, endpoint string) {
	prefix := "/api/plugins/" + pluginID
	tail := strings.TrimPrefix(r.URL.EscapedPath(), prefix)
	if tail != "" && !strings.HasPrefix(tail, "/") {
		tail = "/" + tail
	}
	target := strings.TrimRight(endpoint, "/") + tail
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	outURL, err := url.Parse(target)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid plugin service URL"})
		return
	}
	outReq, err := http.NewRequestWithContext(r.Context(), r.Method, outURL.String(), r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "plugin service request failed"})
		return
	}
	outReq.ContentLength = r.ContentLength
	for name, values := range r.Header {
		if isHopByHopHeader(name) || strings.EqualFold(name, "Cookie") ||
			strings.EqualFold(name, "Authorization") || strings.EqualFold(name, "Host") {
			continue
		}
		for _, value := range values {
			outReq.Header.Add(name, value)
		}
	}
	outReq.Header.Set("X-BetterDesk-Plugin", pluginID)
	outReq.Header.Set("X-BetterDesk-User", getUsernameFromCtx(r))
	outReq.Header.Set("X-BetterDesk-Role", getRoleFromCtx(r))
	outReq.Header.Set("X-BetterDesk-Forwarded-Prefix", prefix)

	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(outReq)
	if err != nil {
		log.Printf("[plugins] proxy %s: %v", pluginID, err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "plugin service request failed"})
		return
	}
	defer resp.Body.Close()
	for name, values := range resp.Header {
		if isHopByHopHeader(name) || strings.EqualFold(name, "Set-Cookie") {
			continue
		}
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func isHopByHopHeader(name string) bool {
	switch strings.ToLower(name) {
	case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
		"te", "trailer", "transfer-encoding", "upgrade":
		return true
	}
	return false
}
