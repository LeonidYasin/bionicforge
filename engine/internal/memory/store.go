package memory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

type Message struct {
	Role             string     `json:"role"`
	Content          any        `json:"content"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string     `json:"tool_call_id,omitempty"`
	Name             string     `json:"name,omitempty"`
	Timestamp        int64      `json:"ts,omitempty"`
}

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

type ToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type Session struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Workspace string    `json:"workspace"`
	Model     string    `json:"model"`
	Summary   string    `json:"summary,omitempty"`
	Messages  []Message `json:"messages"`
	UpdatedAt int64     `json:"updated_at"`
	CreatedAt int64     `json:"created_at"`
}

type KnowledgeItem struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"` // lesson | fact | doc
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Project   string    `json:"project,omitempty"`
	Hits      int       `json:"hits"`
	CreatedAt int64     `json:"created_at"`
	Embedding []float32 `json:"embedding,omitempty"`
}

type SearchResult struct {
	Item  KnowledgeItem `json:"item"`
	Score float64       `json:"score"`
}

type Store struct {
	mu        sync.RWMutex
	baseDir   string
	backupDir string
	embedURL  string
	client    *http.Client
	items     []KnowledgeItem
}

func NewStore(dataDir, embedURL string) (*Store, error) {
	s := &Store{
		baseDir:  dataDir,
		embedURL: strings.TrimRight(embedURL, "/"),
		client:   &http.Client{Timeout: 3 * time.Second},
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "sessions"), 0o700); err != nil {
		return nil, err
	}
	_ = s.loadKnowledge()
	return s, nil
}

func (s *Store) SetEmbedURL(u string) {
	s.mu.Lock()
	s.embedURL = strings.TrimRight(u, "/")
	s.mu.Unlock()
}

func (s *Store) SetBackupDir(dir string) {
	clean := strings.TrimSpace(dir)
	if clean == "" {
		return
	}
	if err := os.MkdirAll(filepath.Join(clean, "sessions"), 0o700); err != nil {
		return
	}
	s.mu.Lock()
	s.backupDir = clean
	s.mu.Unlock()
	_ = s.RestoreFromBackup()
}

func (s *Store) RestoreFromBackup() int {
	s.mu.Lock()
	bdir := s.backupDir
	base := s.baseDir
	s.mu.Unlock()
	if bdir == "" {
		return 0
	}
	srcDir := filepath.Join(bdir, "sessions")
	dstDir := filepath.Join(base, "sessions")
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return 0
	}
	restored := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") || strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		dstPath := filepath.Join(dstDir, e.Name())
		if _, err := os.Stat(dstPath); err == nil {
			continue
		}
		if raw, err := os.ReadFile(filepath.Join(srcDir, e.Name())); err == nil && len(raw) > 2 {
			if os.WriteFile(dstPath, raw, 0o600) == nil {
				restored++
			}
		}
	}
	return restored
}

func (s *Store) knowledgePath() string {
	return filepath.Join(s.baseDir, "knowledge.json")
}

func (s *Store) loadKnowledge() error {
	raw, err := os.ReadFile(s.knowledgePath())
	if err != nil {
		if os.IsNotExist(err) {
			s.items = nil
			return nil
		}
		return err
	}
	var items []KnowledgeItem
	if err := json.Unmarshal(raw, &items); err != nil {
		return err
	}
	s.items = items
	return nil
}

func (s *Store) saveKnowledgeLocked() error {
	raw, err := json.MarshalIndent(s.items, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.knowledgePath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.knowledgePath())
}

func (s *Store) tryEmbed(text string) []float32 {
	s.mu.RLock()
	eu := s.embedURL
	s.mu.RUnlock()
	if eu == "" {
		return nil
	}
	body, _ := json.Marshal(map[string]any{"input": text})
	req, err := http.NewRequest("POST", eu+"/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil
	}
	var parsed struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil || len(parsed.Data) == 0 {
		return nil
	}
	return parsed.Data[0].Embedding
}

func (s *Store) AddKnowledge(kind, title, content, project string) (KnowledgeItem, error) {
	if kind == "" {
		kind = "lesson"
	}
	emb := s.tryEmbed(title + "\n" + content)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, it := range s.items {
		if strings.EqualFold(strings.TrimSpace(it.Title), strings.TrimSpace(title)) && it.Kind == kind {
			s.items[i].Content = content
			s.items[i].Project = project
			s.items[i].Hits++
			if len(emb) > 0 {
				s.items[i].Embedding = emb
			}
			err := s.saveKnowledgeLocked()
			return s.items[i], err
		}
	}
	item := KnowledgeItem{
		ID:        fmt.Sprintf("k_%d", time.Now().UnixNano()),
		Kind:      kind,
		Title:     strings.TrimSpace(title),
		Content:   strings.TrimSpace(content),
		Project:   strings.TrimSpace(project),
		Hits:      1,
		CreatedAt: time.Now().Unix(),
		Embedding: emb,
	}
	s.items = append(s.items, item)
	err := s.saveKnowledgeLocked()
	return item, err
}

func (s *Store) ListKnowledge(limit int) []KnowledgeItem {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]KnowledgeItem, len(s.items))
	copy(out, s.items)
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	for i := range out {
		out[i].Embedding = nil
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *Store) DeleteKnowledge(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.items[:0]
	for _, it := range s.items {
		if it.ID != id {
			next = append(next, it)
		}
	}
	s.items = next
	return s.saveKnowledgeLocked()
}

