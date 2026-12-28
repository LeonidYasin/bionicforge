package tools

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"bionicforge/internal/config"
	"bionicforge/internal/memory"
	"bionicforge/internal/router"
	"golang.org/x/crypto/ssh"
)

const (
	MaxReadLines = 150
	MaxReadBytes = 10 * 1024
	MaxShellOut  = 8 * 1024
	MaxWebBytes  = 10 * 1024
)

var skipDirs = map[string]bool{
	".git": true, "build": true, ".gradle": true, ".kotlin": true,
	"node_modules": true, "vendor": true, "__pycache__": true, ".pytest_cache": true,
}

var destructiveRe = regexp.MustCompile(`(?i)\b(rm\s+-[rf]{1,2}\b|git\s+reset\s+--hard|git\s+push\s+.*--force|mkfs|dd\s+if=|format\s+[a-z]:)`)

type ApprovalError struct {
	Command string
}

func (e ApprovalError) Error() string {
	return "CONFIRM_REQUIRED: destructive shell command requires user confirmation: " + e.Command
}

type PlanStep struct {
	Title  string `json:"title"`
	Status string `json:"status"` // pending | in_progress | done | failed | skipped
}

type PlanHandler func([]PlanStep)
type DelegateHandler func(ctx context.Context, role, prompt string) string

type Runner struct {
	Cfg           func() config.Config
	Store         *memory.Store
	Approved      map[string]bool
	PromptFn      PromptHandler
	PlanFn        PlanHandler
	DelegateFn    DelegateHandler
	Bg            *BgManager
	ContextWindow int
}

func ExtractWhy(rawArgs string) string {
	var m map[string]any
	if json.Unmarshal([]byte(rawArgs), &m) == nil {
		if w, ok := m["why"].(string); ok {
			return strings.TrimSpace(w)
		}
	}
	return ""
}

