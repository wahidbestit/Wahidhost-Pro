package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Project struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	RootPath     string `json:"rootPath"`
	Kind         string `json:"kind"` // static|php|laravel|node|go|django|flask|fastapi|proxy|custom
	Command      string `json:"command"`
	Domain       string `json:"domain"`
	Alias        string `json:"alias"`
	InternalPort int    `json:"internalPort"`
	IsDefault    bool   `json:"isDefault"`
	AutoStart    bool   `json:"autoStart"`
	SPA          bool   `json:"spa"`
	PublicURL    string `json:"publicUrl,omitempty"` // URL publik tetap (opsional, diisi pengguna)
	CreatedAt    string `json:"createdAt,omitempty"`
}

type Settings struct {
	GatewayPort        int    `json:"gatewayPort"`
	AutoStart          bool   `json:"autoStart"`
	MultiTunnel        bool   `json:"multiTunnel"`
	TunnelMode         string `json:"tunnelMode"` // quick | named | off
	NamedDomain        string `json:"namedDomain"`
	NamedTunnelID      string `json:"namedTunnelId,omitempty"`
	Theme              string `json:"theme"` // auto | dark | light
	PortalTitle        string `json:"portalTitle"`
	PortalPasswordHash string `json:"portalPasswordHash,omitempty"`
	PortalPasswordSalt string `json:"portalPasswordSalt,omitempty"`
}

type Config struct {
	Version        int       `json:"version"`
	Projects       []Project `json:"projects"`
	Settings       Settings  `json:"settings"`
	TokenEncrypted string    `json:"cloudflareTokenEnc,omitempty"`
	TokenHint      string    `json:"cloudflareTokenHint,omitempty"`
}

func defaultConfig() *Config {
	return &Config{
		Version:  3,
		Projects: []Project{},
		Settings: Settings{
			GatewayPort: 8000,
			AutoStart:   true,
			MultiTunnel: true,
			TunnelMode:  "quick",
			Theme:       "auto",
			PortalTitle: "WahidHost Pro",
		},
	}
}

type configStore struct {
	mu   sync.Mutex
	dir  string
	path string
	cfg  *Config
}

func newConfigStore(dir string) (*configStore, error) {
	if err := os.MkdirAll(filepath.Join(dir, "backups"), 0o700); err != nil {
		return nil, err
	}
	s := &configStore{dir: dir, path: filepath.Join(dir, "config.json"), cfg: defaultConfig()}
	data, err := os.ReadFile(s.path)
	if err == nil {
		var c Config
		if json.Unmarshal(data, &c) == nil && c.Version > 0 {
			s.cfg = &c
			s.normalizeLocked()
		} else {
			// Config rusak: jangan ditimpa diam-diam, simpan salinannya.
			_ = os.WriteFile(filepath.Join(dir, "config-rusak-"+time.Now().Format("20060102-150405")+".json"), data, 0o600)
		}
	}
	return s, nil
}

func (s *configStore) normalizeLocked() {
	if s.cfg.Projects == nil {
		s.cfg.Projects = []Project{}
	}
	if s.cfg.Settings.GatewayPort <= 0 || s.cfg.Settings.GatewayPort > 65535 {
		s.cfg.Settings.GatewayPort = 8000
	}
	if s.cfg.Settings.TunnelMode == "" {
		s.cfg.Settings.TunnelMode = "quick"
	}
	if s.cfg.Settings.PortalTitle == "" {
		s.cfg.Settings.PortalTitle = "WahidHost Pro"
	}
	s.cfg.Version = 3
}

// snapshot membuat salinan config saat ini di backups/ (maks 30).
func (s *configStore) snapshotLocked() {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	name := "config-" + time.Now().Format("20060102-150405.000") + ".json"
	_ = os.WriteFile(filepath.Join(s.dir, "backups", name), data, 0o600)
	entries, _ := os.ReadDir(filepath.Join(s.dir, "backups"))
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "config-") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for len(names) > 30 {
		_ = os.Remove(filepath.Join(s.dir, "backups", names[0]))
		names = names[1:]
	}
}

// saveLocked menulis config secara atomik + backup sebelumnya.
func (s *configStore) saveLocked() error {
	s.normalizeLocked()
	data, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(s.path); err == nil && string(old) == string(data) {
		return nil
	}
	s.snapshotLocked()
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *configStore) get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := *s.cfg
	c.Projects = append([]Project(nil), s.cfg.Projects...)
	return c
}

func (s *configStore) update(fn func(*Config) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := fn(s.cfg); err != nil {
		return err
	}
	return s.saveLocked()
}

func (s *configStore) project(id string) (Project, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.cfg.Projects {
		if p.ID == id {
			return p, true
		}
	}
	return Project{}, false
}

func (s *configStore) backups() []map[string]any {
	entries, _ := os.ReadDir(filepath.Join(s.dir, "backups"))
	var out []map[string]any
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "config-") {
			continue
		}
		info, _ := e.Info()
		var size int64
		var mod string
		if info != nil {
			size = info.Size()
			mod = info.ModTime().Format("2006-01-02 15:04:05")
		}
		out = append(out, map[string]any{"name": e.Name(), "size": size, "time": mod})
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["name"].(string) > out[j]["name"].(string) })
	if out == nil {
		out = []map[string]any{}
	}
	return out
}

