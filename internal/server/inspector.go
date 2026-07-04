package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	"github.com/sabarinath/gotunnel/internal/protocol"
)

// Inspector records every tunneled request and serves a live dashboard
// at localhost:4040. The dashboard auto-refreshes using polling.
//
// It's completely optional — the tunnel works fine without it. The client
// starts it automatically so you can watch traffic in your browser.
type Inspector struct {
	// mu protects the entries slice from concurrent reads and writes.
	mu sync.RWMutex

	// entries holds the list of requests in reverse-chronological order
	// (newest first) so the dashboard shows recent traffic at the top.
	entries []protocol.InspectorEntry
}

// NewInspector creates an empty Inspector.
func NewInspector() *Inspector {
	return &Inspector{}
}

// Add records a new in-flight request. At this point we don't have a status
// or duration yet — those come in via Update once the response arrives.
func (ins *Inspector) Add(entry protocol.InspectorEntry) {
	ins.mu.Lock()
	defer ins.mu.Unlock()
	// Prepend so newest entries appear first.
	ins.entries = append([]protocol.InspectorEntry{entry}, ins.entries...)
	// Cap to 200 entries to avoid unbounded memory growth.
	if len(ins.entries) > 200 {
		ins.entries = ins.entries[:200]
	}
}

// Update fills in the status code and duration for a request once we get
// the response from the tunnel client. We find the entry by ID.
func (ins *Inspector) Update(id string, status int, durationMs int64) {
	ins.mu.Lock()
	defer ins.mu.Unlock()
	for i := range ins.entries {
		if ins.entries[i].ID == id {
			ins.entries[i].Status = status
			ins.entries[i].DurationMs = durationMs
			return
		}
	}
}

// Entries returns a snapshot of all recorded entries.
// The caller receives a copy so it can iterate safely.
func (ins *Inspector) Entries() []protocol.InspectorEntry {
	ins.mu.RLock()
	defer ins.mu.RUnlock()
	cp := make([]protocol.InspectorEntry, len(ins.entries))
	copy(cp, ins.entries)
	return cp
}

// ServeHTTP makes Inspector implement http.Handler so we can mount it
// directly on a *http.ServeMux.
//
// Routes:
//   - GET /         → HTML dashboard page
//   - GET /entries  → JSON array of entries (polled by the page)
func (ins *Inspector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/", "":
		ins.serveDashboard(w, r)
	case "/entries":
		ins.serveEntries(w, r)
	default:
		http.NotFound(w, r)
	}
}

// serveDashboard writes the HTML page. It contains a small script that
// polls /entries every second and re-renders the table.
func (ins *Inspector) serveDashboard(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, dashboardHTML)
}

// serveEntries writes the current entries as a JSON array.
// The JavaScript in the dashboard fetches this every second.
func (ins *Inspector) serveEntries(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	entries := ins.Entries()
	if err := json.NewEncoder(w).Encode(entries); err != nil {
		http.Error(w, "encoding error", http.StatusInternalServerError)
	}
}

// dashboardHTML is the complete single-page dashboard.
// It uses plain HTML/CSS/JS — no external dependencies — so it works
// offline and loads instantly.
const dashboardHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<title>GoTunnel Inspector</title>
<style>
  body { font-family: monospace; background: #1a1a2e; color: #eee; margin: 0; padding: 20px; }
  h1   { color: #e94560; margin-bottom: 4px; }
  p    { color: #aaa; margin-top: 0; font-size: 0.85em; }
  table { border-collapse: collapse; width: 100%; }
  th { text-align: left; padding: 8px 12px; background: #16213e; color: #e94560; }
  td { padding: 6px 12px; border-bottom: 1px solid #222; }
  tr:hover td { background: #0f3460; }
  .method { font-weight: bold; }
  .GET    { color: #61afef; }
  .POST   { color: #98c379; }
  .PUT    { color: #e5c07b; }
  .DELETE { color: #e06c75; }
  .PATCH  { color: #c678dd; }
  .s2xx { color: #98c379; }
  .s3xx { color: #61afef; }
  .s4xx { color: #e5c07b; }
  .s5xx { color: #e06c75; }
  .pending { color: #aaa; }
</style>
</head>
<body>
<h1>GoTunnel Request Inspector</h1>
<p>Auto-refreshes every second. Showing last 200 requests.</p>
<table>
  <thead>
    <tr>
      <th>Method</th><th>Path</th><th>Status</th><th>Duration</th><th>Time</th>
    </tr>
  </thead>
  <tbody id="tbody"></tbody>
</table>
<script>
function statusClass(s) {
  if (s < 0)   return 'pending';
  if (s < 300) return 's2xx';
  if (s < 400) return 's3xx';
  if (s < 500) return 's4xx';
  return 's5xx';
}
function statusText(s) {
  return s < 0 ? '...' : s;
}
function fmt(entry) {
  const t = new Date(entry.started_at).toLocaleTimeString();
  const dur = entry.duration_ms < 0 ? '...' : entry.duration_ms + ' ms';
  return '<tr>' +
    '<td class="method ' + entry.method + '">' + entry.method + '</td>' +
    '<td>' + entry.path + '</td>' +
    '<td class="' + statusClass(entry.status) + '">' + statusText(entry.status) + '</td>' +
    '<td>' + dur + '</td>' +
    '<td>' + t + '</td>' +
    '</tr>';
}
async function refresh() {
  try {
    const r = await fetch('/entries');
    const data = await r.json();
    document.getElementById('tbody').innerHTML = (data || []).map(fmt).join('');
  } catch(e) {}
}
refresh();
setInterval(refresh, 1000);
</script>
</body>
</html>`
