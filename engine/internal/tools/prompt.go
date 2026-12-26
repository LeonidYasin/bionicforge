package tools

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type PromptRequest struct {
	ID          string   `json:"prompt_id"`
	Mode        string   `json:"mode"` // "ask" | "stdin"
	Title       string   `json:"title"`
	Question    string   `json:"question"`
	OutputTail  string   `json:"output_tail,omitempty"`
	Command     string   `json:"command,omitempty"`
	Options     []string `json:"options,omitempty"`
	AllowCustom bool     `json:"allow_custom"`
}

type PromptReply struct {
	Value  string `json:"value"`
	YesAll bool   `json:"yes_all,omitempty"`
	Abort  bool   `json:"abort,omitempty"`
}

type PromptHandler func(ctx context.Context, req PromptRequest) (PromptReply, error)

type PromptBroker struct {
	mu      sync.Mutex
	pending map[string]chan PromptReply
	seq     atomic.Uint64
}

func NewPromptBroker() *PromptBroker {
	return &PromptBroker{
		pending: make(map[string]chan PromptReply),
	}
}

func (b *PromptBroker) Respond(id string, reply PromptReply) bool {
	if b == nil || id == "" {
		return false
	}
	b.mu.Lock()
	ch, ok := b.pending[id]
	if ok {
		delete(b.pending, id)
	}
	b.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- reply:
	default:
	}
	return true
}

func (b *PromptBroker) Wait(ctx context.Context, req PromptRequest, emit func(PromptRequest), timeout time.Duration) (PromptReply, error) {
	if b == nil || emit == nil {
		return PromptReply{Abort: true}, fmt.Errorf("interactive prompt broker unavailable")
	}
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	if req.ID == "" {
		req.ID = fmt.Sprintf("prm_%d_%d", time.Now().UnixNano(), b.seq.Add(1))
	}
	ch := make(chan PromptReply, 1)
	b.mu.Lock()
	b.pending[req.ID] = ch
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.pending, req.ID)
		b.mu.Unlock()
	}()

	emit(req)

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case reply := <-ch:
		return reply, nil
	case <-ctx.Done():
		return PromptReply{Abort: true}, ctx.Err()
	case <-timer.C:
		return PromptReply{Abort: true}, fmt.Errorf("timed out waiting for user response")
	}
}