func tokenize(text string) []string {
	var toks []string
	var cur strings.Builder
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			cur.WriteRune(r)
		} else if cur.Len() > 0 {
			tok := cur.String()
			if len([]rune(tok)) >= 2 {
				toks = append(toks, tok)
			}
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		tok := cur.String()
		if len([]rune(tok)) >= 2 {
			toks = append(toks, tok)
		}
	}
	return toks
}

func trigrams(text string) map[string]struct{} {
	rs := []rune(strings.ToLower(text))
	out := make(map[string]struct{})
	for i := 0; i+3 <= len(rs); i++ {
		out[string(rs[i:i+3])] = struct{}{}
	}
	return out
}

func cosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		fa, fb := float64(a[i]), float64(b[i])
		dot += fa * fb
		na += fa * fa
		nb += fb * fb
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

// SearchKnowledge performs hybrid BM25 + character-trigram + optional vector cosine search.
func (s *Store) SearchKnowledge(query string, topK int) []SearchResult {
	if topK <= 0 {
		topK = 4
	}
	qToks := tokenize(query)
	qTri := trigrams(query)
	var qEmb []float32
	if strings.TrimSpace(query) != "" {
		qEmb = s.tryEmbed(query)
	}

	s.mu.RLock()
	items := make([]KnowledgeItem, len(s.items))
	copy(items, s.items)
	s.mu.RUnlock()

	if len(items) == 0 {
		return nil
	}

	df := make(map[string]int)
	docToks := make([][]string, len(items))
	var totalLen float64
	for i, it := range items {
		toks := tokenize(it.Title + " " + it.Content + " " + it.Project)
		docToks[i] = toks
		totalLen += float64(len(toks))
		seen := make(map[string]struct{})
		for _, t := range toks {
			if _, ok := seen[t]; !ok {
				df[t]++
				seen[t] = struct{}{}
			}
		}
	}
	avgDL := math.Max(1.0, totalLen/float64(len(items)))
	N := float64(len(items))

	results := make([]SearchResult, 0, len(items))
	for i, it := range items {
		tf := make(map[string]int)
		for _, t := range docToks[i] {
			tf[t]++
		}
		dl := float64(len(docToks[i]))
		var bm25 float64
		for _, qt := range qToks {
			f := float64(tf[qt])
			if f == 0 {
				continue
			}
			n := float64(df[qt])
			idf := math.Log((N-n+0.5)/(n+0.5) + 1.0)
			bm25 += idf * (f * 2.2) / (f + 1.2*(0.25+0.75*dl/avgDL))
		}
		// Trigram Jaccard helps Russian morphological variants
		dTri := trigrams(it.Title + " " + it.Content)
		inter := 0
		for k := range qTri {
			if _, ok := dTri[k]; ok {
				inter++
			}
		}
		var triScore float64
		if len(qTri)+len(dTri)-inter > 0 {
			triScore = float64(inter) / float64(len(qTri)+len(dTri)-inter)
		}
		vecScore := cosine(qEmb, it.Embedding)
		score := bm25 + 2.0*triScore + 3.0*math.Max(0, vecScore)
		if score > 0.05 || strings.TrimSpace(query) == "" {
			clean := it
			clean.Embedding = nil
			results = append(results, SearchResult{Item: clean, Score: score})
		}
	}
	sort.Slice(results, func(i, j int) bool { return results[i].Score > results[j].Score })
	if len(results) > topK {
		results = results[:topK]
	}
	return results
}

func (s *Store) sessionPath(id string) string {
	safe := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, id)
	return filepath.Join(s.baseDir, "sessions", safe+".json")
}

func (s *Store) SaveSession(sess Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess.UpdatedAt = time.Now().Unix()
	if sess.CreatedAt == 0 {
		sess.CreatedAt = sess.UpdatedAt
	}
	raw, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return err
	}
	p := s.sessionPath(sess.ID)
	if err := os.WriteFile(p+".tmp", raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(p+".tmp", p); err != nil {
		return err
	}
	if s.backupDir != "" {
		bp := filepath.Join(s.backupDir, "sessions", filepath.Base(p))
		_ = os.WriteFile(bp+".tmp", raw, 0o600)
		_ = os.Rename(bp+".tmp", bp)
	}
	return nil
}

func (s *Store) LoadSession(id string) (Session, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var sess Session
	raw, err := os.ReadFile(s.sessionPath(id))
	if err != nil {
		return sess, err
	}
	err = json.Unmarshal(raw, &sess)
	return sess, err
}

func (s *Store) ListSessions() []Session {
	s.mu.RLock()
	defer s.mu.RUnlock()
	dir := filepath.Join(s.baseDir, "sessions")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Session
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") || strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		if raw, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil {
			var sess Session
			if json.Unmarshal(raw, &sess) == nil && sess.ID != "" {
				// Return lightweight metadata + message count
				out = append(out, Session{
					ID:        sess.ID,
					Title:     sess.Title,
					Workspace: sess.Workspace,
					Model:     sess.Model,
					Summary:   sess.Summary,
					CreatedAt: sess.CreatedAt,
					UpdatedAt: sess.UpdatedAt,
					Messages:  make([]Message, len(sess.Messages)),
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	return out
}

func (s *Store) DeleteSession(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return os.Remove(s.sessionPath(id))
}
