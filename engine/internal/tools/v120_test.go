package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bionicforge/internal/config"
)

func TestRepoMapAndFindFiles(t *testing.T) {
	ws := t.TempDir()
	_ = os.MkdirAll(filepath.Join(ws, "pkg", "core"), 0o755)
	_ = os.MkdirAll(filepath.Join(ws, "node_modules", "ignored"), 0o755)
	_ = os.WriteFile(filepath.Join(ws, "pkg", "core", "engine.go"), []byte("package core\n\ntype Engine struct{}\nfunc (e *Engine) RunTask() {}\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "pkg", "worker.py"), []byte("class AudioRender:\n    pass\ndef render_tts():\n    pass\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "node_modules", "ignored", "junk.js"), []byte("function junk() {}\n"), 0o644)

	cfg := config.Default(t.TempDir())
	cfg.WorkspaceDir = ws
	r := &Runner{Cfg: func() config.Config { return cfg }}

	rmap := r.repoMap(ws, ".", 50)
	if !strings.Contains(rmap, "Engine") || !strings.Contains(rmap, "RunTask()") || !strings.Contains(rmap, "AudioRender") {
		t.Fatalf("expected extracted Go/Py symbols in repo_map, got:\n%s", rmap)
	}
	if strings.Contains(rmap, "junk.js") {
		t.Fatalf("repo_map should skip node_modules, got:\n%s", rmap)
	}

	found := r.findFiles(ws, "*.py", ".", 20)
	if !strings.Contains(found, "pkg/worker.py") {
		t.Fatalf("find_files failed: %s", found)
	}
}

func TestReadSkillAndAgentsDiscovery(t *testing.T) {
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "AGENTS.md"), []byte("# Workspace Rules\nAlways test cleanly.\n"), 0o644)
	skDir := filepath.Join(ws, ".agents", "skills", "video-ops")
	_ = os.MkdirAll(skDir, 0o755)
	_ = os.WriteFile(filepath.Join(skDir, "SKILL.md"), []byte("---\nname: video-ops\ndescription: FFmpeg pipeline guide\n---\n# Steps\n1. Check audio\n"), 0o644)

	note := ReadWorkspaceAgentsNote(ws)
	if !strings.Contains(note, "Always test cleanly.") {
		t.Fatalf("expected AGENTS.md note, got: %q", note)
	}
	cfg := config.Default(t.TempDir())
	cfg.WorkspaceDir = ws
	r := &Runner{Cfg: func() config.Config { return cfg }, ContextWindow: 131072}
	list := r.readSkill(ws, "list")
	if !strings.Contains(list, "video-ops") {
		t.Fatalf("expected video-ops in skill list, got: %q", list)
	}
	full := r.readSkill(ws, "video-ops")
	if !strings.Contains(full, "FFmpeg pipeline guide") {
		t.Fatalf("expected skill body, got: %q", full)
	}
}

func TestBgManagerPhoneStartLogsKill(t *testing.T) {
	dataDir := t.TempDir()
	ws := t.TempDir()
	cfg := config.Default(dataDir)
	cfg.WorkspaceDir = ws
	bg := NewBgManager()
	r := &Runner{Cfg: func() config.Config { return cfg }, Bg: bg}

	startOut := bg.Start(context.Background(), r, cfg, "phone", "quick-echo", "echo BG_HELLO_WORLD", ".")
	if !strings.Contains(startOut, "bg_") {
		t.Fatalf("unexpected bg_start output: %s", startOut)
	}
	id := strings.Fields(startOut)[4]
	time.Sleep(250 * time.Millisecond)
	logsOut := bg.Logs(context.Background(), r, cfg, id, 20)
	if !strings.Contains(logsOut, "BG_HELLO_WORLD") || !strings.Contains(logsOut, "status=done") {
		t.Fatalf("unexpected bg_logs output: %s", logsOut)
	}

	s2 := bg.Start(context.Background(), r, cfg, "phone", "sleeper", "sleep 30", ".")
	id2 := strings.Fields(s2)[4]
	kOut := bg.Kill(context.Background(), r, cfg, id2)
	if !strings.Contains(kOut, "Killed phone task") {
		t.Fatalf("unexpected kill output: %s", kOut)
	}
}

func TestShizukuBridgeHTTPClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Bridge-Token") != "tok-123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/shizuku/status":
			_, _ = w.Write([]byte(`{"available":true,"granted":true,"bound":true,"uid":2000,"detail":"Shizuku активен (uid=2000)"}`))
		case "/shizuku/exec":
			_, _ = w.Write([]byte(`{"ok":true,"exit_code":0,"output":"uid=2000(shell)"}`))
		case "/shizuku/install":
			_, _ = w.Write([]byte(`{"ok":true,"exit_code":0,"output":"Success"}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()

	t.Setenv("BIONICFORGE_SHIZUKU_URL", srv.URL)
	t.Setenv("BIONICFORGE_SHIZUKU_TOKEN", "tok-123")

	st := GetShizukuStatus(context.Background())
	if !st.Available || !st.Granted || st.UID != 2000 {
		t.Fatalf("unexpected shizuku status: %+v", st)
	}
	cfg := config.Default(t.TempDir())
	r := &Runner{Cfg: func() config.Config { return cfg }}
	execOut, _ := r.Execute(context.Background(), "android_shizuku", `{"command":"id"}`)
	if !strings.Contains(execOut, "uid=2000(shell)") {
		t.Fatalf("unexpected shizuku exec output: %q", execOut)
	}
	instOut, _ := r.Execute(context.Background(), "android_install_apk", `{"apk_path":"/storage/emulated/0/Download/test.apk"}`)
	var tmp map[string]any
	_ = json.Unmarshal([]byte(instOut), &tmp)
	if !strings.Contains(instOut, "Success") {
		t.Fatalf("unexpected shizuku install output: %q", instOut)
	}
}

func TestLivePCSyncAndDetachedBg(t *testing.T) {
	if os.Getenv("BIONICFORGE_LIVE_PC") != "1" {
		t.Skip("set BIONICFORGE_LIVE_PC=1 to run live PC SSH/sync/bg test")
	}
	home, _ := os.UserHomeDir()
	keyPath := filepath.Join(home, ".ssh", "home_pc_ed25519")
	if _, err := os.Stat(keyPath); err != nil {
		t.Skipf("PC SSH key missing at %s", keyPath)
	}
	cfg := config.Default(t.TempDir())
	cfg.SSHKeyPath = keyPath
	ws := t.TempDir()
	cfg.WorkspaceDir = ws
	bg := NewBgManager()
	r := &Runner{Cfg: func() config.Config { return cfg }, Bg: bg, ContextWindow: 131072}

	// Binary roundtrip including null bytes and high bytes
	payload := make([]byte, 8192)
	for i := range payload {
		payload[i] = byte((i * 37) % 256)
	}
	localUp := filepath.Join(ws, "up.bin")
	localDown := filepath.Join(ws, "down.bin")
	if err := os.WriteFile(localUp, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	remoteTmp := `C:\Users\l\AppData\Local\Temp\bf_live_sync_test.bin`

	upRes := r.pcSync(context.Background(), cfg, "to_pc", localUp, remoteTmp)
	if !strings.Contains(upRes, "verified") {
		t.Fatalf("pc_sync to_pc failed: %s", upRes)
	}
	downRes := r.pcSync(context.Background(), cfg, "from_pc", localDown, remoteTmp)
	_ = r.pcSSH(context.Background(), cfg, `Remove-Item -Force 'C:\Users\l\AppData\Local\Temp\bf_live_sync_test.bin' -ErrorAction SilentlyContinue`, 15)
	if !strings.Contains(downRes, "verified") {
		t.Fatalf("pc_sync from_pc failed: %s", downRes)
	}
	got, err := os.ReadFile(localDown)
	if err != nil || len(got) != len(payload) || string(got) != string(payload) {
		t.Fatalf("binary roundtrip mismatch: err=%v len=%d", err, len(got))
	}

	bgStart := bg.Start(context.Background(), r, cfg, "pc", "live-pc-bg", "Start-Sleep -Seconds 2; Write-Output PC_BG_DONE", "")
	if !strings.Contains(bgStart, "Started detached PC task") {
		t.Fatalf("bg_start pc failed: %s", bgStart)
	}
	bgID := strings.Fields(bgStart)[4]
	time.Sleep(3500 * time.Millisecond)
	bgLogs := bg.Logs(context.Background(), r, cfg, bgID, 20)
	_ = r.pcSSH(context.Background(), cfg, `Remove-Item -Force "$env:LOCALAPPDATA\bionicforge\tasks\`+bgID+`.*" -ErrorAction SilentlyContinue`, 15)
	if !strings.Contains(bgLogs, "PC_BG_DONE") || !strings.Contains(bgLogs, "RC:0") {
		t.Fatalf("unexpected PC bg_logs: %s", bgLogs)
	}
}

func TestExtractWhyAndSchemaHasWhy(t *testing.T) {
	if got := ExtractWhy(`{"command":"ls","why":"Список файлов"}`); got != "Список файлов" {
		t.Fatalf("unexpected ExtractWhy result: %q", got)
	}
	if got := ExtractWhy(`{broken`); got != "" {
		t.Fatalf("expected empty ExtractWhy on invalid JSON, got %q", got)
	}
	defs := Definitions()
	foundReadFile := false
	for _, d := range defs {
		dm, _ := d.(map[string]any)
		fnObj, _ := dm["function"].(map[string]any)
		name, _ := fnObj["name"].(string)
		params, _ := fnObj["parameters"].(map[string]any)
		props, _ := params["properties"].(map[string]any)
		if name == "read_file" {
			foundReadFile = true
			if _, ok := props["why"]; !ok {
				t.Fatal("expected optional why property in read_file schema")
			}
		}
		if name == "plan_steps" {
			if _, ok := props["why"]; ok {
				t.Fatal("did not expect why property injected on plan_steps")
			}
		}
	}
	if !foundReadFile {
		t.Fatal("read_file definition missing")
	}
}
