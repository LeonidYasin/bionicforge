package tools

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"bionicforge/internal/config"
)

var (
	repoSkipDirs = map[string]bool{
		".git": true, "build": true, ".gradle": true, ".kotlin": true,
		"node_modules": true, "vendor": true, "__pycache__": true, ".pytest_cache": true,
		".venv": true, "venv": true, "dist": true, "target": true, ".idea": true,
	}
	symbolLineRe = regexp.MustCompile(`^(?:export\s+(?:default\s+)?)?(?:async\s+)?(?:pub\s+)?(?:public\s+|private\s+|protected\s+|internal\s+|open\s+|abstract\s+|final\s+|static\s+|override\s+)*(?:func|type|class|interface|object|enum|struct|trait|impl|def|fn|const|module)\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	goMethodRe   = regexp.MustCompile(`^func\s+\([^)]+\)\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
)

func (r *Runner) repoMap(ws, rawPath string, maxFiles int) string {
	root := resolvePath(ws, rawPath)
	if maxFiles <= 0 || maxFiles > 200 {
		maxFiles = 90
	}

	type fileEntry struct {
		rel     string
		size    int64
		symbols []string
	}
	var files []fileEntry
	extCounts := map[string]int{}
	dirSet := map[string]bool{}
	totalFiles := 0

	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if repoSkipDirs[name] && p != root {
				return filepath.SkipDir
			}
			rel, _ := filepath.Rel(root, p)
			if rel != "." && strings.Count(rel, string(filepath.Separator)) <= 2 {
				dirSet[filepath.ToSlash(rel)] = true
			}
			return nil
		}
		totalFiles++
		ext := strings.ToLower(filepath.Ext(name))
		if ext == "" {
			ext = name
		}
		extCounts[ext]++

		if len(files) >= maxFiles {
			return nil
		}
		if !isCodeOrDocExt(ext, name) {
			return nil
		}
		info, _ := d.Info()
		var sz int64
		if info != nil {
			sz = info.Size()
		}
		rel, _ := filepath.Rel(root, p)
		syms := extractTopSymbols(p, 220, 12)
		files = append(files, fileEntry{
			rel:     filepath.ToSlash(rel),
			size:    sz,
			symbols: syms,
		})
		return nil
	})

	var sb strings.Builder
	fmt.Fprintf(&sb, "Repo Map: %s (total_files=%d, shown=%d)\n", root, totalFiles, len(files))

	type kv struct {
		k string
		v int
	}
	var exts []kv
	for k, v := range extCounts {
		exts = append(exts, kv{k, v})
	}
	sort.Slice(exts, func(i, j int) bool { return exts[i].v > exts[j].v })
	if len(exts) > 8 {
		exts = exts[:8]
	}
	var langParts []string
	for _, e := range exts {
		langParts = append(langParts, fmt.Sprintf("%s:%d", e.k, e.v))
	}
	if len(langParts) > 0 {
		fmt.Fprintf(&sb, "Types: %s\n", strings.Join(langParts, ", "))
	}

	var dirs []string
	for d := range dirSet {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	if len(dirs) > 25 {
		dirs = dirs[:25]
	}
	if len(dirs) > 0 {
		fmt.Fprintf(&sb, "Dirs: %s\n", strings.Join(dirs, ", "))
	}

	sb.WriteString("\nFiles & Symbols:\n")
	for _, f := range files {
		if len(f.symbols) > 0 {
			fmt.Fprintf(&sb, "- %s (%dB): %s\n", f.rel, f.size, strings.Join(f.symbols, ", "))
		} else {
			fmt.Fprintf(&sb, "- %s (%dB)\n", f.rel, f.size)
		}
		if sb.Len() > 14*1024 {
			sb.WriteString("... [map truncated cleanly; use find_files or repo_map on a subdir]\n")
			break
		}
	}
	return sb.String()
}

func isCodeOrDocExt(ext, name string) bool {
	switch ext {
	case ".go", ".kt", ".kts", ".java", ".py", ".js", ".ts", ".tsx", ".jsx",
		".c", ".cpp", ".cc", ".h", ".hpp", ".rs", ".sh", ".ps1", ".md",
		".yaml", ".yml", ".json", ".toml", ".xml", ".sql", ".lean", ".css", ".html":
		return true
	}
	ln := strings.ToLower(name)
	return ln == "dockerfile" || ln == "makefile" || ln == "agents.md" || ln == "readme.md"
}

func extractTopSymbols(path string, maxScanLines, maxSyms int) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 4096), 64*1024)
	var syms []string
	seen := map[string]bool{}
	lineNo := 0
	for sc.Scan() && lineNo < maxScanLines && len(syms) < maxSyms {
		lineNo++
		t := strings.TrimSpace(sc.Text())
		if t == "" || strings.HasPrefix(t, "//") || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "*") {
			continue
		}
		var name string
		if m := goMethodRe.FindStringSubmatch(t); len(m) > 1 {
			name = m[1] + "()"
		} else if m := symbolLineRe.FindStringSubmatch(t); len(m) > 1 {
			name = m[1]
		}
		if name != "" && !seen[name] {
			seen[name] = true
			syms = append(syms, name)
		}
	}
	return syms
}

