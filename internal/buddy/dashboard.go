package buddy

import (
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type dashboardData struct {
	Login            string
	NodeName         string
	UserDir          string
	BaseURL          string
	ExampleRepoURL   string
	UsedText         string
	QuotaText        string
	RemainingText    string
	QuotaPercent     int
	QuotaUnlimited   bool
	AppendOnly       bool
	RepositoryDelete bool
	Repos            []repoSummary
}

type repoSummary struct {
	Name         string
	URL          string
	SizeText     string
	Snapshots    int
	Packs        int
	Indexes      int
	Locks        int
	Keys         int
	LastModified string
}

type repoStats struct {
	size         int64
	snapshots    int
	packs        int
	indexes      int
	locks        int
	keys         int
	lastModified time.Time
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request, user currentUser) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		methodNotAllowed(w, http.MethodGet, http.MethodHead)
		return
	}

	userRoot, err := s.userRoot(user)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	used, err := s.usage(userRoot)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	repos, err := s.repositorySummaries(userRoot, requestBaseURL(r))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	baseURL := requestBaseURL(r)
	data := dashboardData{
		Login:            user.Login,
		NodeName:         user.Identity.NodeName,
		UserDir:          user.UserDir,
		BaseURL:          baseURL,
		ExampleRepoURL:   "rest:" + strings.TrimRight(baseURL, "/") + "/laptop",
		UsedText:         formatBytes(used),
		QuotaText:        formatBytes(user.Policy.QuotaBytes),
		RemainingText:    remainingText(used, user.Policy.QuotaBytes),
		QuotaPercent:     quotaPercent(used, user.Policy.QuotaBytes),
		QuotaUnlimited:   user.Policy.QuotaBytes < 0,
		AppendOnly:       s.appendOnly,
		RepositoryDelete: s.allowRepositoryDelete && !s.appendOnly,
		Repos:            repos,
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	if err := dashboardTemplate.Execute(w, data); err != nil {
		s.logger.Printf("dashboard template: %v", err)
	}
}

