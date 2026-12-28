package diag

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const MaxEntries = 400

type Entry struct {
	Timestamp int64  `json:"ts"`
	Time      string `json:"time"`
	Source    string `json:"source"` // go | agent | router | tools | webview | kotlin | http
	Level     string `json:"level"`  // info | warn | error
	Message   string `json:"message"`
	Meta      any    `json:"meta,omitempty"`
}

type ScreenInfo struct {
	HasScreenshot  bool   `json:"has_screenshot"`
	CapturedAt     int64  `json:"captured_at,omitempty"`
	Trigger        string `json:"trigger,omitempty"`
	Bytes          int    `json:"bytes,omitempty"`
	UIBridgeURL    string `json:"ui_bridge_url,omitempty"`
	UIForeground   bool   `json:"ui_foreground"`
	UpdatedAt      int64  `json:"ui_updated_at,omitempty"`
}

type UIState struct {
	Title         string   `json:"title,omitempty"`
	SessionID     string   `json:"session_id,omitempty"`
	Model         string   `json:"model,omitempty"`
	Streaming     bool     `json:"streaming"`
	OpenDialogs   []string `json:"open_dialogs,omitempty"`
	Viewport      string   `json:"viewport,omitempty"`
	AttachedCount int      `json:"attached_count"`
	Pills         []string `json:"pills,omitempty"`
	LastError     string   `json:"last_error,omitempty"`
	VisibleTail   []string `json:"visible_tail,omitempty"`
	UpdatedAt     int64    `json:"updated_at"`
}

type Hub struct {
	mu          sync.RWMutex
	dataDir     string
	entries     []Entry
	uiState     UIState
	uiBridgeURL string
	uiFG        bool
	uiUpdatedAt int64
	screenAt    int64
	screenTrig  string
	screenBytes int
}

func NewHub(dataDir string) *Hub {
	h := &Hub{dataDir: dataDir}
	if dataDir != "" {
		if st, err := os.Stat(h.ScreenPath()); err == nil && st.Size() > 0 {
			h.screenAt = st.ModTime().Unix()
			h.screenBytes = int(st.Size())
			h.screenTrig = "disk"
		}
		// Background offline snapshot writer: keeps live_logs.json and diag_snapshot.json fresh on disk so the phone shell (no curl/wget) can read diagnostics without HTTP endpoints. Ticks every 2 seconds; failures are silent by design.
		go func() {
			t := time.NewTicker(2 * time.Second)
			defer t.Stop()
			h.WriteLiveSnapshot() // immediate first write so files exist right after startup
			for range t.C {
				h.WriteLiveSnapshot()
			}
		}()
	}
	return h
}

func (h *Hub) ScreenPath() string {
	if h.dataDir == "" {
		return ""
	}
	return filepath.Join(h.dataDir, "diag_screen.png")
}

func (h *Hub) Log(source, level, message string, meta any) {
	if h == nil {
		return
	}
	now := time.Now()
	if len(message) > 2000 {
		message = message[:2000] + "..."
	}
	ent := Entry{
		Timestamp: now.Unix(),
		Time:      now.Format("15:04:05"),
		Source:    strings.TrimSpace(source),
		Level:     strings.TrimSpace(level),
		Message:   strings.TrimSpace(message),
		Meta:      meta,
	}
	if ent.Source == "" {
		ent.Source = "go"
	}
	if ent.Level == "" {
		ent.Level = "info"
	}
	fmt.Printf("[%s/%s] %s\n", ent.Source, ent.Level, ent.Message)

	h.mu.Lock()
	defer h.mu.Unlock()
	h.entries = append(h.entries, ent)
	if len(h.entries) > MaxEntries {
		h.entries = append([]Entry(nil), h.entries[len(h.entries)-MaxEntries:]...)
	}
}

func (h *Hub) Logs(limit int, source string) []Entry {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	var filtered []Entry
	for _, e := range h.entries {
		if source != "" && !strings.EqualFold(e.Source, source) {
			continue
		}
		filtered = append(filtered, e)
	}
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[len(filtered)-limit:]
	}
	out := make([]Entry, len(filtered))
	copy(out, filtered)
	return out
}

func (h *Hub) SetUIState(st UIState) {
	if h == nil {
		return
	}
	st.UpdatedAt = time.Now().Unix()
	h.mu.Lock()
	h.uiState = st
	h.mu.Unlock()
}

func (h *Hub) SetUIBridge(url string, foreground bool) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if strings.TrimSpace(url) != "" {
		h.uiBridgeURL = strings.TrimRight(strings.TrimSpace(url), "/")
	}
	h.uiFG = foreground
	h.uiUpdatedAt = time.Now().Unix()
	h.mu.Unlock()
}