func Definitions() []any {
	fn := func(name, desc string, props map[string]any, req []string) map[string]any {
		if name != "plan_steps" {
			props["why"] = map[string]any{
				"type":        "string",
				"description": "Short 3-6 word explanation of what this step does in user language",
			}
		}
		return map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        name,
				"description": desc,
				"parameters": map[string]any{
					"type":       "object",
					"properties": props,
					"required":   req,
				},
			},
		}
	}
	return []any{
		fn("list_dir", "List files/dirs up to max_depth (skips build/.git/vendor).", map[string]any{
			"path":      map[string]any{"type": "string", "description": "Directory path (relative to workspace or absolute)"},
			"max_depth": map[string]any{"type": "integer", "description": "Depth 1-4 (default 2)"},
		}, []string{}),
		fn("grep_search", "Search text/regex in files (returns max 40 matches with line numbers).", map[string]any{
			"pattern": map[string]any{"type": "string", "description": "Substring or regex pattern"},
			"path":    map[string]any{"type": "string", "description": "File or directory path (default workspace)"},
		}, []string{"pattern"}),
		fn("read_file", "Read bounded lines of a file (max 150 lines / 10 KB per call).", map[string]any{
			"path":       map[string]any{"type": "string", "description": "File path"},
			"start_line": map[string]any{"type": "integer", "description": "1-based start line (default 1)"},
			"end_line":   map[string]any{"type": "integer", "description": "1-based end line (default start_line+149)"},
		}, []string{"path"}),
		fn("edit_file", "Replace exact target text in a file with replacement text.", map[string]any{
			"path":        map[string]any{"type": "string"},
			"target":      map[string]any{"type": "string", "description": "Exact existing snippet to match"},
			"replacement": map[string]any{"type": "string", "description": "New snippet"},
		}, []string{"path", "target", "replacement"}),
		fn("write_file", "Create or overwrite a file (creates parent directories).", map[string]any{
			"path":    map[string]any{"type": "string"},
			"content": map[string]any{"type": "string"},
		}, []string{"path", "content"}),
		fn("run_shell", "Run a Bionic shell command on the phone (via /system/bin/sh).", map[string]any{
			"command":     map[string]any{"type": "string"},
			"cwd":         map[string]any{"type": "string"},
			"timeout_sec": map[string]any{"type": "integer", "description": "Timeout 5-180s (default 45)"},
		}, []string{"command"}),
		fn("pc_ssh", "Run a PowerShell/cmd command on the user's Windows PC (RTX 3060) over SSH.", map[string]any{
			"command":     map[string]any{"type": "string"},
			"timeout_sec": map[string]any{"type": "integer", "description": "Timeout 5-240s (default 60)"},
		}, []string{"command"}),
		fn("browser_mcp", "Call TubePilot (:8778) or Titanium (:8775) browser MCP tools.", map[string]any{
			"server":    map[string]any{"type": "string", "enum": []string{"tubepilot", "titanium"}},
			"tool":      map[string]any{"type": "string", "description": "Tool name or 'list' to see tools"},
			"arguments": map[string]any{"type": "object", "description": "Tool JSON arguments"},
		}, []string{"server", "tool"}),
		fn("memory_search", "Search saved project lessons, RAG notes, and fixes.", map[string]any{
			"query": map[string]any{"type": "string"},
			"top_k": map[string]any{"type": "integer"},
		}, []string{"query"}),
		fn("memory_save", "Save a concise verified lesson or fact into persistent project memory.", map[string]any{
			"kind":    map[string]any{"type": "string", "enum": []string{"lesson", "fact", "doc"}},
			"title":   map[string]any{"type": "string"},
			"content": map[string]any{"type": "string"},
		}, []string{"title", "content"}),
		fn("web_fetch", "Fetch an HTTP/HTTPS page or API response as clean text (max 10 KB).", map[string]any{
			"url": map[string]any{"type": "string"},
		}, []string{"url"}),
		fn("download_file", "Download any HTTP/HTTPS file (APK, archive, script, binary) directly to phone storage.", map[string]any{
			"url":  map[string]any{"type": "string", "description": "HTTP/HTTPS download URL"},
			"path": map[string]any{"type": "string", "description": "Target path on device (default /storage/emulated/0/Download/<filename>)"},
		}, []string{"url"}),
		fn("extract_archive", "Extract .zip, .tar.gz, .tgz, or .tar archive directly on the phone without external tools.", map[string]any{
			"archive_path": map[string]any{"type": "string", "description": "Path to archive on device"},
			"dest_dir":     map[string]any{"type": "string", "description": "Destination directory (default alongside archive)"},
		}, []string{"archive_path"}),
		fn("inspect_image", "Inspect an image file (PNG/JPEG/WebP) from disk using the active Vision model.", map[string]any{
			"path":     map[string]any{"type": "string", "description": "Image file path on device"},
			"question": map[string]any{"type": "string", "description": "Specific question about the image (optional)"},
		}, []string{"path"}),
		fn("android_init_project", "Scaffold a ready-to-compile standalone Android Java app project on the phone.", map[string]any{
			"path":       map[string]any{"type": "string", "description": "Project directory (relative to workspace or absolute)"},
			"package_id": map[string]any{"type": "string", "description": "Android package ID (e.g. com.example.hello)"},
			"app_name":   map[string]any{"type": "string", "description": "App display title"},
			"min_sdk":    map[string]any{"type": "integer", "description": "Minimum SDK (default 26)"},
			"text":       map[string]any{"type": "string", "description": "Optional screen greeting text"},
		}, []string{"path"}),
		fn("android_build_apk", "Compile, package, zipalign, and sign a Java Android project directly on the phone into an APK (uses built-in AAPT + ECJ + D8 + ApkSigner).", map[string]any{
			"path":       map[string]any{"type": "string", "description": "Android project directory"},
			"output_apk": map[string]any{"type": "string", "description": "Output APK path (default /storage/emulated/0/Download/<slug>-v1.0.0-debug.apk)"},
			"min_sdk":    map[string]any{"type": "integer", "description": "Minimum SDK for d8 (default 26)"},
		}, []string{"path"}),
		fn("ask_user", "Ask the user directly in the BionicForge app UI with clickable buttons (e.g. Yes/No, accept licenses, choose option) or custom text, and wait for their reply.", map[string]any{
			"title":        map[string]any{"type": "string", "description": "Short dialog heading"},
			"question":     map[string]any{"type": "string", "description": "Clear question or confirmation text for the user"},
			"options":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Clickable answer buttons (default [\"Yes\", \"No\"])"},
			"allow_custom": map[string]any{"type": "boolean", "description": "Allow typing a custom answer (default true)"},
		}, []string{"question"}),
		fn("repo_map", "Summarize a repository's structure, file types, and extracted symbols (func/class/type/def) in one call.", map[string]any{
			"path":      map[string]any{"type": "string", "description": "Repo directory (default workspace)"},
			"max_files": map[string]any{"type": "integer", "description": "Max files to index (default 90)"},
		}, []string{}),
		fn("find_files", "Find files by glob/substring pattern inside workspace.", map[string]any{
			"pattern":     map[string]any{"type": "string", "description": "Glob or substring (e.g. *.kt, *tts*)"},
			"path":        map[string]any{"type": "string", "description": "Root directory (default workspace)"},
			"max_results": map[string]any{"type": "integer", "description": "Max results (default 80)"},
		}, []string{"pattern"}),
		fn("git_tool", "Run safe git inspection/sync commands (status, diff, patch, log, branch, remote, pull, clone, commit) on phone or PC.", map[string]any{
			"action": map[string]any{"type": "string", "description": "status|diff|patch|log|branch|remote|pull|clone|commit"},
			"target": map[string]any{"type": "string", "description": "phone (default) or pc"},
			"path":   map[string]any{"type": "string", "description": "Repo path (default workspace)"},
			"args":   map[string]any{"type": "string", "description": "Optional git extra arguments"},
		}, []string{"action"}),
		fn("web_search", "Search the web (DuckDuckGo HTML) for docs, errors, or GitHub repos without API keys.", map[string]any{
			"query":       map[string]any{"type": "string"},
			"max_results": map[string]any{"type": "integer", "description": "Max results (default 6)"},
		}, []string{"query"}),
		fn("read_skill", "List or read SKILL.md workflows in workspace (.agents/skills or .gemini/skills).", map[string]any{
			"name": map[string]any{"type": "string", "description": "'list' or skill folder name"},
		}, []string{"name"}),
		fn("pc_sync", "Transfer binary/text files between Phone and PC via SSH with SHA-256 verification.", map[string]any{
			"direction":   map[string]any{"type": "string", "description": "to_pc or from_pc"},
			"local_path":  map[string]any{"type": "string", "description": "Phone file path"},
			"remote_path": map[string]any{"type": "string", "description": "Windows PC file path"},
		}, []string{"direction", "local_path", "remote_path"}),
		fn("bg_start", "Launch a long-running background task (FFmpeg, TTS, Gradle) on PC (detached WMI) or Phone.", map[string]any{
			"target":  map[string]any{"type": "string", "description": "pc or phone"},
			"command": map[string]any{"type": "string"},
			"cwd":     map[string]any{"type": "string"},
			"name":    map[string]any{"type": "string"},
		}, []string{"target", "command"}),
		fn("bg_logs", "List background tasks or tail output logs + exit status of a task.", map[string]any{
			"task_id":    map[string]any{"type": "string", "description": "'list' or bg_* task ID"},
			"tail_lines": map[string]any{"type": "integer", "description": "Lines from end (default 40)"},
		}, []string{"task_id"}),
		fn("bg_kill", "Stop a running background task on PC or Phone.", map[string]any{
			"task_id": map[string]any{"type": "string"},
		}, []string{"task_id"}),
		fn("schedule_task", "Schedule a delayed notification or command on Phone/PC.", map[string]any{
			"name":      map[string]any{"type": "string"},
			"delay_sec": map[string]any{"type": "integer"},
			"title":     map[string]any{"type": "string"},
			"message":   map[string]any{"type": "string"},
			"command":   map[string]any{"type": "string"},
			"target":    map[string]any{"type": "string", "description": "phone or pc"},
		}, []string{"delay_sec"}),
		fn("android_shizuku", "Run an elevated Android ADB shell command (uid=2000) via Shizuku (logcat, am start, dumpsys, Android/data).", map[string]any{
			"command":     map[string]any{"type": "string"},
			"timeout_sec": map[string]any{"type": "integer"},
		}, []string{"command"}),
		fn("android_install_apk", "Install an APK on the smartphone cleanly via Shizuku (pm install -r -t).", map[string]any{
			"apk_path": map[string]any{"type": "string"},
		}, []string{"apk_path"}),
		fn("plan_steps", "Display or update a live checklist of 3-10 steps inside the current chat card.", map[string]any{
			"steps": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"title":  map[string]any{"type": "string"},
						"status": map[string]any{"type": "string", "description": "pending|in_progress|done|failed|skipped"},
					},
					"required": []string{"title", "status"},
				},
			},
		}, []string{"steps"}),
		fn("delegate_task", "Run an isolated subagent with a fresh context (e.g. analyze a huge repo module) and return a concise summary.", map[string]any{
			"role":   map[string]any{"type": "string", "description": "Short role e.g. 'Repo Analyzer'"},
			"prompt": map[string]any{"type": "string", "description": "Specific research/analysis task"},
		}, []string{"role", "prompt"}),
	}
}

