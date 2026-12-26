package tools

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"bionicforge/internal/config"
)

type SDKPaths struct {
	Ready      bool
	NativeDir  string
	SDKDir     string
	AaptBin    string
	Zipalign   string
	DalvikVM   string
	ECJJar     string
	D8Jar      string
	ApkSigner  string
	AndroidJar string
	Detail     string
}

func DetectSDK(cfg config.Config) SDKPaths {
	nativeDir := strings.TrimSpace(os.Getenv("BIONICFORGE_NATIVE_DIR"))
	sdkDir := strings.TrimSpace(os.Getenv("BIONICFORGE_SDK_DIR"))
	if sdkDir == "" && cfg.DataDir != "" {
		cand := filepath.Join(cfg.DataDir, "sdk")
		if _, err := os.Stat(cand); err == nil {
			sdkDir = cand
		}
	}

	p := SDKPaths{
		NativeDir: nativeDir,
		SDKDir:    sdkDir,
		DalvikVM:  "/apex/com.android.art/bin/dalvikvm64",
	}
	if _, err := os.Stat(p.DalvikVM); err != nil {
		if _, err2 := os.Stat("/apex/com.android.art/bin/dalvikvm"); err2 == nil {
			p.DalvikVM = "/apex/com.android.art/bin/dalvikvm"
		}
	}

	if nativeDir != "" {
		p.AaptBin = filepath.Join(nativeDir, "libaapt_bin.so")
		p.Zipalign = filepath.Join(nativeDir, "libzipalign_bin.so")
	}
	if sdkDir != "" {
		p.ECJJar = filepath.Join(sdkDir, "ecj.jar")
		p.D8Jar = filepath.Join(sdkDir, "d8.jar")
		p.ApkSigner = filepath.Join(sdkDir, "apksigner.jar")
		p.AndroidJar = filepath.Join(sdkDir, "android.jar")
	}

	missing := []string{}
	checkFile := func(label, fp string) {
		if fp == "" {
			missing = append(missing, label)
			return
		}
		if _, err := os.Stat(fp); err != nil {
			missing = append(missing, label)
		}
	}
	checkFile("aapt", p.AaptBin)
	checkFile("zipalign", p.Zipalign)
	checkFile("dalvikvm", p.DalvikVM)
	checkFile("ecj.jar", p.ECJJar)
	checkFile("d8.jar", p.D8Jar)
	checkFile("apksigner.jar", p.ApkSigner)
	checkFile("android.jar", p.AndroidJar)

	if len(missing) == 0 {
		p.Ready = true
		p.Detail = "AAPT + ECJ + D8 + ApkSigner (Android 35)"
	} else {
		p.Detail = "Missing: " + strings.Join(missing, ", ")
	}
	return p
}

var pkgSanitizerRe = regexp.MustCompile(`[^a-zA-Z0-9._]`)

func firstStrArg(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(strArg(args, k)); v != "" {
			return v
		}
	}
	return ""
}