var (
	ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*\x07`)
	ynPromptRe   = regexp.MustCompile(`(?i)(\[(?:y\/n|n\/y|yes\/no)\]|\((?:y\/n|n\/y|yes\/no)\)|accept\s*\?\s*\(y\/n\)|review licenses.*\(y\/n\))\s*[?:]?\s*$`)
	enterPrompRe = regexp.MustCompile(`(?i)\bpress\s+(enter|return|any\s+key)\b.*$`)
	askPromptRe  = regexp.MustCompile(`(?i)((?:continue|proceed|confirm|overwrite|are you sure|install|upgrade|remove|delete|license)[^.\n]{0,45}\?|password\s*:|passphrase[^:\n]*:|enter\s+(?:token|code|pin|choice|value)[^:\n]*:)\s*$`)
)

func stripANSIAndCR(s string) string {
	s = ansiEscapeRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return s
}

func looksLikeInteractivePrompt(raw string) (bool, []string) {
	clean := stripANSIAndCR(raw)
	if len(clean) > 800 {
		clean = clean[len(clean)-800:]
	}
	lines := strings.Split(clean, "\n")
	var nonEmpty []string
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t != "" {
			nonEmpty = append(nonEmpty, t)
		}
	}
	if len(nonEmpty) == 0 {
		return false, nil
	}
	tailLine := nonEmpty[len(nonEmpty)-1]
	lastTwo := tailLine
	if len(nonEmpty) >= 2 {
		lastTwo = nonEmpty[len(nonEmpty)-2] + "\n" + tailLine
	}

	if ynPromptRe.MatchString(tailLine) || ynPromptRe.MatchString(lastTwo) {
		return true, []string{"Yes (y)", "Yes ко всем", "No (n)"}
	}
	if enterPrompRe.MatchString(tailLine) {
		return true, []string{"Enter (↵)"}
	}
	if askPromptRe.MatchString(tailLine) {
		return true, []string{"Yes", "No"}
	}
	return false, nil
}

func tailLines(raw string, maxLines, maxChars int) string {
	clean := strings.TrimSpace(stripANSIAndCR(raw))
	lines := strings.Split(clean, "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	out := strings.Join(lines, "\n")
	if len(out) > maxChars {
		out = out[len(out)-maxChars:]
	}
	return out
}

func normalizeInteractiveReply(reply PromptReply) (stdinText string, yesAll bool) {
	if reply.YesAll {
		return "y\n", true
	}
	v := strings.TrimSpace(reply.Value)
	switch v {
	case "Yes (y)":
		return "y\n", false
	case "Yes ко всем":
		return "y\n", true
	case "No (n)":
		return "n\n", false
	case "Yes":
		return "yes\n", false
	case "No":
		return "no\n", false
	case "Enter (↵)":
		return "\n", false
	default:
		if strings.HasSuffix(reply.Value, "\n") {
			return reply.Value, false
		}
		return reply.Value + "\n", false
	}
}

type ringOut struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	total int
	max   int
}

func (r *ringOut) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.total += len(p)
	r.buf.Write(p)
	if r.max > 0 && r.buf.Len() > r.max {
		drop := r.buf.Len() - r.max
		b := r.buf.Bytes()[drop:]
		r.buf.Reset()
		r.buf.Write(b)
	}
	return len(p), nil
}

func (r *ringOut) snapshot() (string, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.String(), r.total
}

func runInteractivePipes(
	ctx context.Context,
	cmdLabel string,
	timeout time.Duration,
	promptFn PromptHandler,
	stdin io.WriteCloser,
	stdout io.Reader,
	stderr io.Reader,
	waitFn func() error,
	closeFn func(),
) (string, error) {
	out := &ringOut{max: MaxShellOut * 4}
	actCh := make(chan struct{}, 1)

	var copyWG sync.WaitGroup
	copyReader := func(rd io.Reader) {
		defer copyWG.Done()
		if rd == nil {
			return
		}
		tmp := make([]byte, 2048)
		for {
			n, err := rd.Read(tmp)
			if n > 0 {
				_, _ = out.Write(tmp[:n])
				select {
				case actCh <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}
	copyWG.Add(2)
	go copyReader(stdout)
	go copyReader(stderr)

	doneCh := make(chan error, 1)
	go func() {
		copyWG.Wait()
		doneCh <- waitFn()
	}()

	execTimer := time.NewTimer(timeout)
	defer execTimer.Stop()

	idleTimer := time.NewTimer(time.Hour)
	idleTimer.Stop()
	defer idleTimer.Stop()

	lastPromptedTotal := -1
	autoYes := false

	for {
		select {
		case <-ctx.Done():
			if closeFn != nil {
				closeFn()
			}
			s, _ := out.snapshot()
			return capBytes(s, MaxShellOut), ctx.Err()

		case err := <-doneCh:
			s, _ := out.snapshot()
			return s, err

		case <-execTimer.C:
			if closeFn != nil {
				closeFn()
			}
			s, _ := out.snapshot()
			return capBytes(s, MaxShellOut), fmt.Errorf("timed out after %ds", int(timeout.Seconds()))

		case <-actCh:
			waitDur := 1400 * time.Millisecond
			if autoYes {
				waitDur = 280 * time.Millisecond
			}
			if !idleTimer.Stop() {
				select {
				case <-idleTimer.C:
				default:
				}
			}
			idleTimer.Reset(waitDur)

		case <-idleTimer.C:
			if promptFn == nil || stdin == nil {
				continue
			}
			snap, total := out.snapshot()
			if total == 0 || total == lastPromptedTotal {
				continue
			}
			matched, opts := looksLikeInteractivePrompt(snap)
			if !matched {
				continue
			}
			lastPromptedTotal = total

			if autoYes {
				if _, wErr := io.WriteString(stdin, "y\n"); wErr == nil {
					if !execTimer.Stop() {
						select {
						case <-execTimer.C:
						default:
						}
					}
					execTimer.Reset(timeout)
					continue
				}
				autoYes = false
			}

			// Pause execution timeout while the user responds in the app UI
			if !execTimer.Stop() {
				select {
				case <-execTimer.C:
				default:
				}
			}

			pCtx, pCancel := context.WithCancel(ctx)
			type pRes struct {
				reply PromptReply
				err   error
			}
			pCh := make(chan pRes, 1)
			go func() {
				r, e := promptFn(pCtx, PromptRequest{
					Mode:        "stdin",
					Title:       "Команда ждёт ответ",
					Question:    "Процесс остановился и ожидает ввод пользователя:",
					OutputTail:  tailLines(snap, 14, 1400),
					Command:     capBytes(cmdLabel, 240),
					Options:     opts,
					AllowCustom: true,
				})
				pCh <- pRes{r, e}
			}()

			select {
			case err := <-doneCh:
				pCancel()
				s, _ := out.snapshot()
				return s, err
			case <-ctx.Done():
				pCancel()
				if closeFn != nil {
					closeFn()
				}
				s, _ := out.snapshot()
				return capBytes(s, MaxShellOut), ctx.Err()
			case pr := <-pCh:
				pCancel()
				if pr.err != nil || pr.reply.Abort {
					if closeFn != nil {
						closeFn()
					}
					s, _ := out.snapshot()
					return capBytes(s, MaxShellOut), fmt.Errorf("cancelled by user at interactive prompt")
				}
				stdinText, yesAll := normalizeInteractiveReply(pr.reply)
				if yesAll {
					autoYes = true
				}
				if _, wErr := io.WriteString(stdin, stdinText); wErr != nil {
					s, _ := out.snapshot()
					return capBytes(s, MaxShellOut), fmt.Errorf("stdin write error: %v", wErr)
				}
				execTimer.Reset(timeout)
			}
		}
	}
}

func (r *Runner) askUser(ctx context.Context, args map[string]any) string {
	question := strings.TrimSpace(firstStrArg(args, "question", "prompt", "message"))
	if question == "" {
		return "error: question is required"
	}
	if r.PromptFn == nil {
		return "error: interactive UI prompt is unavailable in non-interactive mode"
	}
	title := strings.TrimSpace(strArg(args, "title"))
	if title == "" {
		title = "Запрос агента"
	}
	var opts []string
	if rawOpts, ok := args["options"].([]any); ok {
		for _, item := range rawOpts {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				opts = append(opts, strings.TrimSpace(s))
			}
		}
	}
	if len(opts) == 0 {
		opts = []string{"Yes", "No"}
	}
	allowCustom := true
	if ac, ok := args["allow_custom"].(bool); ok {
		allowCustom = ac
	}

	reply, err := r.PromptFn(ctx, PromptRequest{
		Mode:        "ask",
		Title:       title,
		Question:    question,
		Options:     opts,
		AllowCustom: allowCustom,
	})
	if err != nil {
		return fmt.Sprintf("User prompt error/cancelled: %v", err)
	}
	if reply.Abort {
		return "User dismissed/cancelled the prompt without answering."
	}
	if reply.YesAll {
		return "User selected: Yes to all (" + reply.Value + ")"
	}
	return "User answered: " + reply.Value
}