func (s *Server) repositorySummaries(userRoot, baseURL string) ([]repoSummary, error) {
	repos := []repoSummary{}
	err := filepath.WalkDir(userRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == userRoot {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if !isRepositoryDir(path) {
			return nil
		}

		rel, err := filepath.Rel(userRoot, path)
		if err != nil {
			return err
		}
		stats, err := scanRepoStats(path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		urlPath := "/" + name
		if name == "_root" {
			name = "/"
			urlPath = ""
		}
		repos = append(repos, repoSummary{
			Name:         name,
			URL:          "rest:" + strings.TrimRight(baseURL, "/") + urlPath,
			SizeText:     formatBytes(stats.size),
			Snapshots:    stats.snapshots,
			Packs:        stats.packs,
			Indexes:      stats.indexes,
			Locks:        stats.locks,
			Keys:         stats.keys,
			LastModified: formatTime(stats.lastModified),
		})
		return filepath.SkipDir
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(repos, func(i, j int) bool {
		return repos[i].Name < repos[j].Name
	})
	return repos, nil
}

func isRepositoryDir(path string) bool {
	if _, err := os.Stat(filepath.Join(path, "config")); err == nil {
		return true
	}
	for _, name := range []string{"data", "keys", "locks", "snapshots", "index"} {
		st, err := os.Stat(filepath.Join(path, name))
		if err != nil || !st.IsDir() {
			return false
		}
	}
	return true
}

func scanRepoStats(repoRoot string) (repoStats, error) {
	var stats repoStats
	err := filepath.WalkDir(repoRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(name, ".") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		stats.size += info.Size()
		if info.ModTime().After(stats.lastModified) {
			stats.lastModified = info.ModTime()
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			return err
		}
		top := strings.Split(filepath.ToSlash(rel), "/")[0]
		switch top {
		case "data":
			stats.packs++
		case "snapshots":
			stats.snapshots++
		case "index":
			stats.indexes++
		case "locks":
			stats.locks++
		case "keys":
			stats.keys++
		}
		return nil
	})
	return stats, err
}

func requestBaseURL(r *http.Request) string {
	scheme := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
	if scheme == "" {
		if r.TLS != nil {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}
	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = r.Host
	}
	return scheme + "://" + host
}

func quotaPercent(used, quota int64) int {
	if quota < 0 {
		return 0
	}
	if quota == 0 {
		if used > 0 {
			return 100
		}
		return 0
	}
	pct := int((used * 100) / quota)
	if pct > 100 {
		return 100
	}
	return pct
}

func remainingText(used, quota int64) string {
	if quota < 0 {
		return "Unlimited"
	}
	remaining := quota - used
	if remaining < 0 {
		remaining = 0
	}
	return formatBytes(remaining)
}

func formatBytes(size int64) string {
	if size < 0 {
		return "Unlimited"
	}
	const unit = 1024
	if size < unit {
		return strconv.FormatInt(size, 10) + " B"
	}
	value := float64(size)
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB"}
	for _, suffix := range units {
		value = value / unit
		if value < unit {
			return strconv.FormatFloat(value, 'f', 1, 64) + " " + suffix
		}
	}
	return strconv.FormatFloat(value, 'f', 1, 64) + " EiB"
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04")
}

var dashboardTemplate = template.Must(template.New("dashboard").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>ts-restic-buddy</title>
<style>
:root {
  color-scheme: light;
  --bg: #f4f6f5;
  --panel: #ffffff;
  --text: #17211f;
  --muted: #60706b;
  --line: #d8dfdc;
  --accent: #1d6f5f;
  --accent-2: #315f8f;
  --warn: #8d5d13;
}
* { box-sizing: border-box; }
body {
  margin: 0;
  background: var(--bg);
  color: var(--text);
  font: 14px/1.45 -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
}
main {
  max-width: 1120px;
  margin: 0 auto;
  padding: 28px 18px 40px;
}
header {
  display: flex;
  justify-content: space-between;
  gap: 18px;
  align-items: flex-start;
  margin-bottom: 18px;
}
h1 {
  margin: 0;
  font-size: 24px;
  font-weight: 700;
  letter-spacing: 0;
}
.subtitle {
  margin-top: 4px;
  color: var(--muted);
}
.actions {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
  justify-content: flex-end;
}
a.button {
  display: inline-flex;
  align-items: center;
  min-height: 34px;
  padding: 0 12px;
  border: 1px solid var(--line);
  border-radius: 6px;
  background: var(--panel);
  color: var(--text);
  text-decoration: none;
  font-weight: 600;
}
.grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 12px;
}
.panel {
  background: var(--panel);
  border: 1px solid var(--line);
  border-radius: 8px;
  padding: 16px;
}
.metric-label {
  color: var(--muted);
  font-size: 12px;
  text-transform: uppercase;
  letter-spacing: .04em;
}
.metric-value {
  margin-top: 7px;
  font-size: 20px;
  font-weight: 700;
  overflow-wrap: anywhere;
}
.metric-note {
  margin-top: 5px;
  color: var(--muted);
  font-size: 13px;
}
.bar {
  height: 9px;
  margin-top: 12px;
  overflow: hidden;
  border-radius: 999px;
  background: #e7ecea;
}
.bar span {
  display: block;
  height: 100%;
  width: var(--pct);
  background: var(--accent);
}
.stack {
  display: grid;
  gap: 12px;
  margin-top: 12px;
}
.kv {
  display: grid;
  grid-template-columns: 160px minmax(0, 1fr);
  gap: 8px;
  padding: 9px 0;
  border-bottom: 1px solid var(--line);
}
.kv:last-child { border-bottom: 0; }
.key { color: var(--muted); }
.value { overflow-wrap: anywhere; }
code {
  padding: 2px 5px;
  border-radius: 5px;
  background: #edf1ef;
  color: #122420;
  font: 13px/1.4 ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
}
table {
  width: 100%;
  border-collapse: collapse;
}
th, td {
  padding: 10px 8px;
  border-bottom: 1px solid var(--line);
  text-align: left;
  vertical-align: top;
}
th {
  color: var(--muted);
  font-size: 12px;
  font-weight: 700;
  text-transform: uppercase;
  letter-spacing: .04em;
}
h2 {
  margin: 0;
  font-size: 17px;
}
td.num { text-align: right; white-space: nowrap; }
.empty {
  padding: 24px 0 4px;
  color: var(--muted);
}
.badge {
  display: inline-flex;
  align-items: center;
  min-height: 24px;
  padding: 0 9px;
  border-radius: 999px;
  background: #e8f1ee;
  color: var(--accent);
  font-weight: 700;
}
.badge.warn {
  background: #f7eddb;
  color: var(--warn);
}
@media (max-width: 820px) {
  header { display: block; }
  .actions { justify-content: flex-start; margin-top: 14px; }
  .grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .kv { grid-template-columns: 1fr; }
  table { display: block; overflow-x: auto; }
}
@media (max-width: 520px) {
  main { padding: 20px 12px 32px; }
  .grid { grid-template-columns: 1fr; }
}
</style>
</head>
<body>
<main>
  <header>
    <div>
      <h1>ts-restic-buddy</h1>
      <div class="subtitle">{{.Login}}</div>
    </div>
    <nav class="actions" aria-label="Dashboard links">
      <a class="button" href="/-/whoami">JSON</a>
      <a class="button" href="/-/healthz">Health</a>
    </nav>
  </header>

  <section class="grid" aria-label="Status summary">
    <div class="panel">
      <div class="metric-label">Used</div>
      <div class="metric-value">{{.UsedText}}</div>
      <div class="metric-note">Remaining: {{.RemainingText}}</div>
      {{if not .QuotaUnlimited}}<div class="bar" aria-label="Quota usage"><span style="--pct: {{.QuotaPercent}}%;"></span></div>{{end}}
    </div>
    <div class="panel">
      <div class="metric-label">Quota</div>
      <div class="metric-value">{{.QuotaText}}</div>
      <div class="metric-note">{{if .QuotaUnlimited}}No server-side cap{{else}}{{.QuotaPercent}}% used{{end}}</div>
    </div>
    <div class="panel">
      <div class="metric-label">Append Only</div>
      <div class="metric-value"><span class="badge">{{if .AppendOnly}}On{{else}}Off{{end}}</span></div>
      <div class="metric-note">Repository delete: {{if .RepositoryDelete}}enabled{{else}}disabled{{end}}</div>
    </div>
    <div class="panel">
      <div class="metric-label">Repositories</div>
      <div class="metric-value">{{len .Repos}}</div>
      <div class="metric-note">{{.UserDir}}</div>
    </div>
  </section>

  <section class="panel stack" aria-label="Connection details">
    <div class="kv"><div class="key">Base URL</div><div class="value"><code>{{.BaseURL}}</code></div></div>
    <div class="kv"><div class="key">New Repository</div><div class="value"><code>{{.ExampleRepoURL}}</code></div></div>
    {{if .NodeName}}<div class="kv"><div class="key">Tailscale Node</div><div class="value">{{.NodeName}}</div></div>{{end}}
  </section>

  <section class="panel stack" aria-label="Repositories">
    <h2>Repositories</h2>
    {{if .Repos}}
    <table>
      <thead>
        <tr>
          <th>Name</th>
          <th>Repository URL</th>
          <th class="num">Size</th>
          <th class="num">Snapshots</th>
          <th class="num">Packs</th>
          <th class="num">Locks</th>
          <th>Modified</th>
        </tr>
      </thead>
      <tbody>
        {{range .Repos}}
        <tr>
          <td>{{.Name}}</td>
          <td><code>{{.URL}}</code></td>
          <td class="num">{{.SizeText}}</td>
          <td class="num">{{.Snapshots}}</td>
          <td class="num">{{.Packs}}</td>
          <td class="num">{{.Locks}}</td>
          <td>{{.LastModified}}</td>
        </tr>
        {{end}}
      </tbody>
    </table>
    {{else}}
    <div class="empty">No repositories yet.</div>
    {{end}}
  </section>
</main>
</body>
</html>
`))
