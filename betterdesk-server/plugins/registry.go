package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Status is the load outcome of one plugin directory.
type Status string

const (
	// StatusLoaded: the plugin passed validation and is mounted.
	StatusLoaded Status = "loaded"
	// StatusDisabled: the manifest set "enabled": false; it is listed but not mounted.
	StatusDisabled Status = "disabled"
	// StatusInvalid: manifest or file validation failed; Error names the reason.
	StatusInvalid Status = "invalid"
)

// Page is a validated plugin page ready to be served.
type Page struct {
	PluginID      string
	PluginName    string
	PluginVersion string
	PluginDir     string
	Slug          string
	Title         string
	Icon          string
	NavSection    string
	Section       string
	Permission    string
	Path          string
	ActivePage    string
	Body          string // raw HTML fragment, trusted like the plugin directory itself
	Styles        []string
	Scripts       []string
}

// Slot is a resolved HTML injection for a console mount point.
type Slot struct {
	PluginID   string
	PluginName string
	Name       string
	Section    string
	Permission string
	Body       string
}

// SettingsTab is a resolved tab for the built-in settings page.
type SettingsTab struct {
	PluginID   string
	PluginName string
	ID         string
	Title      string
	Icon       string
	Section    string
	Permission string
	Body       string
}

// Injection is a plugin's resolved UI injection set.
type Injection struct {
	PluginID      string
	PluginName    string
	PluginVersion string
	Section       string
	Permission    string
	Styles        []string
	Scripts       []string
	Slots         []Slot
	SettingsTabs  []SettingsTab
}

// Plugin is one directory found under the plugins root.
type Plugin struct {
	Manifest  Manifest
	Dir       string
	Status    Status
	Error     string
	Pages     []Page
	Injection *Injection
}

type pageRef struct {
	plugin int
	page   int
}

type hookBinding struct {
	pluginID string
	url      string
	host     string
	secret   string
	events   map[string]bool
}

func (b hookBinding) matches(eventType string) bool {
	return b.events["*"] || b.events[eventType]
}

// Registry is the loaded snapshot of a plugins directory. It is read-only
// after Load: changes on disk are picked up on the next server start.
type Registry struct {
	dir        string
	plugins    []Plugin
	byID       map[string]int
	byPath     map[string]pageRef
	hooks      []hookBinding
	injections []Injection

	svcMu    sync.Mutex
	services *ServiceManager
}

// Load scans dir for plugin subdirectories containing plugin.json. A missing
// directory is not an error: it yields an empty registry. One broken plugin
// never blocks the others or the server; it is recorded with StatusInvalid.
func Load(dir string) *Registry {
	r := &Registry{
		dir:    dir,
		byID:   make(map[string]int),
		byPath: make(map[string]pageRef),
	}
	if dir == "" {
		return r
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("[plugins] cannot read %s: %v", dir, err)
		}
		return r
	}
	for _, entry := range entries {
		// Symlinked directories are skipped rather than followed: the manifest
		// trust boundary is the directory tree the administrator owns. The
		// server's own .data directory is skipped too.
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		r.loadDir(filepath.Join(dir, entry.Name()), entry.Name())
	}
	if loaded := r.Count(); loaded > 0 {
		log.Printf("[plugins] loaded %d plugin(s) from %s", loaded, dir)
	}
	return r
}

