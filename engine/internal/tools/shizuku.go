package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type ShizukuStatus struct {
	Available bool   `json:"available"`
	Granted   bool   `json:"granted"`
	Bound     bool   `json:"bound"`
	UID       int    `json:"uid"`
	Detail    string `json:"detail"`
	Error     string `json:"error,omitempty"`
}

func shizukuBridgeCreds() (string, string) {
	return strings.TrimRight(strings.TrimSpace(os.Getenv("BIONICFORGE_SHIZUKU_URL")), "/"),
		strings.TrimSpace(os.Getenv("BIONICFORGE_SHIZUKU_TOKEN"))
}

func callShizukuBridge(ctx context.Context, method, path string, payload any, timeout time.Duration) ([]byte, error) {
	baseURL, tok := shizukuBridgeCreds()
	if baseURL == "" || tok == "" {
		return nil, fmt.Errorf("Shizuku bridge not active in this process")
	}
	var body io.Reader
	if payload != nil {
		b, _ := json.Marshal(payload)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Bridge-Token", tok)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c := &http.Client{Timeout: timeout}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 256*1024))
}

func GetShizukuStatus(ctx context.Context) ShizukuStatus {
	raw, err := callShizukuBridge(ctx, "GET", "/shizuku/status", nil, 3*time.Second)
	if err != nil {
		return ShizukuStatus{Detail: err.Error()}
	}
	var st ShizukuStatus
	if err := json.Unmarshal(raw, &st); err != nil {
		return ShizukuStatus{Detail: "invalid shizuku status JSON"}
	}
	return st
}

func RequestShizukuPermission(ctx context.Context) ShizukuStatus {
	raw, err := callShizukuBridge(ctx, "POST", "/shizuku/permission", map[string]any{}, 5*time.Second)
	if err != nil {
		return ShizukuStatus{Error: err.Error(), Detail: err.Error()}
	}
	var st ShizukuStatus
	_ = json.Unmarshal(raw, &st)
	return st
}

func PostAndroidNotification(ctx context.Context, title, message string) {
	_, _ = callShizukuBridge(ctx, "POST", "/notify", map[string]any{
		"title":   title,
		"message": message,
	}, 2*time.Second)
}

func (r *Runner) androidShizuku(ctx context.Context, command string, timeoutSec int) string {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return "error: command is required"
	}
	if timeoutSec <= 0 {
		timeoutSec = 60
	} else if timeoutSec > 300 {
		timeoutSec = 300
	}
	raw, err := callShizukuBridge(ctx, "POST", "/shizuku/exec", map[string]any{
		"command":     cmd,
		"timeout_sec": timeoutSec,
	}, time.Duration(timeoutSec+5)*time.Second)
	if err != nil {
		return fmt.Sprintf("Shizuku bridge error: %v", err)
	}
	var res struct {
		OK       bool   `json:"ok"`
		ExitCode int    `json:"exit_code"`
		TimedOut bool   `json:"timed_out"`
		Output   string `json:"output"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return capBytes(string(raw), MaxShellOutFor(r.ContextWindow))
	}
	out := capBytes(res.Output, MaxShellOutFor(r.ContextWindow))
	if res.TimedOut {
		return fmt.Sprintf("Shizuku command timed out after %ds:\n%s", timeoutSec, out)
	}
	if !res.OK {
		return fmt.Sprintf("exit=%d\n%s", res.ExitCode, out)
	}
	if strings.TrimSpace(out) == "" {
		return "(Shizuku exit 0, no output)"
	}
	return out
}

func InstallAPKDirect(ctx context.Context, apkPath string) map[string]any {
	p := strings.TrimSpace(apkPath)
	if p == "" {
		return map[string]any{"ok": false, "output": "apk_path is required"}
	}
	raw, err := callShizukuBridge(ctx, "POST", "/shizuku/install", map[string]any{
		"apk_path": p,
	}, 125*time.Second)
	if err != nil {
		return map[string]any{"ok": false, "output": fmt.Sprintf("Bridge error: %v", err)}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{"ok": false, "output": string(raw)}
	}
	return out
}

func (r *Runner) androidInstallAPK(ctx context.Context, ws, rawPath string) string {
	p := resolvePath(ws, rawPath)
	if strings.TrimSpace(rawPath) == "" {
		return "error: apk_path is required"
	}
	raw, err := callShizukuBridge(ctx, "POST", "/shizuku/install", map[string]any{
		"apk_path": p,
	}, 125*time.Second)
	if err != nil {
		return fmt.Sprintf("APK install bridge error: %v", err)
	}
	var res struct {
		OK             bool   `json:"ok"`
		ExitCode       int    `json:"exit_code"`
		IntentLaunched bool   `json:"intent_launched"`
		Output         string `json:"output"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return string(raw)
	}
	if !res.OK {
		return fmt.Sprintf("APK install failed (exit=%d): %s", res.ExitCode, strings.TrimSpace(res.Output))
	}
	if res.IntentLaunched {
		return fmt.Sprintf("Opened system APK installer dialog (%s): %s", p, strings.TrimSpace(res.Output))
	}
	return fmt.Sprintf("Installed APK via Shizuku (%s): %s", p, strings.TrimSpace(res.Output))
}