func resolvePath(ws, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "." {
		return ws
	}
	if filepath.IsAbs(raw) {
		return filepath.Clean(raw)
	}
	return filepath.Clean(filepath.Join(ws, raw))
}

func ResolveTitaniumToken(cfg config.Config) string {
	if strings.TrimSpace(cfg.TitaniumToken) != "" {
		return strings.TrimSpace(cfg.TitaniumToken)
	}
	for _, p := range []string{
		filepath.Join(cfg.WorkspaceDir, "avito", ".bridge_token"),
		"/storage/emulated/0/AntigravityWorkspace/avito/.bridge_token",
	} {
		if b, err := os.ReadFile(p); err == nil {
			if tok := strings.TrimSpace(string(b)); tok != "" {
				return tok
			}
		}
	}
	return ""
}

func (r *Runner) Execute(ctx context.Context, name string, rawArgs string) (string, error) {
	var args map[string]any
	if strings.TrimSpace(rawArgs) != "" {
		if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
			return fmt.Sprintf("error: invalid JSON arguments: %v", err), nil
		}
	}
	if args == nil {
		args = map[string]any{}
	}
	cfg := r.Cfg()

	switch name {
	case "list_dir":
		return r.listDir(cfg.WorkspaceDir, strArg(args, "path"), intArg(args, "max_depth", 2)), nil
	case "grep_search":
		return r.grepSearch(cfg.WorkspaceDir, strArg(args, "pattern"), strArg(args, "path")), nil
	case "read_file":
		return r.readFile(cfg.WorkspaceDir, strArg(args, "path"), intArg(args, "start_line", 1), intArg(args, "end_line", 0)), nil
	case "edit_file":
		return r.editFile(cfg.WorkspaceDir, strArg(args, "path"), strArg(args, "target"), strArg(args, "replacement")), nil
	case "write_file":
		return r.writeFile(cfg.WorkspaceDir, strArg(args, "path"), strArg(args, "content")), nil
	case "run_shell":
		return r.runShell(ctx, cfg, strArg(args, "command"), strArg(args, "cwd"), intArg(args, "timeout_sec", 45))
	case "pc_ssh":
		return r.pcSSH(ctx, cfg, strArg(args, "command"), intArg(args, "timeout_sec", 60)), nil
	case "browser_mcp":
		return r.browserMCP(ctx, cfg, strArg(args, "server"), strArg(args, "tool"), args["arguments"]), nil
	case "memory_search":
		res := r.Store.SearchKnowledge(strArg(args, "query"), intArg(args, "top_k", 4))
		if len(res) == 0 {
			return "No matching project memories found.", nil
		}
		var sb strings.Builder
		for _, it := range res {
			fmt.Fprintf(&sb, "- [%s] %s (score=%.2f): %s\n", it.Item.Kind, it.Item.Title, it.Score, it.Item.Content)
		}
		return sb.String(), nil
	case "memory_save":
		it, err := r.Store.AddKnowledge(strArg(args, "kind"), strArg(args, "title"), strArg(args, "content"), filepath.Base(cfg.WorkspaceDir))
		if err != nil {
			return fmt.Sprintf("error saving memory: %v", err), nil
		}
		return fmt.Sprintf("Saved memory %s (%s)", it.ID, it.Title), nil
	case "web_fetch":
		return webFetch(ctx, strArg(args, "url")), nil
	case "download_file":
		return r.downloadFile(ctx, cfg, strArg(args, "url"), strArg(args, "path")), nil
	case "extract_archive":
		return r.extractArchive(cfg, strArg(args, "archive_path"), strArg(args, "dest_dir")), nil
	case "inspect_image":
		return inspectImage(ctx, cfg, strArg(args, "path"), strArg(args, "question")), nil
	case "android_init_project":
		return r.androidInitProject(cfg, args), nil
	case "android_build_apk":
		return r.androidBuildAPK(ctx, cfg, args), nil
	case "ask_user":
		return r.askUser(ctx, args), nil
	case "repo_map":
		return r.repoMap(cfg.WorkspaceDir, strArg(args, "path"), intArg(args, "max_files", 90)), nil
	case "find_files":
		return r.findFiles(cfg.WorkspaceDir, strArg(args, "pattern"), strArg(args, "path"), intArg(args, "max_results", 80)), nil
	case "git_tool":
		return r.gitTool(ctx, cfg, strArg(args, "action"), strArg(args, "target"), strArg(args, "path"), strArg(args, "args")), nil
	case "web_search":
		return webSearch(ctx, strArg(args, "query"), intArg(args, "max_results", 6)), nil
	case "read_skill":
		return r.readSkill(cfg.WorkspaceDir, firstStrArg(args, "name", "query")), nil
	case "pc_sync":
		return r.pcSync(ctx, cfg, strArg(args, "direction"), strArg(args, "local_path"), strArg(args, "remote_path")), nil
	case "bg_start":
		if r.Bg == nil {
			r.Bg = NewBgManager()
		}
		return r.Bg.Start(ctx, r, cfg, strArg(args, "target"), strArg(args, "name"), strArg(args, "command"), strArg(args, "cwd")), nil
	case "bg_logs":
		if r.Bg == nil {
			return "No background tasks recorded yet.", nil
		}
		return r.Bg.Logs(ctx, r, cfg, strArg(args, "task_id"), intArg(args, "tail_lines", 40)), nil
	case "bg_kill":
		if r.Bg == nil {
			return "No background tasks recorded.", nil
		}
		return r.Bg.Kill(ctx, r, cfg, strArg(args, "task_id")), nil
	case "schedule_task":
		return r.scheduleTask(cfg, strArg(args, "name"), intArg(args, "delay_sec", 60), strArg(args, "title"), strArg(args, "message"), strArg(args, "command"), strArg(args, "target")), nil
	case "android_shizuku":
		return r.androidShizuku(ctx, strArg(args, "command"), intArg(args, "timeout_sec", 60)), nil
	case "android_install_apk":
		return r.androidInstallAPK(ctx, cfg.WorkspaceDir, firstStrArg(args, "apk_path", "path")), nil
	case "plan_steps":
		return r.handlePlanSteps(args), nil
	case "delegate_task":
		if r.DelegateFn == nil {
			return "error: delegate_task unavailable in subagent or current mode", nil
		}
		return r.DelegateFn(ctx, strArg(args, "role"), strArg(args, "prompt")), nil
	default:
		return fmt.Sprintf("error: unknown tool %q", name), nil
	}
}