func (r *Runner) androidInitProject(cfg config.Config, args map[string]any) string {
	rawDir := firstStrArg(args, "path", "project_dir", "dir")
	if rawDir == "" {
		rawDir = "hello-android"
	}
	projDir := resolvePath(cfg.WorkspaceDir, rawDir)
	pkg := firstStrArg(args, "package_id", "package_name", "package")
	if pkg == "" {
		pkg = "com.example.hello"
	}
	pkg = pkgSanitizerRe.ReplaceAllString(pkg, "")
	if !strings.Contains(pkg, ".") {
		pkg = "com.example." + pkg
	}
	appName := strings.TrimSpace(strArg(args, "app_name"))
	if appName == "" {
		appName = "Hello Android"
	}
	minSDK := intArg(args, "min_sdk", 26)
	if minSDK < 21 || minSDK > 35 {
		minSDK = 26
	}
	bodyText := strArg(args, "text")
	if bodyText == "" {
		bodyText = fmt.Sprintf("Привет! Приложение \"%s\" собрано прямо на смартфоне в BionicForge.", appName)
	}

	pkgRel := filepath.FromSlash(strings.ReplaceAll(pkg, ".", "/"))
	srcDir := filepath.Join(projDir, "src", pkgRel)
	resValDir := filepath.Join(projDir, "res", "values")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		return fmt.Sprintf("error creating %s: %v", srcDir, err)
	}
	if err := os.MkdirAll(resValDir, 0o755); err != nil {
		return fmt.Sprintf("error creating %s: %v", resValDir, err)
	}

	manifest := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<manifest xmlns:android="http://schemas.android.com/apk/res/android"
    package="%s"
    android:versionCode="1"
    android:versionName="1.0.0">

    <uses-sdk android:minSdkVersion="%d" android:targetSdkVersion="35" />

    <application
        android:allowBackup="true"
        android:label="@string/app_name">
        <activity
            android:name=".MainActivity"
            android:exported="true">
            <intent-filter>
                <action android:name="android.intent.action.MAIN" />
                <category android:name="android.intent.category.LAUNCHER" />
            </intent-filter>
        </activity>
    </application>
