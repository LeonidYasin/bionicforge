package tools

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bionicforge/internal/config"
)

func TestAndroidInitProjectAndSigningKey(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default(dir)
	cfg.WorkspaceDir = dir
	runner := &Runner{Cfg: func() config.Config { return cfg }}

	out, err := runner.Execute(context.Background(), "android_init_project", `{"path":"my-hello","package_id":"com.test.hello","app_name":"My Hello"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Initialized Android Java project") {
		t.Fatalf("unexpected init output: %s", out)
	}

	projDir := filepath.Join(dir, "my-hello")
	lay, err := detectProjectLayout(projDir)
	if err != nil {
		t.Fatalf("detectProjectLayout failed: %v", err)
	}
	if len(lay.SrcDirs) == 0 || lay.ResDir == "" {
		t.Fatalf("expected valid src and res dirs, got %+v", lay)
	}

	mainJava := filepath.Join(projDir, "src", "com", "test", "hello", "MainActivity.java")
	raw, err := os.ReadFile(mainJava)
	if err != nil || !strings.Contains(string(raw), "package com.test.hello;") {
		t.Fatalf("unexpected MainActivity.java: err=%v", err)
	}

	pk8, cert, err := ensureDebugSigningKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	pkBytes, _ := os.ReadFile(pk8)
	if _, err := x509.ParsePKCS8PrivateKey(pkBytes); err != nil {
		t.Fatalf("invalid PKCS8 key: %v", err)
	}
	certBytes, _ := os.ReadFile(cert)
	blk, _ := pem.Decode(certBytes)
	if blk == nil {
		t.Fatal("invalid PEM certificate")
	}
	if _, err := x509.ParseCertificate(blk.Bytes); err != nil {
		t.Fatalf("invalid x509 cert: %v", err)
	}
}