func (r *Runner) listDir(ws, p string, maxDepth int) string {
	root := resolvePath(ws, p)
	if maxDepth < 1 {
		maxDepth = 1
	} else if maxDepth > 4 {
		maxDepth = 4
	}
	var lines []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		if rel == "." {
			return nil
		}
		depth := strings.Count(rel, string(filepath.Separator)) + 1
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			lines = append(lines, rel+"/")
			if depth >= maxDepth {
				return filepath.SkipDir
			}
		} else {
			lines = append(lines, rel)
		}
		if len(lines) >= 150 {
			lines = append(lines, "... (truncated at 150 entries; pass a narrower path)")
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return fmt.Sprintf("error listing %s: %v", root, err)
	}
	if len(lines) == 0 {
		return "(empty directory)"
	}
	return strings.Join(lines, "\n")
}

func (r *Runner) grepSearch(ws, pattern, p string) string {
	if strings.TrimSpace(pattern) == "" {
		return "error: pattern is required"
	}
	root := resolvePath(ws, p)
	re, err := regexp.Compile("(?i)" + pattern)
	useLit := err != nil
	lowPat := strings.ToLower(pattern)

	var hits []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 1024*1024 {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 8192), 256*1024)
		lineNo := 0
		rel, _ := filepath.Rel(ws, path)
		for sc.Scan() {
			lineNo++
			txt := sc.Text()
			if strings.ContainsRune(txt, '\x00') {
				break
			}
			matched := false
			if useLit {
				matched = strings.Contains(strings.ToLower(txt), lowPat)
			} else {
				matched = re.MatchString(txt)
			}
			if matched {
				if len(txt) > 180 {
					txt = txt[:180] + "..."
				}
				hits = append(hits, fmt.Sprintf("%s:%d: %s", rel, lineNo, strings.TrimSpace(txt)))
				if len(hits) >= 40 {
					hits = append(hits, "... (truncated at 40 matches; refine pattern or path)")
					return fs.SkipAll
				}
			}
		}
		return nil
	})
	if len(hits) == 0 {
		return "No matches found."
	}
	return strings.Join(hits, "\n")
}

func (r *Runner) readFile(ws, p string, startLine, endLine int) string {
	fp := resolvePath(ws, p)
	raw, err := os.ReadFile(fp)
	if err != nil {
		return fmt.Sprintf("error reading %s: %v", fp, err)
	}
	maxLines := MaxReadLinesFor(r.ContextWindow)
	maxBytes := MaxReadBytesFor(r.ContextWindow)
	if startLine < 1 {
		startLine = 1
	}
	if endLine <= 0 || endLine-startLine+1 > maxLines {
		endLine = startLine + maxLines - 1
	}
	lines := strings.Split(string(raw), "\n")
	total := len(lines)
	if startLine > total {
		return fmt.Sprintf("start_line %d exceeds total lines (%d)", startLine, total)
	}
	if endLine > total {
		endLine = total
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "File: %s (lines %d-%d of %d)\n", fp, startLine, endLine, total)
	for i := startLine - 1; i < endLine; i++ {
		line := strings.TrimSuffix(lines[i], "\r")
		if sb.Len()+len(line)+16 > maxBytes {
			fmt.Fprintf(&sb, "... (truncated at %d bytes; use start_line=%d to continue)\n", maxBytes, i+1)
			break
		}
		fmt.Fprintf(&sb, "%d: %s\n", i+1, line)
	}
	return sb.String()
}

func (r *Runner) editFile(ws, p, target, replacement string) string {
	fp := resolvePath(ws, p)
	if target == "" {
		return "error: target cannot be empty"
	}
	raw, err := os.ReadFile(fp)
	if err != nil {
		return fmt.Sprintf("error reading %s: %v", fp, err)
	}
	src := string(raw)
	cnt := strings.Count(src, target)
	if cnt == 0 {
		return fmt.Sprintf("error: target snippet not found verbatim in %s", fp)
	}
	if cnt > 1 {
		return fmt.Sprintf("error: target matched %d times in %s; include more surrounding context", cnt, fp)
	}
	updated := strings.Replace(src, target, replacement, 1)
	if err := os.WriteFile(fp, []byte(updated), 0o644); err != nil {
		return fmt.Sprintf("error writing %s: %v", fp, err)
	}
	return fmt.Sprintf("Edited %s successfully (1 replacement).", fp)
}

