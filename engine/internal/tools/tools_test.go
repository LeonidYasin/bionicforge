package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bionicforge/internal/config"
)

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
	out, err := runner.Execute(context.Background(), "download_file", `{"url":"`+srv.URL+`/test.apk","path":"`+dest+`"}`)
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