func (r *Runner) findFiles(ws, pattern, rawPath string, maxRes int) string {
	root := resolvePath(ws, rawPath)
	if maxRes <= 0 || maxRes > 200 {
		maxRes = 80
	}
	pat := strings.ToLower(strings.TrimSpace(pattern))
	var matches []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if repoSkipDirs[d.Name()] && p != root {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		slashRel := filepath.ToSlash(rel)
		if pat == "" {
			matches = append(matches, slashRel)
		} else {
			lowName := strings.ToLower(d.Name())
			lowRel := strings.ToLower(slashRel)
			ok, _ := filepath.Match(pat, lowName)
			if !ok {
				ok, _ = filepath.Match(pat, lowRel)
			}
			if ok || strings.Contains(lowRel, pat) {
				matches = append(matches, slashRel)
			}
		}
		if len(matches) >= maxRes {
			return filepath.SkipAll
		}
		return nil
	})
	if len(matches) == 0 {
		return "No files matched."
	}
	return strings.Join(matches, "\n")
}

func (r *Runner) gitTool(ctx context.Context, cfg config.Config, action, target, rawPath, extraArgs string) string {
	act := strings.ToLower(strings.TrimSpace(action))
	allowed := map[string]string{
		"status": "status -sb",
		"diff":   "diff --stat",
		"patch":  "diff",
		"log":    "log -n 15 --oneline",
		"branch": "branch -a",
		"remote": "remote -v",
		"pull":   "pull --ff-only",
		"clone":  "clone",
		"commit": "commit",
	}
	baseCmd, ok := allowed[act]
	if !ok {
		return "error: action must be status, diff, patch, log, branch, remote, pull, clone, or commit"
	}
	gitSub := baseCmd
	if strings.TrimSpace(extraArgs) != "" {
		if act == "diff" || act == "patch" || act == "log" || act == "clone" || act == "commit" || act == "branch" {
			gitSub = baseCmd + " " + extraArgs
		} else {
			gitSub = baseCmd + " " + extraArgs
		}
	}

	if strings.EqualFold(strings.TrimSpace(target), "pc") {
		dir := strings.TrimSpace(rawPath)
		if dir == "" {
			return r.pcSSH(ctx, cfg, "git "+gitSub, 60)
		}
		escaped := strings.ReplaceAll(dir, "'", "''")
		return r.pcSSH(ctx, cfg, fmt.Sprintf("Set-Location -LiteralPath '%s'; git %s", escaped, gitSub), 60)
	}

	repoDir := resolvePath(cfg.WorkspaceDir, rawPath)
	env := append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	if pref := os.Getenv("PREFIX"); pref != "" {
		cert := filepath.Join(pref, "etc", "tls", "cert.pem")
		if _, err := os.Stat(cert); err == nil {
			env = append(env, "GIT_SSL_CAINFO="+cert)
		}
	}

	gitBin, err := exec.LookPath("git")
	if err != nil {
		return fmt.Sprintf("local git not installed on phone (%v). Pass target='pc' to run git on PC via pc_ssh, or read files via read_file/grep_search.", err)
	}

	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, gitBin, append([]string{"-c", "safe.directory=" + repoDir, "-C", repoDir}, splitSimpleArgs(gitSub)...)...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	res := capBytes(string(out), MaxShellOutFor(r.ContextWindow))
	if err != nil {
		return fmt.Sprintf("exit=%v\n%s", err, res)
	}
	if strings.TrimSpace(res) == "" {
		return "(git exit 0, no output)"
	}
	return res
}