func (r *Runner) writeFile(ws, p, content string) string {
	fp := resolvePath(ws, p)
	if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
		return fmt.Sprintf("error creating dir: %v", err)
	}
	if err := os.WriteFile(fp, []byte(content), 0o644); err != nil {
		return fmt.Sprintf("error writing %s: %v", fp, err)
	}
	return fmt.Sprintf("Wrote %s (%d bytes).", fp, len(content))
}

func (r *Runner) runShell(ctx context.Context, cfg config.Config, command, cwd string, timeoutSec int) (string, error) {
	if strings.TrimSpace(command) == "" {
		return "error: command is required", nil
	}
	if cfg.ConfirmDestructive && destructiveRe.MatchString(command) && !r.Approved[command] {
		return "", ApprovalError{Command: command}
	}
	if timeoutSec <= 0 {
		timeoutSec = 45
	} else if timeoutSec > 180 {
		timeoutSec = 180
	}
	workDir := resolvePath(cfg.WorkspaceDir, cwd)
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()

	sh := "/system/bin/sh"
	if _, err := os.Stat(sh); err != nil {
		sh = "sh"
	}
	cmd := exec.CommandContext(cctx, sh, "-c", command)
	cmd.Dir = workDir
	if strings.TrimSpace(cfg.ExtraPath) != "" {
		env := os.Environ()
		curPath := os.Getenv("PATH")
		env = append(env, "PATH="+cfg.ExtraPath+":"+curPath)
		cmd.Env = env
	}
	stdin, err1 := cmd.StdinPipe()
	stdout, err2 := cmd.StdoutPipe()
	stderr, err3 := cmd.StderrPipe()
	if err1 != nil || err2 != nil || err3 != nil {
		out, err := cmd.CombinedOutput()
		res := capBytes(string(out), MaxShellOut)
		if err != nil {
			return fmt.Sprintf("exit=%v\n%s", err, res), nil
		}
		if strings.TrimSpace(res) == "" {
			return "(exit 0, no output)", nil
		}
		return res, nil
	}
	if err := cmd.Start(); err != nil {
		return fmt.Sprintf("exit=%v", err), nil
	}
	outStr, err := runInteractivePipes(
		ctx,
		command,
		time.Duration(timeoutSec)*time.Second,
		r.PromptFn,
		stdin,
		stdout,
		stderr,
		cmd.Wait,
		func() {
			_ = stdin.Close()
			cancel()
		},
	)
	res := capBytes(outStr, MaxShellOutFor(r.ContextWindow))
	if err != nil {
		return fmt.Sprintf("exit=%v\n%s", err, res), nil
	}
	if strings.TrimSpace(res) == "" {
		return "(exit 0, no output)", nil
	}
	return res, nil
}

func (r *Runner) pcSSH(ctx context.Context, cfg config.Config, command string, timeoutSec int) string {
	if strings.TrimSpace(command) == "" {
		return "error: command is required"
	}
	if strings.TrimSpace(cfg.SSHHost) == "" || strings.TrimSpace(cfg.SSHUser) == "" {
		return "error: SSHHost / SSHUser not configured in Settings"
	}
	keyPath := cfg.SSHKeyPath
	rawKey, err := os.ReadFile(keyPath)
	if err != nil {
		return fmt.Sprintf("error: cannot read SSH private key at %s (%v). Generate or import a key in Drawer -> PC SSH.", keyPath, err)
	}
	signer, err := ssh.ParsePrivateKey(rawKey)
	if err != nil {
		return fmt.Sprintf("error parsing SSH key: %v", err)
	}
	if timeoutSec <= 0 {
		timeoutSec = 60
	} else if timeoutSec > 240 {
		timeoutSec = 240
	}
	sshCfg := &ssh.ClientConfig{
		User:            cfg.SSHUser,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // Trusted home LAN host
		Timeout:         10 * time.Second,
	}
	addr := cfg.SSHHost
	if !strings.Contains(addr, ":") {
		addr += ":22"
	}
	client, err := ssh.Dial("tcp", addr, sshCfg)
	if err != nil {
		if strings.Contains(err.Error(), "unable to authenticate") {
			return fmt.Sprintf("SSH auth rejected for %s@%s. Open BionicForge Settings -> Копировать команду для ПК and run it once on the Windows PC to authorize BionicForge's public key.", cfg.SSHUser, addr)
		}
		return fmt.Sprintf("SSH dial error (%s): %v", addr, err)
	}
	defer client.Close()

	sess, err := client.NewSession()
	if err != nil {
		return fmt.Sprintf("SSH session error: %v", err)
	}
	defer sess.Close()

	stdin, err1 := sess.StdinPipe()
	stdout, err2 := sess.StdoutPipe()
	stderr, err3 := sess.StderrPipe()
	if err1 != nil || err2 != nil || err3 != nil {
		type resMsg struct {
			out []byte
			err error
		}
		ch := make(chan resMsg, 1)
		go func() {
			o, e := sess.CombinedOutput(command)
			ch <- resMsg{o, e}
		}()
		select {
		case <-ctx.Done():
			return "SSH command cancelled"
		case <-time.After(time.Duration(timeoutSec) * time.Second):
			return fmt.Sprintf("SSH command timed out after %ds", timeoutSec)
		case res := <-ch:
			txt := capBytes(string(res.out), MaxShellOut)
			if res.err != nil {
				return fmt.Sprintf("exit=%v\n%s", res.err, txt)
			}
			if strings.TrimSpace(txt) == "" {
				return "(SSH exit 0, no output)"
			}
			return txt
		}
	}

	if err := sess.Start(command); err != nil {
		return fmt.Sprintf("SSH start error: %v", err)
	}
	rawOut, runErr := runInteractivePipes(
		ctx,
		command,
		time.Duration(timeoutSec)*time.Second,
		r.PromptFn,
		stdin,
		stdout,
		stderr,
		sess.Wait,
		func() {
			_ = stdin.Close()
			_ = sess.Signal(ssh.SIGINT)
			_ = sess.Close()
		},
	)
	txt := capBytes(rawOut, MaxShellOutFor(r.ContextWindow))
	if runErr != nil {
		return fmt.Sprintf("exit=%v\n%s", runErr, txt)
	}
	if strings.TrimSpace(txt) == "" {
		return "(SSH exit 0, no output)"
	}
	return txt
}