</manifest>
`, pkg, minSDK)

	stringsXML := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<resources>
    <string name="app_name">%s</string>
</resources>
`, xmlEscape(appName))

	mainJava := fmt.Sprintf(`package %s;

import android.app.Activity;
import android.graphics.Color;
import android.os.Bundle;
import android.view.Gravity;
import android.widget.LinearLayout;
import android.widget.TextView;

public class MainActivity extends Activity {
    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);

        LinearLayout root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        root.setGravity(Gravity.CENTER);
        root.setPadding(48, 48, 48, 48);
        root.setBackgroundColor(Color.parseColor("#0F1116"));

        TextView title = new TextView(this);
        title.setText(getString(R.string.app_name));
        title.setTextSize(24f);
        title.setTextColor(Color.parseColor("#5E97FF"));
        title.setGravity(Gravity.CENTER);

        TextView body = new TextView(this);
        body.setText(%q);
        body.setTextSize(16f);
        body.setTextColor(Color.parseColor("#E8EDF5"));
        body.setGravity(Gravity.CENTER);
        body.setPadding(0, 24, 0, 0);

        root.addView(title);
        root.addView(body);
        setContentView(root);
    }
}
`, pkg, bodyText)

	if err := os.WriteFile(filepath.Join(projDir, "AndroidManifest.xml"), []byte(manifest), 0o644); err != nil {
		return fmt.Sprintf("error writing AndroidManifest.xml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(resValDir, "strings.xml"), []byte(stringsXML), 0o644); err != nil {
		return fmt.Sprintf("error writing strings.xml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "MainActivity.java"), []byte(mainJava), 0o644); err != nil {
		return fmt.Sprintf("error writing MainActivity.java: %v", err)
	}

	return fmt.Sprintf("Initialized Android Java project at %s (package=%s, minSdk=%d). Files: AndroidManifest.xml, res/values/strings.xml, src/%s/MainActivity.java. Build it with android_build_apk.",
		projDir, pkg, minSDK, filepath.ToSlash(pkgRel))
}

type projectLayout struct {
	Root     string
	Manifest string
	ResDir   string
	SrcDirs  []string
	Assets   string
	LibsDir  string
}

func detectProjectLayout(projDir string) (projectLayout, error) {
	var lay projectLayout
	lay.Root = projDir

	candidates := []struct {
		manifest string
		res      string
		src      []string
		assets   string
		libs     string
	}{
		{
			manifest: filepath.Join(projDir, "AndroidManifest.xml"),
			res:      filepath.Join(projDir, "res"),
			src:      []string{filepath.Join(projDir, "src"), filepath.Join(projDir, "java")},
			assets:   filepath.Join(projDir, "assets"),
			libs:     filepath.Join(projDir, "libs"),
		},
		{
			manifest: filepath.Join(projDir, "app", "src", "main", "AndroidManifest.xml"),
			res:      filepath.Join(projDir, "app", "src", "main", "res"),
			src:      []string{filepath.Join(projDir, "app", "src", "main", "java")},
			assets:   filepath.Join(projDir, "app", "src", "main", "assets"),
			libs:     filepath.Join(projDir, "app", "libs"),
		},
	}

	for _, c := range candidates {
		if _, err := os.Stat(c.manifest); err == nil {
			lay.Manifest = c.manifest
			if _, err2 := os.Stat(c.res); err2 == nil {
				lay.ResDir = c.res
			}
			for _, sd := range c.src {
				if _, err2 := os.Stat(sd); err2 == nil {
					lay.SrcDirs = append(lay.SrcDirs, sd)
				}
			}
			if _, err2 := os.Stat(c.assets); err2 == nil {
				lay.Assets = c.assets
			}
			if _, err2 := os.Stat(c.libs); err2 == nil {
				lay.LibsDir = c.libs
			}
			return lay, nil
		}
	}
	return lay, fmt.Errorf("AndroidManifest.xml not found in %s (checked root and app/src/main). Use android_init_project first.", projDir)
}

func (r *Runner) androidBuildAPK(ctx context.Context, cfg config.Config, args map[string]any) string {
	sdk := DetectSDK(cfg)
	if !sdk.Ready {
		return "error: on-device Android SDK incomplete (" + sdk.Detail + ")"
	}

	rawDir := firstStrArg(args, "path", "project_dir", "dir")
	if rawDir == "" {
		rawDir = "."
	}
	projDir := resolvePath(cfg.WorkspaceDir, rawDir)
	lay, err := detectProjectLayout(projDir)
	if err != nil {
		return "error: " + err.Error()
	}

	// Reject Gradle Kotlin/AGP dependency-heavy projects cleanly with guidance
	for _, sd := range lay.SrcDirs {
		hasKotlin := false
		_ = filepath.WalkDir(sd, func(p string, d os.DirEntry, e error) error {
			if e == nil && !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".kt") {
				hasKotlin = true
			}
			return nil
		})
		if hasKotlin {
			return "error: project contains .kt Kotlin files; on-device builder supports Java Android sources natively. Use pc_ssh to run Gradle for Kotlin projects or rewrite sources in Java."
		}
	}

	minSDK := intArg(args, "min_sdk", 26)
	if minSDK < 21 || minSDK > 35 {
		minSDK = 26
	}

	buildDir, err := os.MkdirTemp("", "bf_apk_build_")
	if err != nil {
		return fmt.Sprintf("error creating build temp dir: %v", err)
	}
	defer os.RemoveAll(buildDir)

	genDir := filepath.Join(buildDir, "gen")
	clsDir := filepath.Join(buildDir, "cls")
	dexDir := filepath.Join(buildDir, "dex")
	_ = os.MkdirAll(genDir, 0o755)
	_ = os.MkdirAll(clsDir, 0o755)
	_ = os.MkdirAll(dexDir, 0o755)

	nativeEnv := append(os.Environ(), "LD_LIBRARY_PATH="+sdk.NativeDir+":/system/lib64")
	runTool := func(timeout time.Duration, exe string, env []string, toolArgs ...string) (string, error) {
		tctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		cmd := exec.CommandContext(tctx, exe, toolArgs...)
		cmd.Env = env
		out, e := cmd.CombinedOutput()
		return string(out), e
	}

	// 1. AAPT package -> R.java + resources.ap_
	unalignedAPK := filepath.Join(buildDir, "unaligned.apk")
	aaptArgs := []string{"package", "-f", "-m", "-J", genDir, "-M", lay.Manifest}
	if lay.ResDir != "" {
		aaptArgs = append(aaptArgs, "-S", lay.ResDir)
	}
	if lay.Assets != "" {
		aaptArgs = append(aaptArgs, "-A", lay.Assets)
	}
	aaptArgs = append(aaptArgs, "-I", sdk.AndroidJar, "-F", unalignedAPK)
	if out, err := runTool(45*time.Second, sdk.AaptBin, nativeEnv, aaptArgs...); err != nil {
		return fmt.Sprintf("aapt error: %v\n%s", err, capBytes(out, MaxShellOut))
	}

	// 2. Collect Java sources + extra JARs
	var javaFiles []string
	collectJava := func(root string) {
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, e error) error {
			if e == nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".java") {
				javaFiles = append(javaFiles, p)
			}
			return nil
		})
	}
	collectJava(genDir)
	for _, sd := range lay.SrcDirs {
		collectJava(sd)
	}
	if len(javaFiles) == 0 {
		return "error: no .java source files found under src/ or java/"
	}

	var extraJars []string
	if lay.LibsDir != "" {
		entries, _ := os.ReadDir(lay.LibsDir)
		for _, ent := range entries {
			if !ent.IsDir() && strings.HasSuffix(strings.ToLower(ent.Name()), ".jar") {
				extraJars = append(extraJars, filepath.Join(lay.LibsDir, ent.Name()))
			}
		}
	}

	// 3. ECJ compile -> .class
	ecjArgs := []string{
		"-cp", sdk.ECJJar,
		"org.eclipse.jdt.internal.compiler.batch.Main",
		"-1.8", "-proc:none", "-nowarn",
		"-bootclasspath", sdk.AndroidJar,
	}
	if len(extraJars) > 0 {
		ecjArgs = append(ecjArgs, "-classpath", strings.Join(extraJars, ":"))
	}
	ecjArgs = append(ecjArgs, "-d", clsDir)
	ecjArgs = append(ecjArgs, javaFiles...)
	if out, err := runTool(90*time.Second, sdk.DalvikVM, os.Environ(), ecjArgs...); err != nil {
		return fmt.Sprintf("ecj compile error: %v\n%s", err, capBytes(out, MaxShellOut))
	}

	// 4. D8 dex -> classes*.dex
	var clsFiles []string
	_ = filepath.WalkDir(clsDir, func(p string, d os.DirEntry, e error) error {
		if e == nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".class") {
			clsFiles = append(clsFiles, p)
		}
		return nil
	})
	d8Args := []string{
		"-Xmx512m",
		"-cp", sdk.D8Jar,
		"com.android.tools.r8.D8",
		"--min-api", fmt.Sprintf("%d", minSDK),
		"--lib", sdk.AndroidJar,
		"--output", dexDir,
	}
	d8Args = append(d8Args, clsFiles...)
	d8Args = append(d8Args, extraJars...)
	if out, err := runTool(120*time.Second, sdk.DalvikVM, os.Environ(), d8Args...); err != nil {
		return fmt.Sprintf("d8 dex error: %v\n%s", err, capBytes(out, MaxShellOut))
	}

	// 5. Merge classes*.dex into unalignedAPK
	if err := mergeDexIntoAPK(unalignedAPK, dexDir); err != nil {
		return fmt.Sprintf("merge dex error: %v", err)
	}

	// 6. Zipalign
	alignedAPK := filepath.Join(buildDir, "aligned.apk")
	if out, err := runTool(30*time.Second, sdk.Zipalign, nativeEnv, "-f", "4", unalignedAPK, alignedAPK); err != nil {
		return fmt.Sprintf("zipalign error: %v\n%s", err, capBytes(out, MaxShellOut))
	}

	// 7. Sign & verify with ApkSignerTool
	pk8, pemCert, err := ensureDebugSigningKey(cfg.DataDir)
	if err != nil {
		return fmt.Sprintf("signing key error: %v", err)
	}

	outAPK := firstStrArg(args, "output_apk", "out_apk", "output")
	if outAPK == "" {
		slug := strings.ToLower(pkgSanitizerRe.ReplaceAllString(filepath.Base(projDir), "-"))
		if slug == "" || slug == "." {
			slug = "app"
		}
		dlDir := "/storage/emulated/0/Download"
		if _, stErr := os.Stat(dlDir); stErr == nil {
			outAPK = filepath.Join(dlDir, slug+"-v1.0.0-debug.apk")
		} else {
			outAPK = filepath.Join(projDir, "build", slug+"-v1.0.0-debug.apk")
		}
	} else {
		outAPK = resolvePath(cfg.WorkspaceDir, outAPK)
	}
	_ = os.MkdirAll(filepath.Dir(outAPK), 0o755)

	signArgs := []string{
		"-cp", sdk.ApkSigner,
		"com.android.apksigner.ApkSignerTool",
		"sign",
		"--v1-signing-enabled", "true",
		"--v2-signing-enabled", "true",
		"--key", pk8,
		"--cert", pemCert,
		"--out", outAPK,
		alignedAPK,
	}
	if out, err := runTool(45*time.Second, sdk.DalvikVM, os.Environ(), signArgs...); err != nil {
		return fmt.Sprintf("apksigner error: %v\n%s", err, capBytes(out, MaxShellOut))
	}

	verArgs := []string{
		"-cp", sdk.ApkSigner,
		"com.android.apksigner.ApkSignerTool",
		"verify",
		outAPK,
	}
	if out, err := runTool(30*time.Second, sdk.DalvikVM, os.Environ(), verArgs...); err != nil {
		return fmt.Sprintf("apksigner verify error: %v\n%s", err, capBytes(out, MaxShellOut))
	}

	st, _ := os.Stat(outAPK)
	var size int64
	if st != nil {
		size = st.Size()
	}
	return fmt.Sprintf("APK built & signed on-device: %s (%d bytes, compiled %d .java files, verified v1+v2).", outAPK, size, len(javaFiles))
}