func splitSimpleArgs(s string) []string {
	var args []string
	var cur strings.Builder
	var quote rune
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
		case r == ' ' || r == '\t':
			if cur.Len() > 0 {
				args = append(args, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		args = append(args, cur.String())
	}
	return args
}

var (
	ddgLinkRe    = regexp.MustCompile(`(?is)<a[^>]*class="result__a"[^>]*href="([^"]+)"[^>]*>(.*?)</a>`)
	ddgSnippetRe = regexp.MustCompile(`(?is)<a[^>]*class="result__snippet"[^>]*>(.*?)</a>|<div[^>]*class="result__snippet"[^>]*>(.*?)</div>`)
)

func webSearch(ctx context.Context, query string, maxResults int) string {
	q := strings.TrimSpace(query)
	if q == "" {
		return "error: query is required"
	}
	if maxResults <= 0 || maxResults > 10 {
		maxResults = 6
	}
	endpoint := "https://html.duckduckgo.com/html/?q=" + url.QueryEscape(q)
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return fmt.Sprintf("error: %v", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 Chrome/126.0 Mobile Safari/537.36")
	c := &http.Client{Timeout: 15 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Sprintf("web_search error: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	html := string(body)

	links := ddgLinkRe.FindAllStringSubmatch(html, maxResults*2)
	snips := ddgSnippetRe.FindAllStringSubmatch(html, maxResults*2)
	if len(links) == 0 {
		return fmt.Sprintf("No search results parsed (HTTP %d). Try web_fetch directly or browser_mcp.", resp.StatusCode)
	}
	var sb strings.Builder
	count := 0
	for i, m := range links {
		if count >= maxResults {
			break
		}
		rawURL := m[1]
		if u, err := url.Parse(rawURL); err == nil {
			if uddg := u.Query().Get("uddg"); uddg != "" {
				rawURL = uddg
			}
		}
		title := cleanHTMLText(m[2])
		snip := ""
		if i < len(snips) {
			snip = cleanHTMLText(snips[i][1] + snips[i][2])
		}
		count++
		fmt.Fprintf(&sb, "%d. %s\n   URL: %s\n", count, title, rawURL)
		if snip != "" {
			fmt.Fprintf(&sb, "   %s\n", snip)
		}
	}
	return sb.String()
}

func cleanHTMLText(s string) string {
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", "\"", "&#x27;", "'", "&#39;", "'", "&nbsp;", " ").Replace(s)
	return strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
}

type SkillMeta struct {
	Name string
	Path string
	Desc string
}

func DiscoverSkills(ws string) []SkillMeta {
	roots := []string{
		filepath.Join(ws, ".agents", "skills"),
		filepath.Join(ws, ".gemini", "skills"),
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		roots = append(roots, filepath.Join(home, ".gemini", "config", "skills"), filepath.Join(home, ".agents", "skills"))
	}
	seen := map[string]bool{}
	var out []SkillMeta
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if !ent.IsDir() {
				continue
			}
			p := filepath.Join(root, ent.Name(), "SKILL.md")
			raw, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			name := ent.Name()
			if seen[name] {
				continue
			}
			seen[name] = true
			desc := extractSkillDesc(string(raw))
			out = append(out, SkillMeta{Name: name, Path: p, Desc: desc})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func extractSkillDesc(md string) string {
	for _, ln := range strings.Split(md, "\n") {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(strings.ToLower(t), "description:") {
			return strings.TrimSpace(strings.TrimPrefix(t[len("description:"):], ":"))
		}
	}
	return ""
}

func ReadWorkspaceAgentsNote(ws string) string {
	for _, cand := range []string{
		filepath.Join(ws, "AGENTS.md"),
	} {
		if raw, err := os.ReadFile(cand); err == nil && len(raw) > 0 {
			return capBytes(string(raw), 1800)
		}
	}
	return ""
}

func ReadHotPromptExtras(ws, dataDir string) string {
	var parts []string
	seen := map[string]bool{}
	for _, cand := range []string{
		filepath.Join(ws, ".bionicforge", "prompt.md"),
		filepath.Join(ws, "bionicforge", ".bionicforge", "prompt.md"),
		filepath.Join(dataDir, "prompt_extra.md"),
	} {
		if cand == "" || seen[cand] {
			continue
		}
		seen[cand] = true
		if raw, err := os.ReadFile(cand); err == nil {
			txt := strings.TrimSpace(string(raw))
			if txt != "" {
				parts = append(parts, capBytes(txt, 2400))
			}
		}
	}
	return strings.Join(parts, "\n\n")
}

func (r *Runner) readSkill(ws, nameOrQuery string) string {
	skills := DiscoverSkills(ws)
	if len(skills) == 0 {
		return "No SKILL.md files found in workspace (.agents/skills or .gemini/skills)."
	}
	q := strings.ToLower(strings.TrimSpace(nameOrQuery))
	if q == "" || q == "list" {
		var sb strings.Builder
		for _, sk := range skills {
			fmt.Fprintf(&sb, "- %s (%s): %s\n", sk.Name, sk.Path, capBytes(sk.Desc, 140))
		}
		return sb.String()
	}
	for _, sk := range skills {
		if strings.ToLower(sk.Name) == q || strings.Contains(strings.ToLower(sk.Name), q) {
			raw, err := os.ReadFile(sk.Path)
			if err != nil {
				return fmt.Sprintf("error reading %s: %v", sk.Path, err)
			}
			return fmt.Sprintf("[Skill %s — %s]\n%s", sk.Name, sk.Path, capBytes(string(raw), MaxReadBytesFor(r.ContextWindow)))
		}
	}
	return fmt.Sprintf("Skill %q not found. Call read_skill with name='list' to inspect available skills.", nameOrQuery)
}
