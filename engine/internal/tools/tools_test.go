package tools

import (
	"archive/tar"
	"encoding/json"
	"archive/zip"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"bionicforge/internal/config"
	"bionicforge/internal/memory"
)

func mustJSONArgs(t *testing.T, m map[string]any) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDownloadFileSavesPayloadCleanly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte("APK_PAYLOAD_OK"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfg := config.Default(dir)
	cfg.WorkspaceDir = dir
	runner := &Runner{Cfg: func() config.Config { return cfg }}

	dest := filepath.Join(dir, "sub", "test.apk")
	out, err := runner.Execute(context.Background(), "download_file", mustJSONArgs(t, map[string]any{"url": srv.URL + "/test.apk", "path": dest}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Downloaded 14 bytes") {
		t.Fatalf("unexpected download_file output: %s", out)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != "APK_PAYLOAD_OK" {
		t.Fatalf("downloaded file mismatch: err=%v got=%q", err, string(got))
	}
}

func TestExtractArchiveZipAndTarGz(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default(dir)
	cfg.WorkspaceDir = dir
	runner := &Runner{Cfg: func() config.Config { return cfg }}

	zipPath := filepath.Join(dir, "sample.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	w, _ := zw.Create("nested/hello.txt")
	_, _ = w.Write([]byte("zip-ok"))
	zw.Close()
	zf.Close()

	out, err := runner.Execute(context.Background(), "extract_archive", mustJSONArgs(t, map[string]any{"archive_path": zipPath}))
	if err != nil || !strings.Contains(out, "Extracted 1 files") {
		t.Fatalf("zip extract failed: err=%v out=%s", err, out)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "sample", "nested", "hello.txt"))
	if string(b) != "zip-ok" {
		t.Fatalf("unexpected zip content: %q", string(b))
	}

	tgzPath := filepath.Join(dir, "pack.tar.gz")
	tf, _ := os.Create(tgzPath)
	gw := gzip.NewWriter(tf)
	tw := tar.NewWriter(gw)
	payload := []byte("tgz-ok")
	_ = tw.WriteHeader(&tar.Header{Name: "sub/a.txt", Mode: 0o644, Size: int64(len(payload))})
	_, _ = tw.Write(payload)
	tw.Close()
	gw.Close()
	tf.Close()

	out, err = runner.Execute(context.Background(), "extract_archive", mustJSONArgs(t, map[string]any{"archive_path": tgzPath, "dest_dir": filepath.Join(dir, "out_tgz")}))
	if err != nil || !strings.Contains(out, "Extracted 1 files") {
		t.Fatalf("tgz extract failed: err=%v out=%s", err, out)
	}
	b2, _ := os.ReadFile(filepath.Join(dir, "out_tgz", "sub", "a.txt"))
	if string(b2) != "tgz-ok" {
		t.Fatalf("unexpected tgz content: %q", string(b2))
	}
}

func TestInspectImageHashCache(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"mock-vision","context_length":32768,"architecture":{"input_modalities":["text","image"]}}]}`))
		case "/v1/chat/completions":
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"Screen shows Settings dialog."}}]}`))
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	imgPath := filepath.Join(dir, "screen.png")
	if err := os.WriteFile(imgPath, []byte("\x89PNG\r\n\x1a\nFAKEPNGPAYLOAD"), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := memory.NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default(dir)
	cfg.WorkspaceDir = dir
	cfg.DataDir = dir
	cfg.PCBaseURL = srv.URL + "/v1"
	cfg.PhoneBaseURL = ""
	cfg.TubePilotURL = ""
	cfg.TitaniumURL = ""

	runner := &Runner{Cfg: func() config.Config { return cfg }, Store: store}
	out1, err := runner.Execute(context.Background(), "inspect_image", mustJSONArgs(t, map[string]any{
		"path":     imgPath,
		"question": "  What   is on screen? ",
	}))
	if err != nil || !strings.Contains(out1, "Screen shows Settings dialog.") {
		t.Fatalf("first inspect_image failed: err=%v out=%s", err, out1)
	}
	out2, err := runner.Execute(context.Background(), "inspect_image", mustJSONArgs(t, map[string]any{
		"path":     imgPath,
		"question": "What is on screen?",
	}))
	if err != nil || !strings.Contains(out2, "[Vision cached]") || !strings.Contains(out2, "Screen shows Settings dialog.") {
		t.Fatalf("expected cached hit on 2nd call, got err=%v out=%s", err, out2)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected exactly 1 Vision HTTP call, got %d", calls.Load())
	}
	if len(store.ListKnowledge(10)) != 0 {
		t.Fatalf("inspect_image cache must not pollute memory_save knowledge store")
	}
}