func mergeDexIntoAPK(apkPath, dexDir string) error {
	entries, err := os.ReadDir(dexDir)
	if err != nil {
		return err
	}
	tmp := apkPath + ".tmp"
	zr, err := zip.OpenReader(apkPath)
	if err != nil {
		return err
	}
	outF, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		zr.Close()
		return err
	}
	zw := zip.NewWriter(outF)

	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "classes") && strings.HasSuffix(f.Name, ".dex") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			zw.Close()
			outF.Close()
			zr.Close()
			return err
		}
		hdr := f.FileHeader
		w, err := zw.CreateHeader(&hdr)
		if err == nil {
			_, err = io.Copy(w, rc)
		}
		rc.Close()
		if err != nil {
			zw.Close()
			outF.Close()
			zr.Close()
			return err
		}
	}
	zr.Close()

	dexCount := 0
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(ent.Name(), ".dex") {
			dexCount++
			f, err := os.Open(filepath.Join(dexDir, ent.Name()))
			if err != nil {
				zw.Close()
				outF.Close()
				return err
			}
			w, err := zw.Create(ent.Name())
			if err == nil {
				_, err = io.Copy(w, f)
			}
			f.Close()
			if err != nil {
				zw.Close()
				outF.Close()
				return err
			}
		}
	}
	if dexCount == 0 {
		zw.Close()
		outF.Close()
		return fmt.Errorf("d8 produced no .dex files")
	}
	if err := zw.Close(); err != nil {
		outF.Close()
		return err
	}
	if err := outF.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, apkPath)
}

func ensureDebugSigningKey(dataDir string) (pk8Path, certPath string, err error) {
	if dataDir == "" {
		dataDir = os.TempDir()
	}
	_ = os.MkdirAll(dataDir, 0o700)
	pk8Path = filepath.Join(dataDir, "android_debug.pk8")
	certPath = filepath.Join(dataDir, "android_debug.x509.pem")

	if _, e1 := os.Stat(pk8Path); e1 == nil {
		if _, e2 := os.Stat(certPath); e2 == nil {
			return pk8Path, certPath, nil
		}
	}

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", "", err
	}
	pk8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return "", "", err
	}
	if err := os.WriteFile(pk8Path, pk8, 0o600); err != nil {
		return "", "", err
	}

	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "BionicForge Debug"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(3650 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return "", "", err
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(certPath, pemBytes, 0o644); err != nil {
		return "", "", err
	}
	return pk8Path, certPath, nil
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}
