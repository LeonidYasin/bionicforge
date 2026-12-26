package tools

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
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

	out, err := runner.Execute(context.Background(), "extract_archive", `{"archive_path":"`+zipPath+`"}`)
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

	out, err = runner.Execute(context.Background(), "extract_archive", `{"archive_path":"`+tgzPath+`","dest_dir":"`+filepath.Join(dir, "out_tgz")+`"}`)
	if err != nil || !strings.Contains(out, "Extracted 1 files") {
		t.Fatalf("tgz extract failed: err=%v out=%s", err, out)
	}
	b2, _ := os.ReadFile(filepath.Join(dir, "out_tgz", "sub", "a.txt"))
	if string(b2) != "tgz-ok" {
		t.Fatalf("unexpected tgz content: %q", string(b2))
	}
}
