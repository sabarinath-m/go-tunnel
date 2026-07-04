package client

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/sabarinath/gotunnel/internal/protocol"
)

// inspectorRecord tracks one tunneled request on the client side so
// the dashboard at localhost:4040 can display it.
type inspectorRecord struct {
	protocol.InspectorEntry
	Port int `json:"port"`
}

// Inspector runs the local request dashboard. It:
//   - Stores recent request records in memory.
//   - Serves an HTML dashboard at localhost:4040.
//   - Serves a JSON feed at localhost:4040/entries (polled by the page).
type Inspector struct {
	mu         sync.RWMutex
	records    []inspectorRecord
	tunnelURLs map[int]string // port → public URL
}

// NewInspector creates an Inspector that tracks tunnels for the given ports.
func NewInspector(ports []int) *Inspector {
	urls := make(map[int]string, len(ports))
	for _, p := range ports {
		urls[p] = fmt.Sprintf("(connecting on port %d…)", p)
	}
	return &Inspector{tunnelURLs: urls}
}

// SetTunnelURL records the public URL for a port once the server assigns it.
// This is shown at the top of the dashboard.
func (ins *Inspector) SetTunnelURL(port int, url string) {
	ins.mu.Lock()
	defer ins.mu.Unlock()
	ins.tunnelURLs[port] = url
}

// Record adds a new in-flight request to the inspector log.
func (ins *Inspector) Record(req protocol.RequestMessage, port int) {
	ins.mu.Lock()
	defer ins.mu.Unlock()
	rec := inspectorRecord{
		InspectorEntry: protocol.InspectorEntry{
			ID:        req.ID,
			Method:    req.Method,
			Path:      req.Path,
			Status:    -1, // not yet known
			StartedAt: time.Now().UnixMilli(),
		},
		Port: port,
	}
	ins.records = append([]inspectorRecord{rec}, ins.records...)
	if len(ins.records) > 200 {
		ins.records = ins.records[:200]
	}
}

// UpdateStatus fills in the HTTP status once the local app responds.
func (ins *Inspector) UpdateStatus(id string, status int) {
	ins.mu.Lock()
	defer ins.mu.Unlock()
	for i := range ins.records {
		if ins.records[i].ID == id {
			ins.records[i].Status = status
			ins.records[i].DurationMs = time.Now().UnixMilli() - ins.records[i].StartedAt
			return
		}
	}
}

// Serve starts the HTTP server on :4040. It blocks until ctx is cancelled.
func (ins *Inspector) Serve(ctx context.Context) {
	mux := http.NewServeMux()
	mux.HandleFunc("/entries", ins.handleEntries)
	mux.HandleFunc("/tunnels", ins.handleTunnels)
	mux.HandleFunc("/", ins.handleDashboard)

	srv := &http.Server{Addr: ":4040", Handler: mux}

	go func() {
		<-ctx.Done()
		_ = srv.Shutdown(context.Background())
	}()

	slog.Info("inspector dashboard", "url", "http://localhost:4040")
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		slog.Error("inspector server error", "err", err)
	}
}

// handleDashboard serves the HTML dashboard page.
func (ins *Inspector) handleDashboard(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, clientDashboardHTML)
}

// handleEntries returns the recent request records as JSON.
func (ins *Inspector) handleEntries(w http.ResponseWriter, _ *http.Request) {
	ins.mu.RLock()
	records := make([]inspectorRecord, len(ins.records))
	copy(records, ins.records)
	ins.mu.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(records); err != nil {
		slog.Error("inspector encode entries", "err", err)
	}
}

// handleTunnels returns the current tunnel URLs as JSON.
func (ins *Inspector) handleTunnels(w http.ResponseWriter, _ *http.Request) {
	ins.mu.RLock()
	urls := make(map[int]string, len(ins.tunnelURLs))
	for k, v := range ins.tunnelURLs {
		urls[k] = v
	}
	ins.mu.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	// Convert int keys to strings for JSON (JSON only allows string keys).
	out := make(map[string]string, len(urls))
	for port, url := range urls {
		out[fmt.Sprintf("%d", port)] = url
	}
	if err := json.NewEncoder(w).Encode(out); err != nil {
		slog.Error("inspector encode tunnels", "err", err)
	}
}

// clientDashboardHTML is the inspector page served to the developer.
const clientDashboardHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<title>GoTunnel Inspector</title>
<style>
  body { font-family: monospace; background: #1a1a2e; color: #eee; margin: 0; padding: 20px; }
  h1   { color: #e94560; margin-bottom: 4px; }
  #tunnels { margin: 12px 0; padding: 10px; background: #16213e; border-radius: 4px; }
  .tunnel-row { color: #98c379; }
  table { border-collapse: collapse; width: 100%; margin-top: 16px; }
  th { text-align: left; padding: 8px 12px; background: #16213e; color: #e94560; }
  td { padding: 6px 12px; border-bottom: 1px solid #222; }
  tr:hover td { background: #0f3460; }
  .GET    { color: #61afef; font-weight: bold; }
  .POST   { color: #98c379; font-weight: bold; }
  .PUT    { color: #e5c07b; font-weight: bold; }
  .DELETE { color: #e06c75; font-weight: bold; }
  .PATCH  { color: #c678dd; font-weight: bold; }
  .s2xx { color: #98c379; }
  .s3xx { color: #61afef; }
  .s4xx { color: #e5c07b; }
  .s5xx { color: #e06c75; }
  .pending { color: #666; }
</style>
</head>
<body>
<h1>GoTunnel Request Inspector</h1>
<div id="tunnels">Loading tunnel info…</div>
<table>
  <thead>
    <tr><th>Method</th><th>Path</th><th>Port</th><th>Status</th><th>Duration</th><th>Time</th></tr>
  </thead>
  <tbody id="tbody"></tbody>
</table>
<script>
function sc(s){if(s<0)return 'pending';if(s<300)return 's2xx';if(s<400)return 's3xx';if(s<500)return 's4xx';return 's5xx';}
function st(s){return s<0?'…':s;}
function row(e){
  const t=new Date(e.started_at).toLocaleTimeString();
  const d=e.duration_ms>0?e.duration_ms+' ms':'…';
  return '<tr><td class="'+e.method+'">'+e.method+'</td><td>'+e.path+'</td><td>:'+e.port+'</td><td class="'+sc(e.status)+'">'+st(e.status)+'</td><td>'+d+'</td><td>'+t+'</td></tr>';
}
async function refresh(){
  try{
    const [er,tr]=await Promise.all([fetch('/entries'),fetch('/tunnels')]);
    const entries=await er.json();
    const tunnels=await tr.json();
    document.getElementById('tbody').innerHTML=(entries||[]).map(row).join('');
    let html='<strong>Active tunnels:</strong><br>';
    for(const[port,url]of Object.entries(tunnels)){
      html+='<span class="tunnel-row">  '+url+' → localhost:'+port+'</span><br>';
    }
    document.getElementById('tunnels').innerHTML=html;
  }catch(e){}
}
refresh();
setInterval(refresh,1000);
</script>
</body>
</html>`