func (r *Runner) browserMCP(ctx context.Context, cfg config.Config, server, toolName string, arguments any) string {
	var url, tok string
	srvKey := strings.ToLower(strings.TrimSpace(server))
	switch srvKey {
	case "tubepilot":
		url = cfg.TubePilotURL
	case "titanium":
		url = cfg.TitaniumURL
		tok = ResolveTitaniumToken(cfg)
	default:
		for _, cm := range cfg.CustomMCP {
			if strings.EqualFold(strings.TrimSpace(cm.Name), srvKey) {
				url = strings.TrimSpace(cm.URL)
				tok = strings.TrimSpace(cm.Token)
				break
			}
		}
		if url == "" {
			return fmt.Sprintf("error: unknown MCP server %q (configure custom MCP servers in Settings, or use 'tubepilot'/'titanium')", server)
		}
	}
	if url == "" {
		return "error: MCP URL not configured"
	}

	rpcBody := map[string]any{"jsonrpc": "2.0", "id": 1}
	if strings.EqualFold(toolName, "list") || toolName == "" {
		rpcBody["method"] = "tools/list"
		rpcBody["params"] = map[string]any{}
	} else {
		if arguments == nil {
			arguments = map[string]any{}
		}
		rpcBody["method"] = "tools/call"
		rpcBody["params"] = map[string]any{
			"name":      toolName,
			"arguments": arguments,
		}
	}
	raw, _ := json.Marshal(rpcBody)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(raw))
	if err != nil {
		return fmt.Sprintf("error: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	c := &http.Client{Timeout: 25 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Sprintf("MCP connection error (%s): %v", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	txt := string(body)
	// Handle SSE wrapper from MCP Streamable HTTP if present
	if strings.Contains(txt, "\ndata:") || strings.HasPrefix(txt, "data:") {
		for _, line := range strings.Split(txt, "\n") {
			if strings.HasPrefix(line, "data:") {
				cand := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				if cand != "" {
					txt = cand
				}
			}
		}
	}
	return capBytes(txt, MaxWebBytes)
}

var htmlTagRe = regexp.MustCompile(`<[^>]+>`)
var scriptRe = regexp.MustCompile(`(?is)<script[^>]*>.*?</script>`)
var styleRe = regexp.MustCompile(`(?is)<style[^>]*>.*?</style>`)
var spaceRe = regexp.MustCompile(`[ \t\r\f\v]+`)
var nlRe = regexp.MustCompile(`\n{3,}`)

func webFetch(ctx context.Context, url string) string {
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return "error: url must start with http:// or https://"
	}
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return fmt.Sprintf("error: %v", err)
	}
	req.Header.Set("User-Agent", "BionicForge/1.0")
	c := &http.Client{Timeout: 15 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Sprintf("fetch error: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	txt := string(b)
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "html") {
		txt = scriptRe.ReplaceAllString(txt, " ")
		txt = styleRe.ReplaceAllString(txt, " ")
		txt = htmlTagRe.ReplaceAllString(txt, "\n")
		txt = spaceRe.ReplaceAllString(txt, " ")
		txt = nlRe.ReplaceAllString(txt, "\n\n")
	}
	return fmt.Sprintf("HTTP %d\n%s", resp.StatusCode, capBytes(strings.TrimSpace(txt), MaxWebBytes))
}

func TestSSHConnection(ctx context.Context, cfg config.Config) string {
	r := &Runner{Cfg: func() config.Config { return cfg }}
	return r.pcSSH(ctx, cfg, "Write-Output \"OK:$env:COMPUTERNAME:$env:USERNAME\"", 12)
}

func (r *Runner) downloadFile(ctx context.Context, cfg config.Config, rawURL, rawPath string) string {
	rawURL = strings.TrimSpace(rawURL)
	if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
		return "error: url must start with http:// or https://"
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Sprintf("error parsing url: %v", err)
	}

	dest := strings.TrimSpace(rawPath)
	dlDir := "/storage/emulated/0/Download"
	if _, stErr := os.Stat(dlDir); stErr != nil {
		dlDir = cfg.WorkspaceDir
	}
	fname := path.Base(u.Path)
	if fname == "" || fname == "." || fname == "/" {
		fname = "downloaded.bin"
	}
	if dest == "" {
		dest = filepath.Join(dlDir, fname)
	} else if strings.HasSuffix(dest, "/") {
		dest = filepath.Join(resolvePath(cfg.WorkspaceDir, dest), fname)
	} else {
		dest = resolvePath(cfg.WorkspaceDir, dest)
	}

	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Sprintf("error creating directory for %s: %v", dest, err)
	}

	dlCtx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(dlCtx, "GET", rawURL, nil)
	if err != nil {
		return fmt.Sprintf("error creating request: %v", err)
	}
	req.Header.Set("User-Agent", "BionicForge/1.0.3")
	c := &http.Client{Timeout: 180 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Sprintf("download error: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Sprintf("download failed HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}

	part := dest + ".part"
	f, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Sprintf("error opening %s: %v", part, err)
	}
	hasher := sha256.New()
	const maxDownloadBytes = 256 * 1024 * 1024
	n, copyErr := io.Copy(io.MultiWriter(f, hasher), io.LimitReader(resp.Body, maxDownloadBytes))
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(part)
		return fmt.Sprintf("download write error: copy=%v close=%v", copyErr, closeErr)
	}
	if err := os.Rename(part, dest); err != nil {
		_ = os.Remove(part)
		return fmt.Sprintf("rename error: %v", err)
	}
	return fmt.Sprintf("Downloaded %d bytes to %s (HTTP %d, content-type=%s, sha256=%s)",
		n, dest, resp.StatusCode, resp.Header.Get("Content-Type"), hex.EncodeToString(hasher.Sum(nil))[:16])
}