func (r *Registry) loadDir(dir, dirName string) {
	raw, err := os.ReadFile(filepath.Join(dir, ManifestFileName))
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		r.reject(dir, dirName, Manifest{}, fmt.Errorf("read %s: %v", ManifestFileName, err))
		return
	}
	m, err := decodeManifest(raw)
	if err != nil {
		r.reject(dir, dirName, Manifest{}, fmt.Errorf("decode %s: %v", ManifestFileName, err))
		return
	}
	if err := validateManifest(&m); err != nil {
		r.reject(dir, dirName, m, err)
		return
	}
	if _, exists := r.byID[m.ID]; exists {
		r.reject(dir, dirName, m, fmt.Errorf("duplicate id %q (first directory wins)", m.ID))
		return
	}
	if !m.isEnabled() {
		r.plugins = append(r.plugins, Plugin{Manifest: m, Dir: dir, Status: StatusDisabled})
		r.byID[m.ID] = len(r.plugins) - 1
		return
	}
	pages, err := resolvePages(&m, dir)
	if err != nil {
		r.reject(dir, dirName, m, err)
		return
	}
	var injection *Injection
	if m.Inject != nil {
		injection, err = resolveInjection(&m, dir)
		if err != nil {
			r.reject(dir, dirName, m, err)
			return
		}
	}
	if m.Service != nil && len(m.Service.Command) > 0 {
		if err := checkServiceWorkdir(m.Service, dir); err != nil {
			r.reject(dir, dirName, m, err)
			return
		}
	}
	index := len(r.plugins)
	r.plugins = append(r.plugins, Plugin{Manifest: m, Dir: dir, Status: StatusLoaded, Pages: pages, Injection: injection})
	r.byID[m.ID] = index
	for pi, pg := range pages {
		r.byPath[pg.Path] = pageRef{plugin: index, page: pi}
	}
	if injection != nil {
		r.injections = append(r.injections, *injection)
	}
	if m.Hooks != nil {
		events := make(map[string]bool, len(m.Hooks.Events))
		for _, ev := range m.Hooks.Events {
			events[ev] = true
		}
		host := m.Hooks.URL
		if u, err := urlHost(m.Hooks.URL); err == nil {
			host = u
		}
		r.hooks = append(r.hooks, hookBinding{
			pluginID: m.ID,
			url:      m.Hooks.URL,
			host:     host,
			secret:   m.Hooks.Secret,
			events:   events,
		})
	}
	log.Printf("[plugins] loaded %s@%s (%d page(s))", m.ID, m.Version, len(pages))
}

func (r *Registry) reject(dir, dirName string, m Manifest, err error) {
	if m.ID == "" {
		m.ID = dirName
	}
	log.Printf("[plugins] %s rejected: %v", m.ID, err)
	r.plugins = append(r.plugins, Plugin{
		Manifest: m,
		Dir:      dir,
		Status:   StatusInvalid,
		Error:    err.Error(),
	})
	if _, exists := r.byID[m.ID]; !exists {
		r.byID[m.ID] = len(r.plugins) - 1
	}
}

func decodeManifest(raw []byte) (Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return Manifest{}, errors.New("unexpected trailing data after the manifest object")
	}
	return m, nil
}

func resolvePages(m *Manifest, dir string) ([]Page, error) {
	pages := make([]Page, 0, len(m.Pages))
	for _, pm := range m.Pages {
		body, err := readFragment(dir, pm.Body)
		if err != nil {
			return nil, fmt.Errorf("page %s: body %s: %w", pm.Slug, pm.Body, err)
		}
		for _, ref := range pm.Styles {
			if err := checkAsset(dir, ref, ".css"); err != nil {
				return nil, fmt.Errorf("page %s: style %s: %w", pm.Slug, ref, err)
			}
		}
		for _, ref := range pm.Scripts {
			if err := checkAsset(dir, ref, ".js"); err != nil {
				return nil, fmt.Errorf("page %s: script %s: %w", pm.Slug, ref, err)
			}
		}
		pages = append(pages, Page{
			PluginID:      m.ID,
			PluginName:    m.Name,
			PluginVersion: m.Version,
			PluginDir:     dir,
			Slug:          pm.Slug,
			Title:         strings.TrimSpace(pm.Title),
			Icon:          pm.Icon,
			NavSection:    pm.NavSection,
			Section:       pm.Section,
			Permission:    pm.Permission,
			Path:          PagePath(m.ID, pm.Slug),
			ActivePage:    ActivePage(m.ID, pm.Slug),
			Body:          body,
			Styles:        append([]string(nil), pm.Styles...),
			Scripts:       append([]string(nil), pm.Scripts...),
		})
	}
	return pages, nil
}

func readFragment(dir, ref string) (string, error) {
	full, err := SafeJoin(dir, ref)
	if err != nil {
		return "", err
	}
	if err := checkFile(full, ".html", MaxBodyBytes); err != nil {
		return "", err
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return "", fmt.Errorf("read: %w", err)
	}
	return string(raw), nil
}