func (s *configStore) restoreBackup(name string) error {
	if filepath.Base(name) != name || !strings.HasPrefix(name, "config-") {
		return fmt.Errorf("nama backup tidak valid")
	}
	data, err := os.ReadFile(filepath.Join(s.dir, "backups", name))
	if err != nil {
		return err
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return fmt.Errorf("file backup rusak: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshotLocked()
	s.cfg = &c
	return s.saveLocked()
}

func (s *configStore) createBackup() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Paksa snapshot walau config belum berubah: tulis dulu lalu snapshot.
	if err := s.saveLocked(); err != nil {
		return err
	}
	s.snapshotLocked()
	return nil
}

// validateProject memeriksa proyek terhadap daftar yang ada (excludeID untuk edit).
func validateProject(p *Project, all []Project, excludeID string) error {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return fmt.Errorf("nama proyek wajib diisi")
	}
	if p.Kind == "" {
		p.Kind = "custom"
	}
	p.Alias = slugify(p.Alias)
	if p.Alias == "" {
		p.Alias = slugify(p.Name)
	}
	if p.Alias == "" {
		return fmt.Errorf("alias tidak valid, isi alias huruf/angka")
	}
	if p.Alias == "api" || strings.HasPrefix(p.Alias, "__") {
		return fmt.Errorf("alias %q dipakai sistem, pilih alias lain", p.Alias)
	}
	p.Domain = normalizeDomain(p.Domain)
	if !validDomain(p.Domain) {
		return fmt.Errorf("domain %q tidak valid", p.Domain)
	}
	if p.InternalPort < 0 || p.InternalPort > 65535 {
		return fmt.Errorf("port internal harus 0-65535")
	}
	if p.Kind != "proxy" && strings.TrimSpace(p.RootPath) == "" {
		return fmt.Errorf("folder proyek wajib diisi")
	}
	if p.Kind == "proxy" && p.InternalPort == 0 {
		return fmt.Errorf("proyek proxy wajib mengisi port internal aplikasi yang sudah jalan")
	}
	for _, o := range all {
		if o.ID == excludeID {
			continue
		}
		if o.Alias == p.Alias {
			return fmt.Errorf("alias %q sudah dipakai proyek %q", p.Alias, o.Name)
		}
		if p.Domain != "" && o.Domain == p.Domain {
			return fmt.Errorf("domain %q sudah dipakai proyek %q", p.Domain, o.Name)
		}
	}
	return nil
}

// ---------- impor config lama WinHost ----------

type legacyResult struct {
	Exists   bool      `json:"exists"`
	Path     string    `json:"path"`
	Projects []Project `json:"projects"`
	Count    int       `json:"count"`
	Error    string    `json:"error,omitempty"`
}

func strField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func intField(m map[string]any, keys ...string) int {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return int(v)
		case string:
			var n int
			_, _ = fmt.Sscanf(v, "%d", &n)
			if n != 0 {
				return n
			}
		}
	}
	return 0
}

func boolField(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := m[k].(bool); ok {
			return v
		}
	}
	return false
}

// parseLegacyConfig membaca config.json WinHost lama secara fleksibel
// (nama field bisa berbeda antar versi). Token lama TIDAK diimpor.
func parseLegacyConfig(path string) legacyResult {
	res := legacyResult{Path: path, Projects: []Project{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return res
	}
	res.Exists = true
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		res.Error = "config lama tidak terbaca: " + err.Error()
		return res
	}
	var list []any
	for _, key := range []string{"projects", "sites", "project_list", "site_list"} {
		if v, ok := root[key].([]any); ok {
			list = v
			break
		}
	}
	// Bentuk lain: {"sites": {"id": {...}}}
	if list == nil {
		for _, key := range []string{"projects", "sites"} {
			if m, ok := root[key].(map[string]any); ok {
				for _, v := range m {
					list = append(list, v)
				}
			}
		}
	}
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		p := Project{
			ID:           newID(),
			Name:         strField(m, "name", "title", "nama"),
			RootPath:     strField(m, "root_path", "rootPath", "path", "folder", "directory", "root"),
			Kind:         strings.ToLower(strField(m, "kind", "type", "jenis")),
			Command:      strField(m, "command", "cmd", "start_command"),
			Domain:       normalizeDomain(strField(m, "domain", "hostname", "host")),
			Alias:        slugify(strField(m, "alias", "slug")),
			InternalPort: intField(m, "internal_port", "internalPort", "port"),
			IsDefault:    boolField(m, "is_default", "isDefault", "default"),
			AutoStart:    boolField(m, "auto_start", "autoStart", "autostart"),
			PublicURL:    strField(m, "public_url", "publicUrl"),
		}
		if p.Name == "" {
			p.Name = "Proyek Impor"
		}
		if p.Kind == "" {
			p.Kind = "custom"
		}
		if p.Alias == "" {
			p.Alias = slugify(p.Name)
		}
		res.Projects = append(res.Projects, p)
	}
	res.Count = len(res.Projects)
	return res
}