func (r *Runner) extractArchive(cfg config.Config, rawArchive, rawDest string) string {
	archPath := resolvePath(cfg.WorkspaceDir, rawArchive)
	if archPath == "" {
		return "error: archive_path is required"
	}
	lower := strings.ToLower(archPath)
	destDir := strings.TrimSpace(rawDest)
	if destDir == "" {
		base := archPath
		for _, ext := range []string{".tar.gz", ".tgz", ".tar", ".zip"} {
			if strings.HasSuffix(lower, ext) {
				base = archPath[:len(archPath)-len(ext)]
				break
			}
		}
		destDir = base
	} else {
		destDir = resolvePath(cfg.WorkspaceDir, destDir)
	}
	cleanDest := filepath.Clean(destDir)
	if err := os.MkdirAll(cleanDest, 0o755); err != nil {
		return fmt.Sprintf("error creating dest_dir %s: %v", cleanDest, err)
	}

	const maxFiles = 10000
	const maxTotalBytes int64 = 512 * 1024 * 1024
	var filesCount int
	var totalBytes int64

	safeTarget := func(rel string) (string, error) {
		rel = strings.TrimLeft(filepath.Clean(rel), "/\\")
		target := filepath.Join(cleanDest, rel)
		if target != cleanDest && !strings.HasPrefix(target, cleanDest+string(os.PathSeparator)) {
			return "", fmt.Errorf("unsafe archive path %q", rel)
		}
		return target, nil
	}

	if strings.HasSuffix(lower, ".zip") {
		zr, err := zip.OpenReader(archPath)
		if err != nil {
			return fmt.Sprintf("error opening zip %s: %v", archPath, err)
		}
		defer zr.Close()
		for _, f := range zr.File {
			target, err := safeTarget(f.Name)
			if err != nil {
				return err.Error()
			}
			if f.FileInfo().IsDir() {
				_ = os.MkdirAll(target, 0o755)
				continue
			}
			filesCount++
			if filesCount > maxFiles {
				return fmt.Sprintf("error: archive exceeds %d files limit", maxFiles)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return fmt.Sprintf("mkdir error: %v", err)
			}
			rc, err := f.Open()
			if err != nil {
				return fmt.Sprintf("zip entry open error: %v", err)
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if err != nil {
				rc.Close()
				return fmt.Sprintf("write error %s: %v", target, err)
			}
			n, cpErr := io.Copy(out, io.LimitReader(rc, maxTotalBytes-totalBytes+1))
			out.Close()
			rc.Close()
			if cpErr != nil {
				return fmt.Sprintf("extract error: %v", cpErr)
			}
			totalBytes += n
			if totalBytes > maxTotalBytes {
				return "error: extracted payload exceeds 512 MB limit"
			}
		}
		return fmt.Sprintf("Extracted %d files (%d bytes) from %s to %s", filesCount, totalBytes, archPath, cleanDest)
	}

	if strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") || strings.HasSuffix(lower, ".tar") {
		f, err := os.Open(archPath)
		if err != nil {
			return fmt.Sprintf("error opening %s: %v", archPath, err)
		}
		defer f.Close()
		var trReader io.Reader = f
		if strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") {
			gz, err := gzip.NewReader(f)
			if err != nil {
				return fmt.Sprintf("gzip error: %v", err)
			}
			defer gz.Close()
			trReader = gz
		}
		tr := tar.NewReader(trReader)
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Sprintf("tar error: %v", err)
			}
			target, err := safeTarget(hdr.Name)
			if err != nil {
				return err.Error()
			}
			if hdr.Typeflag == tar.TypeDir {
				_ = os.MkdirAll(target, 0o755)
				continue
			}
			if hdr.Typeflag != tar.TypeReg {
				continue
			}
			filesCount++
			if filesCount > maxFiles {
				return fmt.Sprintf("error: archive exceeds %d files limit", maxFiles)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return fmt.Sprintf("mkdir error: %v", err)
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if err != nil {
				return fmt.Sprintf("write error %s: %v", target, err)
			}
			n, cpErr := io.Copy(out, io.LimitReader(tr, maxTotalBytes-totalBytes+1))
			out.Close()
			if cpErr != nil {
				return fmt.Sprintf("extract error: %v", cpErr)
			}
			totalBytes += n
			if totalBytes > maxTotalBytes {
				return "error: extracted payload exceeds 512 MB limit"
			}
		}
		return fmt.Sprintf("Extracted %d files (%d bytes) from %s to %s", filesCount, totalBytes, archPath, cleanDest)
	}

	return fmt.Sprintf("error: unsupported archive format for %s (supported: .zip, .tar.gz, .tgz, .tar)", archPath)
}