func resolveInjection(m *Manifest, dir string) (*Injection, error) {
	inj := &Injection{
		PluginID:      m.ID,
		PluginName:    m.Name,
		PluginVersion: m.Version,
		Section:       m.Inject.Section,
		Permission:    m.Inject.Permission,
		Styles:        append([]string(nil), m.Inject.Styles...),
		Scripts:       append([]string(nil), m.Inject.Scripts...),
	}
	for _, ref := range inj.Styles {
		if err := checkAsset(dir, ref, ".css"); err != nil {
			return nil, fmt.Errorf("inject style %s: %w", ref, err)
		}
	}
	for _, ref := range inj.Scripts {
		if err := checkAsset(dir, ref, ".js"); err != nil {
			return nil, fmt.Errorf("inject script %s: %w", ref, err)
		}
	}
	for _, sm := range m.Inject.Slots {
		body, err := readFragment(dir, sm.Body)
		if err != nil {
			return nil, fmt.Errorf("inject slot %s: body %s: %w", sm.Name, sm.Body, err)
		}
		inj.Slots = append(inj.Slots, Slot{
			PluginID:   m.ID,
			PluginName: m.Name,
			Name:       sm.Name,
			Section:    sm.Section,
			Permission: sm.Permission,
			Body:       body,
		})
	}
	for _, tm := range m.Inject.SettingsTabs {
		body, err := readFragment(dir, tm.Body)
		if err != nil {
			return nil, fmt.Errorf("inject settings tab %s: body %s: %w", tm.ID, tm.Body, err)
		}
		inj.SettingsTabs = append(inj.SettingsTabs, SettingsTab{
			PluginID:   m.ID,
			PluginName: m.Name,
			ID:         tm.ID,
			Title:      strings.TrimSpace(tm.Title),
			Icon:       tm.Icon,
			Section:    tm.Section,
			Permission: tm.Permission,
			Body:       body,
		})
	}
	return inj, nil
}

func checkServiceWorkdir(svc *ServiceManifest, dir string) error {
	if svc.Workdir == "" || svc.Workdir == "." {
		return nil
	}
	full, err := SafeJoin(dir, svc.Workdir)
	if err != nil {
		return fmt.Errorf("service.workdir: %w", err)
	}
	info, err := os.Stat(full)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("service.workdir %q is not a directory in the plugin directory", svc.Workdir)
	}
	return nil
}

func checkAsset(dir, ref, ext string) error {
	full, err := SafeJoin(dir, ref)
	if err != nil {
		return err
	}
	return checkFile(full, ext, MaxAssetBytes)
}

func checkFile(full, ext string, max int64) error {
	if !strings.EqualFold(filepath.Ext(full), ext) {
		return fmt.Errorf("must have the %s extension", ext)
	}
	info, err := os.Stat(full)
	if err != nil {
		return errors.New("file not found")
	}
	if !info.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	if info.Size() > max {
		return fmt.Errorf("file is larger than %d bytes", max)
	}
	return nil
}

// Count returns the number of loaded plugins.
func (r *Registry) Count() int {
	n := 0
	for _, p := range r.plugins {
		if p.Status == StatusLoaded {
			n++
		}
	}
	return n
}

// Dir returns the scanned plugins root (empty when the feature is unconfigured).
func (r *Registry) Dir() string { return r.dir }

// Plugins returns every directory outcome, loaded first. The slice is a copy:
// callers cannot mutate the registry.
func (r *Registry) Plugins() []Plugin {
	out := make([]Plugin, len(r.plugins))
	copy(out, r.plugins)
	return out
}

// Plugin returns a loaded plugin by id.
func (r *Registry) Plugin(id string) (Plugin, bool) {
	idx, ok := r.byID[id]
	if !ok {
		return Plugin{}, false
	}
	p := r.plugins[idx]
	if p.Status != StatusLoaded {
		return Plugin{}, false
	}
	return p, true
}

// Page returns the loaded page mounted at path (for example /plugins/demo).
func (r *Registry) Page(path string) (Page, bool) {
	ref, ok := r.byPath[path]
	if !ok {
		return Page{}, false
	}
	return r.plugins[ref.plugin].Pages[ref.page], true
}

// NavPages returns loaded pages that asked for a sidebar entry.
func (r *Registry) NavPages() []Page {
	var out []Page
	for _, p := range r.plugins {
		if p.Status != StatusLoaded {
			continue
		}
		for _, pg := range p.Pages {
			if pg.NavSection != "" {
				out = append(out, pg)
			}
		}
	}
	return out
}

// Injections returns the resolved UI injections of all loaded plugins.
func (r *Registry) Injections() []Injection {
	return append([]Injection(nil), r.injections...)
}