func (h *Hub) SaveScreen(pngBytes []byte, trigger string) error {
	if h == nil || len(pngBytes) == 0 {
		return fmt.Errorf("empty screenshot")
	}
	if h.ScreenPath() == "" {
		return fmt.Errorf("no data dir")
	}
	if err := os.MkdirAll(h.dataDir, 0o700); err != nil {
		return err
	}
	p := h.ScreenPath()
	if err := os.WriteFile(p+".tmp", pngBytes, 0o600); err != nil {
		return err
	}
	if err := os.Rename(p+".tmp", p); err != nil {
		return err
	}
	h.mu.Lock()
	h.screenAt = time.Now().Unix()
	h.screenTrig = trigger
	h.screenBytes = len(pngBytes)
	h.mu.Unlock()
	return nil
}

// TryCaptureLive asks the active MainActivity PixelCopy bridge for a fresh PNG.
// If MainActivity is paused or unreachable, falls back cleanly to the latest cached PNG.
func (h *Hub) GetScreen() (pngBytes []byte, mode string, info ScreenInfo, err error) {
	if h == nil {
		return nil, "", ScreenInfo{}, fmt.Errorf("diag hub unavailable")
	}
	h.mu.RLock()
	bridge := h.uiBridgeURL
	h.mu.RUnlock()

	if bridge != "" {
		c := &http.Client{Timeout: 1200 * time.Millisecond}
		resp, reqErr := c.Get(bridge + "/capture")
		if reqErr == nil {
			defer resp.Body.Close()
			if resp.StatusCode == 200 {
				b, readErr := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
				if readErr == nil && bytes.HasPrefix(b, []byte("\x89PNG")) {
					_ = h.SaveScreen(b, "live_pull")
					return b, "live", h.ScreenStatus(), nil
				}
			}
		}
	}

	p := h.ScreenPath()
	if p == "" {
		return nil, "", h.ScreenStatus(), fmt.Errorf("no screenshot available")
	}
	b, readErr := os.ReadFile(p)
	if readErr != nil {
		return nil, "", h.ScreenStatus(), readErr
	}
	return b, "cached", h.ScreenStatus(), nil
}

func (h *Hub) ScreenStatus() ScreenInfo {
	if h == nil {
		return ScreenInfo{}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return ScreenInfo{
		HasScreenshot: h.screenBytes > 0,
		CapturedAt:    h.screenAt,
		Trigger:       h.screenTrig,
		Bytes:         h.screenBytes,
		UIBridgeURL:   h.uiBridgeURL,
		UIForeground:  h.uiFG,
		UpdatedAt:     h.uiUpdatedAt,
	}
}

func (h *Hub) State() (UIState, ScreenInfo) {
	if h == nil {
		return UIState{}, ScreenInfo{}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.uiState, h.ScreenStatus()
}

// LiveSnapshotPath returns the path of the offline live snapshot JSON written by WriteLiveSnapshot.
func (h *Hub) LiveSnapshotPath() string {
	if h == nil || h.dataDir == "" {
		return ""
	}
	return filepath.Join(h.dataDir, "diag_snapshot.json")
}

// LiveLogsPath returns the path of the offline live logs JSON written by WriteLiveSnapshot.
func (h *Hub) LiveLogsPath() string {
	if h == nil || h.dataDir == "" {
		return ""
	}
	return filepath.Join(h.dataDir, "live_logs.json")
}

// WriteLiveSnapshot atomically writes live_logs.json and diag_snapshot.json to dataDir so the phone shell (no curl/wget) can read diagnostics offline without HTTP endpoints. Safe to call from a background goroutine; failures are logged but never panic.
func (h *Hub) WriteLiveSnapshot() {
	if h == nil || h.dataDir == "" {
		return
	}
	h.mu.RLock()
	uiState := h.uiState
	screen := h.ScreenStatus()
	entries := make([]Entry, len(h.entries))
	copy(entries, h.entries)
	h.mu.RUnlock()

	if err := os.MkdirAll(h.dataDir, 0o700); err != nil {
		return
	}

	// live_logs.json — last N entries (capped at MaxEntries already by Log())
	logsPath := h.LiveLogsPath()
	if logsPath != "" {
		b, err := json.Marshal(map[string]any{
			"ts":   time.Now().Unix(),
			"count": len(entries),
			"logs":  entries,
		})
		if err == nil {
			tmp := logsPath + ".tmp"
			if os.WriteFile(tmp, b, 0o600) == nil && os.Rename(tmp, logsPath) == nil {
				// ok
			} else {
				_ = os.Remove(tmp)
			}
		}
	}

	// diag_snapshot.json — compact offline snapshot (no HTTP needed)
	snapPath := h.LiveSnapshotPath()
	if snapPath != "" {
		b, err := json.Marshal(map[string]any{
			"ts":          time.Now().Unix(),
			"ui_state":    uiState,
			"screen":      screen,
			"logs_count":  len(entries),
			"recent_logs": entries[maxInt(0, len(entries)-50):],
		})
		if err == nil {
			tmp := snapPath + ".tmp"
			if os.WriteFile(tmp, b, 0o600) == nil && os.Rename(tmp, snapPath) == nil {
				// ok
			} else {
				_ = os.Remove(tmp)
			}
		}
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (u UIState) MarshalCompact() string {
	b, _ := json.Marshal(u)
	return string(b)
}