func inspectImage(ctx context.Context, cfg config.Config, rawPath, question string) string {
	p := resolvePath(cfg.WorkspaceDir, rawPath)
	raw, err := os.ReadFile(p)
	if err != nil {
		return fmt.Sprintf("error reading image %s: %v", p, err)
	}
	if len(raw) > 12*1024*1024 {
		return fmt.Sprintf("error: image %s exceeds 12 MB limit (%d bytes)", p, len(raw))
	}
	q := strings.TrimSpace(question)
	if q == "" {
		q = "Describe everything clearly shown in this image, including any visible UI elements, errors, and text."
	}
	normQ := strings.Join(strings.Fields(strings.ToLower(q)), " ")
	imgSum := sha256.Sum256(raw)
	qSum := sha256.Sum256([]byte(normQ))
	cacheKey := hex.EncodeToString(imgSum[:]) + ":" + hex.EncodeToString(qSum[:12])
	if cached, ok := lookupVisionCache(cfg.DataDir, cacheKey); ok {
		return "[Vision cached]\n" + cached
	}

	dataURL := encodeVisionDataURL(raw, p)
	rep := router.ProbeAll(cfg, ResolveTitaniumToken(cfg))
	target, err := router.ResolveTarget(cfg, rep, "auto", true)
	if err != nil {
		return fmt.Sprintf("error resolving Vision backend: %v", err)
	}
	if !target.Vision {
		return fmt.Sprintf("error: resolved model %s (%s) does not support image input", target.ModelID, target.Backend)
	}
	timeoutSec := cfg.VisionTimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = 240
	}
	visCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()
	res, err := router.StreamChat(visCtx, target, router.ChatRequest{
		Model: target.ModelID,
		Messages: []memory.Message{{
			Role: "user",
			Content: []any{
				map[string]any{"type": "text", "text": q},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": dataURL}},
			},
		}},
		MaxTokens: 1024,
		Stream:    false,
	}, nil)
	if err != nil {
		return fmt.Sprintf("vision error (%s): %v", target.ModelID, err)
	}
	ans := strings.TrimSpace(res.Content)
	if ans == "" {
		ans = strings.TrimSpace(res.ReasoningContent)
	}
	if ans != "" {
		saveVisionCache(cfg.DataDir, cacheKey, ans)
	}
	return fmt.Sprintf("[Vision %s/%s]\n%s", target.Backend, target.ModelID, ans)
}

var visionCacheMu sync.Mutex

type visionCacheEntry struct {
	Key       string `json:"key"`
	Answer    string `json:"answer"`
	UpdatedAt int64  `json:"updated_at"`
}

func loadVisionCacheLocked(path string) []visionCacheEntry {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var entries []visionCacheEntry
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	return entries
}

func lookupVisionCache(dataDir, key string) (string, bool) {
	if strings.TrimSpace(dataDir) == "" {
		return "", false
	}
	visionCacheMu.Lock()
	defer visionCacheMu.Unlock()
	p := filepath.Join(dataDir, "vision_cache.json")
	entries := loadVisionCacheLocked(p)
	for i := range entries {
		if entries[i].Key == key && strings.TrimSpace(entries[i].Answer) != "" {
			entries[i].UpdatedAt = time.Now().UnixNano()
			if b, err := json.Marshal(entries); err == nil {
				_ = os.WriteFile(p, b, 0o644)
			}
			return entries[i].Answer, true
		}
	}
	return "", false
}

func saveVisionCache(dataDir, key, answer string) {
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(answer) == "" {
		return
	}
	visionCacheMu.Lock()
	defer visionCacheMu.Unlock()
	_ = os.MkdirAll(dataDir, 0o755)
	p := filepath.Join(dataDir, "vision_cache.json")
	entries := loadVisionCacheLocked(p)
	now := time.Now().UnixNano()
	updated := false
	for i := range entries {
		if entries[i].Key == key {
			entries[i].Answer = answer
			entries[i].UpdatedAt = now
			updated = true
			break
		}
	}
	if !updated {
		entries = append(entries, visionCacheEntry{Key: key, Answer: answer, UpdatedAt: now})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].UpdatedAt > entries[j].UpdatedAt
	})
	const maxEntries = 200
	const maxBytes = 10 * 1024 * 1024
	if len(entries) > maxEntries {
		entries = entries[:maxEntries]
	}
	for len(entries) > 0 {
		b, err := json.Marshal(entries)
		if err == nil && len(b) <= maxBytes {
			_ = os.WriteFile(p, b, 0o644)
			return
		}
		entries = entries[:len(entries)-1]
	}
}

func encodeVisionDataURL(raw []byte, path string) string {
	// Downscale large JPEG/PNG images to max 1024px so local LLMs stay fast and within payload limits.
	if img, _, err := image.Decode(bytes.NewReader(raw)); err == nil {
		b := img.Bounds()
		w, h := b.Dx(), b.Dy()
		const maxDim = 1024
		if w > maxDim || h > maxDim || len(raw) > 800*1024 {
			nw, nh := w, h
			if w > maxDim || h > maxDim {
				if w >= h {
					nh = max(1, h*maxDim/w)
					nw = maxDim
				} else {
					nw = max(1, w*maxDim/h)
					nh = maxDim
				}
			}
			dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
			for y := 0; y < nh; y++ {
				sy := b.Min.Y + y*h/nh
				for x := 0; x < nw; x++ {
					sx := b.Min.X + x*w/nw
					dst.Set(x, y, img.At(sx, sy))
				}
			}
			var out bytes.Buffer
			if jpeg.Encode(&out, dst, &jpeg.Options{Quality: 85}) == nil {
				return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(out.Bytes())
			}
		}
	}
	mime := "image/jpeg"
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".png":
		mime = "image/png"
	case ".webp":
		mime = "image/webp"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw)
}

func (r *Runner) handlePlanSteps(args map[string]any) string {
	rawSteps, ok := args["steps"].([]any)
	if !ok {
		return "error: steps array is required"
	}
	var steps []PlanStep
	for _, item := range rawSteps {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		title, _ := m["title"].(string)
		status, _ := m["status"].(string)
		if strings.TrimSpace(title) == "" {
			continue
		}
		if status == "" {
			status = "pending"
		}
		steps = append(steps, PlanStep{Title: strings.TrimSpace(title), Status: strings.TrimSpace(status)})
	}
	if len(steps) == 0 {
		return "error: steps cannot be empty"
	}
	if r.PlanFn != nil {
		r.PlanFn(steps)
	}
	b, _ := json.Marshal(steps)
	return "Updated plan_steps: " + string(b)
}

func capBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	half := max / 2
	return s[:half] + "\n\n... [truncated] ...\n\n" + s[len(s)-half:]
}

func strArg(m map[string]any, k string) string {
	if v, ok := m[k].(string); ok {
		return v
	}
	return ""
}

func intArg(m map[string]any, k string, def int) int {
	switch v := m[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	default:
		return def
	}
}
