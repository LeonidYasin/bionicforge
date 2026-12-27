package tools

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"bionicforge/internal/config"
	"golang.org/x/crypto/ssh"
)

func MaxReadLinesFor(ctxWin int) int {
	if ctxWin >= 64000 {
		return 350
	}
	return MaxReadLines
}

func MaxReadBytesFor(ctxWin int) int {
	if ctxWin >= 64000 {
		return 24 * 1024
	}
	return MaxReadBytes
}

func MaxShellOutFor(ctxWin int) int {
	if ctxWin >= 64000 {
		return 16 * 1024
	}
	return MaxShellOut
}

func dialPCSSH(cfg config.Config) (*ssh.Client, error) {
	if strings.TrimSpace(cfg.SSHHost) == "" || strings.TrimSpace(cfg.SSHUser) == "" {
		return nil, fmt.Errorf("SSHHost / SSHUser not configured in Settings")
	}
	rawKey, err := os.ReadFile(cfg.SSHKeyPath)
	if err != nil {
		return nil, fmt.Errorf("cannot read SSH private key at %s (%v)", cfg.SSHKeyPath, err)
	}
	signer, err := ssh.ParsePrivateKey(rawKey)
	if err != nil {
		return nil, fmt.Errorf("error parsing SSH key: %v", err)
	}
	sshCfg := &ssh.ClientConfig{
		User:            cfg.SSHUser,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         12 * time.Second,
	}
	addr := cfg.SSHHost
	if !strings.Contains(addr, ":") {
		addr += ":22"
	}
	client, err := ssh.Dial("tcp", addr, sshCfg)
	if err != nil {
		if strings.Contains(err.Error(), "unable to authenticate") {
			return nil, fmt.Errorf("SSH auth rejected for %s@%s. Authorize BionicForge key in Settings", cfg.SSHUser, addr)
		}
		return nil, err
	}
	return client, nil
}

func toSFTPPath(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	if len(s) >= 2 && s[1] == ':' && !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	return s
}

func sftpWritePacket(w io.Writer, pType byte, body []byte) error {
	hdr := make([]byte, 5)
	binary.BigEndian.PutUint32(hdr[:4], uint32(1+len(body)))
	hdr[4] = pType
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	if len(body) > 0 {
		_, err := w.Write(body)
		return err
	}
	return nil
}

func sftpReadPacket(r io.Reader) (byte, []byte, error) {
	lenBuf := make([]byte, 4)
	if _, err := io.ReadFull(r, lenBuf); err != nil {
		return 0, nil, err
	}
	ln := binary.BigEndian.Uint32(lenBuf)
	if ln == 0 || ln > 4*1024*1024 {
		return 0, nil, fmt.Errorf("invalid SFTP packet length %d", ln)
	}
	buf := make([]byte, ln)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	return buf[0], buf[1:], nil
}

func sftpAppendStr(b []byte, s string) []byte {
	tmp := make([]byte, 4)
	binary.BigEndian.PutUint32(tmp, uint32(len(s)))
	b = append(b, tmp...)
	return append(b, s...)
}

func sftpAppendU32(b []byte, v uint32) []byte {
	tmp := make([]byte, 4)
	binary.BigEndian.PutUint32(tmp, v)
	return append(b, tmp...)
}

func sftpAppendU64(b []byte, v uint64) []byte {
	tmp := make([]byte, 8)
	binary.BigEndian.PutUint64(tmp, v)
	return append(b, tmp...)
}

func sftpReadStr(b []byte) (string, []byte, error) {
	if len(b) < 4 {
		return "", nil, fmt.Errorf("truncated sftp string")
	}
	ln := int(binary.BigEndian.Uint32(b[:4]))
	if len(b) < 4+ln {
		return "", nil, fmt.Errorf("truncated sftp payload")
	}
	return string(b[4 : 4+ln]), b[4+ln:], nil
}

func sftpCheckStatus(pType byte, payload []byte) (uint32, string) {
	if pType != 101 || len(payload) < 8 {
		return 999, fmt.Sprintf("unexpected SFTP response type=%d", pType)
	}
	code := binary.BigEndian.Uint32(payload[4:8])
	msg, _, _ := sftpReadStr(payload[8:])
	return code, msg
}

func (r *Runner) pcSync(ctx context.Context, cfg config.Config, direction, rawLocal, remotePath string) string {
	dir := strings.ToLower(strings.TrimSpace(direction))
	if dir != "to_pc" && dir != "from_pc" {
		return "error: direction must be 'to_pc' or 'from_pc'"
	}
	remote := strings.TrimSpace(remotePath)
	if remote == "" {
		return "error: remote_path is required"
	}
	local := resolvePath(cfg.WorkspaceDir, rawLocal)
	if strings.TrimSpace(rawLocal) == "" {
		return "error: local_path is required"
	}

	client, err := dialPCSSH(cfg)
	if err != nil {
		return "SSH error: " + err.Error()
	}
	defer client.Close()

	runQuickPS := func(ps string) (string, error) {
		s, err := client.NewSession()
		if err != nil {
			return "", err
		}
		defer s.Close()
		out, err := s.CombinedOutput(ps)
		return strings.TrimSpace(string(out)), err
	}

	if dir == "to_pc" {
		// Ensure remote parent directory exists cleanly
		parent := filepath.Dir(strings.ReplaceAll(remote, `\`, "/"))
		if parent != "." && parent != "/" && len(parent) > 2 {
			esc := strings.ReplaceAll(remote, "'", "''")
			_, _ = runQuickPS(fmt.Sprintf("$d=[IO.Path]::GetDirectoryName('%s'); if($d){[IO.Directory]::CreateDirectory($d)|Out-Null}", esc))
		}
	}

	sess, err := client.NewSession()
	if err != nil {
		return fmt.Sprintf("SSH session error: %v", err)
	}

	stdin, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		return fmt.Sprintf("SFTP stdin pipe error: %v", err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		sess.Close()
		return fmt.Sprintf("SFTP stdout pipe error: %v", err)
	}
	if err := sess.RequestSubsystem("sftp"); err != nil {
		sess.Close()
		return fmt.Sprintf("SFTP subsystem error: %v", err)
	}

	// SFTP v3 handshake (SSH_FXP_INIT = 1 -> SSH_FXP_VERSION = 2)
	if err := sftpWritePacket(stdin, 1, sftpAppendU32(nil, 3)); err != nil {
		sess.Close()
		return fmt.Sprintf("SFTP init write error: %v", err)
	}
	pt, _, err := sftpReadPacket(stdout)
	if err != nil || pt != 2 {
		sess.Close()
		return fmt.Sprintf("SFTP handshake failed (type=%d, err=%v)", pt, err)
	}

	sftpPath := toSFTPPath(remote)
	var reqID uint32 = 1
	nextID := func() uint32 {
		reqID++
		return reqID
	}

	if dir == "to_pc" {
		f, err := os.Open(local)
		if err != nil {
			sess.Close()
			return fmt.Sprintf("error opening local file %s: %v", local, err)
		}

		// SSH_FXP_OPEN(3) with WRITE(0x02)|CREAT(0x08)|TRUNC(0x10)
		openPkt := sftpAppendU32(nil, nextID())
		openPkt = sftpAppendStr(openPkt, sftpPath)
		openPkt = sftpAppendU32(openPkt, 0x02|0x08|0x10)
		openPkt = sftpAppendU32(openPkt, 0)
		if err := sftpWritePacket(stdin, 3, openPkt); err != nil {
			f.Close()
			sess.Close()
			return fmt.Sprintf("SFTP open write error: %v", err)
		}
		pt, pl, err := sftpReadPacket(stdout)
		if err != nil {
			f.Close()
			sess.Close()
			return fmt.Sprintf("SFTP open read error: %v", err)
		}
		if pt != 102 {
			f.Close()
			sess.Close()
			code, msg := sftpCheckStatus(pt, pl)
			return fmt.Sprintf("SFTP open failed (code=%d): %s", code, msg)
		}
		handle, _, err := sftpReadStr(pl[4:])
		if err != nil {
			f.Close()
			sess.Close()
			return fmt.Sprintf("SFTP handle parse error: %v", err)
		}

		h := sha256.New()
		buf := make([]byte, 32*1024)
		var offset uint64
		for {
			n, rErr := f.Read(buf)
			if n > 0 {
				_, _ = h.Write(buf[:n])
				wp := sftpAppendU32(nil, nextID())
				wp = sftpAppendStr(wp, handle)
				wp = sftpAppendU64(wp, offset)
				wp = sftpAppendStr(wp, string(buf[:n]))
				if err := sftpWritePacket(stdin, 6, wp); err != nil {
					f.Close()
					sess.Close()
					return fmt.Sprintf("SFTP write error at %d: %v", offset, err)
				}
				pt, pl, err := sftpReadPacket(stdout)
				if err != nil {
					f.Close()
					sess.Close()
					return fmt.Sprintf("SFTP write ack error: %v", err)
				}
				if code, msg := sftpCheckStatus(pt, pl); code != 0 {
					f.Close()
					sess.Close()
					return fmt.Sprintf("SFTP write status=%d: %s", code, msg)
				}
				offset += uint64(n)
			}
			if rErr == io.EOF {
				break
			}
			if rErr != nil {
				f.Close()
				sess.Close()
				return fmt.Sprintf("local read error: %v", rErr)
			}
		}
		f.Close()
		cp := sftpAppendU32(nil, nextID())
		cp = sftpAppendStr(cp, handle)
		_ = sftpWritePacket(stdin, 4, cp)
		_, _, _ = sftpReadPacket(stdout)
		_ = stdin.Close()
		_ = sess.Wait()
		_ = sess.Close()

		localHash := hex.EncodeToString(h.Sum(nil))
		esc := strings.ReplaceAll(remote, "'", "''")
		remoteHashOut, _ := runQuickPS(fmt.Sprintf("(Get-FileHash -LiteralPath '%s' -Algorithm SHA256).Hash.ToLower()", esc))
		if !strings.Contains(strings.ToLower(remoteHashOut), localHash) {
			return fmt.Sprintf("upload checksum mismatch: local=%s remote=%s", localHash, remoteHashOut)
		}
		return fmt.Sprintf("Uploaded %s -> PC %s (%d bytes, sha256=%s verified via SFTP).", local, remote, offset, localHash[:12])
	}

	// from_pc
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		sess.Close()
		return fmt.Sprintf("mkdir error: %v", err)
	}
	openPkt := sftpAppendU32(nil, nextID())
	openPkt = sftpAppendStr(openPkt, sftpPath)
	openPkt = sftpAppendU32(openPkt, 0x01) // SSH_FXF_READ
	openPkt = sftpAppendU32(openPkt, 0)
	if err := sftpWritePacket(stdin, 3, openPkt); err != nil {
		sess.Close()
		return fmt.Sprintf("SFTP open error: %v", err)
	}
	pt, pl, err := sftpReadPacket(stdout)
	if err != nil {
		sess.Close()
		return fmt.Sprintf("SFTP open read error: %v", err)
	}
	if pt != 102 {
		sess.Close()
		code, msg := sftpCheckStatus(pt, pl)
		return fmt.Sprintf("SFTP remote file error (code=%d): %s", code, msg)
	}
	handle, _, err := sftpReadStr(pl[4:])
	if err != nil {
		sess.Close()
		return fmt.Sprintf("SFTP handle parse error: %v", err)
	}

	tmp := local + ".tmp"
	outF, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		sess.Close()
		return fmt.Sprintf("create local error: %v", err)
	}
	h := sha256.New()
	var offset uint64
	for {
		rp := sftpAppendU32(nil, nextID())
		rp = sftpAppendStr(rp, handle)
		rp = sftpAppendU64(rp, offset)
		rp = sftpAppendU32(rp, 32*1024)
		if err := sftpWritePacket(stdin, 5, rp); err != nil {
			outF.Close()
			sess.Close()
			_ = os.Remove(tmp)
			return fmt.Sprintf("SFTP read request error: %v", err)
		}
		pt, pl, err := sftpReadPacket(stdout)
		if err != nil {
			outF.Close()
			sess.Close()
			_ = os.Remove(tmp)
			return fmt.Sprintf("SFTP read resp error: %v", err)
		}
		if pt == 101 {
			code, msg := sftpCheckStatus(pt, pl)
			if code == 1 { // SSH_FX_EOF
				break
			}
			outF.Close()
			sess.Close()
			_ = os.Remove(tmp)
			return fmt.Sprintf("SFTP read status=%d: %s", code, msg)
		}
		if pt != 103 || len(pl) < 8 {
			outF.Close()
			sess.Close()
			_ = os.Remove(tmp)
			return fmt.Sprintf("unexpected SFTP read type=%d", pt)
		}
		chunk, _, err := sftpReadStr(pl[4:])
		if err != nil {
			outF.Close()
			sess.Close()
			_ = os.Remove(tmp)
			return fmt.Sprintf("SFTP data parse error: %v", err)
		}
		if _, err := outF.Write([]byte(chunk)); err != nil {
			outF.Close()
			sess.Close()
			_ = os.Remove(tmp)
			return fmt.Sprintf("local write error: %v", err)
		}
		_, _ = h.Write([]byte(chunk))
		offset += uint64(len(chunk))
	}
	outF.Close()
	cp := sftpAppendU32(nil, nextID())
	cp = sftpAppendStr(cp, handle)
	_ = sftpWritePacket(stdin, 4, cp)
	_, _, _ = sftpReadPacket(stdout)
	_ = stdin.Close()
	_ = sess.Wait()
	_ = sess.Close()

	localHash := hex.EncodeToString(h.Sum(nil))
	esc := strings.ReplaceAll(remote, "'", "''")
	remoteHashOut, _ := runQuickPS(fmt.Sprintf("(Get-FileHash -LiteralPath '%s' -Algorithm SHA256).Hash.ToLower()", esc))
	if !strings.Contains(strings.ToLower(remoteHashOut), localHash) {
		_ = os.Remove(tmp)
		return fmt.Sprintf("download checksum mismatch: local=%s remote=%s", localHash, remoteHashOut)
	}
	if err := os.Rename(tmp, local); err != nil {
		_ = os.Remove(tmp)
		return fmt.Sprintf("rename error: %v", err)
	}
	return fmt.Sprintf("Downloaded PC %s -> %s (%d bytes, sha256=%s verified via SFTP).", remote, local, offset, localHash[:12])
}

type BgTask struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Target     string `json:"target"` // pc | phone
	Command    string `json:"command"`
	Cwd        string `json:"cwd"`
	RemotePID  int    `json:"remote_pid,omitempty"`
	LogPath    string `json:"log_path"`
	RemoteLog  string `json:"remote_log,omitempty"`
	RemoteRC   string `json:"remote_rc,omitempty"`
	Status     string `json:"status"` // running | done | failed | killed
	ExitCode   int    `json:"exit_code"`
	StartedAt  int64  `json:"started_at"`
	FinishedAt int64  `json:"finished_at,omitempty"`
	cancel     context.CancelFunc
}

type BgManager struct {
	mu    sync.Mutex
	tasks map[string]*BgTask
	seq   atomic.Uint64
}

func NewBgManager() *BgManager {
	return &BgManager{
		tasks: make(map[string]*BgTask),
	}
}

func (m *BgManager) taskDir(cfg config.Config) string {
	d := filepath.Join(cfg.DataDir, "bg_tasks")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (m *BgManager) Start(ctx context.Context, r *Runner, cfg config.Config, target, name, command, cwd string) string {
	tgt := strings.ToLower(strings.TrimSpace(target))
	if tgt == "" {
		tgt = "phone"
	}
	if tgt != "pc" && tgt != "phone" {
		return "error: target must be 'pc' or 'phone'"
	}
	if strings.TrimSpace(command) == "" {
		return "error: command is required"
	}
	id := fmt.Sprintf("bg_%d_%d", time.Now().Unix(), m.seq.Add(1))
	if strings.TrimSpace(name) == "" {
		name = id
	}

	if tgt == "pc" {
		// Launch detached process via Windows Task Scheduler (schtasks) so OpenSSH disconnect never kills it
		b64Cmd := encodeB64(command)
		psScript := fmt.Sprintf(
			"$dir = Join-Path $env:LOCALAPPDATA 'bionicforge\\tasks'; New-Item -ItemType Directory -Force $dir | Out-Null; "+
				"$id = '%s'; $ps1 = Join-Path $dir \"$id.ps1\"; $cmdPs1 = Join-Path $dir \"$id.cmd.ps1\"; $log = Join-Path $dir \"$id.log\"; $rc = Join-Path $dir \"$id.rc\"; $pf = Join-Path $dir \"$id.pid\"; "+
				"Remove-Item $log,$rc,$pf,$cmdPs1 -Force -ErrorAction SilentlyContinue; "+
				"$utf8 = New-Object System.Text.UTF8Encoding $false; "+
				"$cwdText = '%s'; "+
				"$innerHeader = \"`$env:PYTHONUNBUFFERED='1'`r`n[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding `$false`r`nif('%s' -ne ''){ Set-Location -LiteralPath '%s' }`r`n\"; "+
				"[System.IO.File]::WriteAllText($cmdPs1, $innerHeader + [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%s')), $utf8); "+
				"$body = \"`$PID | Set-Content -Path '$pf' -Encoding ASCII`r`n`$ErrorActionPreference='Continue'`r`ntry { [Console]::SetIn([System.IO.StreamReader]::Null) } catch {}`r`n`$u = New-Object System.Text.UTF8Encoding `$false`r`ntry { & '$cmdPs1' *>&1 | ForEach-Object { [System.IO.File]::AppendAllText('$log', ([string]`$_ + `\"`r`n`\"), `$u) }; `$code = if(`$LASTEXITCODE -ne `$null){`$LASTEXITCODE}else{0} } catch { [System.IO.File]::AppendAllText('$log', ([string]`$_ + `\"`r`n`\"), `$u); `$code = 1 }`r`nSet-Content -Path '$rc' -Value `$code -Encoding ASCII`r`nschtasks.exe /Delete /TN `\"$id`\" /F 2>`$null | Out-Null\"; "+
				"[System.IO.File]::WriteAllText($ps1, $body, $utf8); "+
				"$tr = \"powershell.exe -NoProfile -NonInteractive -WindowStyle Hidden -ExecutionPolicy Bypass -File `\"$ps1`\"\"; "+
				"schtasks.exe /Create /TN $id /TR $tr /SC ONCE /ST 00:00 /F | Out-Null; "+
				"schtasks.exe /Run /TN $id | Out-Null; "+
				"Start-Sleep -Milliseconds 600; "+
				"$p = if(Test-Path $pf){ (Get-Content $pf -Raw).Trim() }else{ '0' }; "+
				"Write-Output (\"PID:\" + $p + \" LOG:\" + $log + \" RC:\" + $rc)",
			id,
			strings.ReplaceAll(strings.TrimSpace(cwd), "'", "''"),
			strings.ReplaceAll(strings.TrimSpace(cwd), "'", "''"),
			strings.ReplaceAll(strings.TrimSpace(cwd), "'", "''"),
			b64Cmd,
		)
		out := r.pcSSH(ctx, cfg, psScript, 30)
		pid := 0
		rlog, rrc := "", ""
		for _, tok := range strings.Fields(out) {
			if strings.HasPrefix(tok, "PID:") {
				pid, _ = strconv.Atoi(strings.TrimPrefix(tok, "PID:"))
			} else if strings.HasPrefix(tok, "LOG:") {
				rlog = strings.TrimPrefix(tok, "LOG:")
			} else if strings.HasPrefix(tok, "RC:") {
				rrc = strings.TrimPrefix(tok, "RC:")
			}
		}
		if rlog == "" {
			return fmt.Sprintf("failed to launch detached PC background task: %s", out)
		}
		t := &BgTask{
			ID:        id,
			Name:      name,
			Target:    "pc",
			Command:   command,
			Cwd:       cwd,
			RemotePID: pid,
			RemoteLog: rlog,
			RemoteRC:  rrc,
			Status:    "running",
			StartedAt: time.Now().Unix(),
		}
		m.mu.Lock()
		m.tasks[id] = t
		m.mu.Unlock()
		return fmt.Sprintf("Started detached PC task %s (pid=%d, log=%s). Poll progress with bg_logs.", id, pid, rlog)
	}

	// Phone background task inside ForgeService process
	logPath := filepath.Join(m.taskDir(cfg), id+".log")
	logF, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Sprintf("error creating log: %v", err)
	}
	sh := "/system/bin/sh"
	if _, err := os.Stat(sh); err != nil {
		sh = "sh"
	}
	tctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(tctx, sh, "-c", command)
	cmd.Dir = resolvePath(cfg.WorkspaceDir, cwd)
	cmd.Stdout = logF
	cmd.Stderr = logF
	if strings.TrimSpace(cfg.ExtraPath) != "" {
		cmd.Env = append(os.Environ(), "PATH="+cfg.ExtraPath+":"+os.Getenv("PATH"))
	}
	if err := cmd.Start(); err != nil {
		cancel()
		logF.Close()
		return fmt.Sprintf("start error: %v", err)
	}
	t := &BgTask{
		ID:        id,
		Name:      name,
		Target:    "phone",
		Command:   command,
		Cwd:       cmd.Dir,
		LogPath:   logPath,
		Status:    "running",
		StartedAt: time.Now().Unix(),
		cancel:    cancel,
	}
	m.mu.Lock()
	m.tasks[id] = t
	m.mu.Unlock()

	go func() {
		err := cmd.Wait()
		_ = logF.Close()
		m.mu.Lock()
		defer m.mu.Unlock()
		t.FinishedAt = time.Now().Unix()
		if t.Status == "killed" {
			return
		}
		if err != nil {
			t.Status = "failed"
			if cmd.ProcessState != nil {
				t.ExitCode = cmd.ProcessState.ExitCode()
			} else {
				t.ExitCode = 1
			}
		} else {
			t.Status = "done"
			t.ExitCode = 0
		}
		PostAndroidNotification(context.Background(), "BionicForge: "+t.Name, fmt.Sprintf("Фоновая задача %s завершена (%s, exit=%d)", t.ID, t.Status, t.ExitCode))
	}()
	return fmt.Sprintf("Started phone background task %s (log=%s). Poll progress with bg_logs.", id, logPath)
}

func encodeB64(s string) string {
	const tbl = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	b := []byte(s)
	var out strings.Builder
	for i := 0; i < len(b); i += 3 {
		var n uint32
		rem := len(b) - i
		n |= uint32(b[i]) << 16
		if rem > 1 {
			n |= uint32(b[i+1]) << 8
		}
		if rem > 2 {
			n |= uint32(b[i+2])
		}
		out.WriteByte(tbl[(n>>18)&63])
		out.WriteByte(tbl[(n>>12)&63])
		if rem > 1 {
			out.WriteByte(tbl[(n>>6)&63])
		} else {
			out.WriteByte('=')
		}
		if rem > 2 {
			out.WriteByte(tbl[n&63])
		} else {
			out.WriteByte('=')
		}
	}
	return out.String()
}

func (m *BgManager) Logs(ctx context.Context, r *Runner, cfg config.Config, id string, tail int) string {
	if tail <= 0 || tail > 200 {
		tail = 40
	}
	if strings.TrimSpace(id) == "" || id == "list" {
		m.mu.Lock()
		defer m.mu.Unlock()
		if len(m.tasks) == 0 {
			return "No background tasks recorded in this session."
		}
		var sb strings.Builder
		for _, t := range m.tasks {
			fmt.Fprintf(&sb, "- %s [%s/%s] status=%s pid=%d\n", t.ID, t.Target, t.Name, t.Status, t.RemotePID)
		}
		return sb.String()
	}

	m.mu.Lock()
	t, ok := m.tasks[id]
	m.mu.Unlock()
	if !ok {
		return fmt.Sprintf("error: task %q not found", id)
	}

	if t.Target == "pc" {
		ps := fmt.Sprintf(
			"$dir = Join-Path $env:LOCALAPPDATA 'bionicforge\\tasks'; $pf = Join-Path $dir '%s.pid'; "+
				"$pidVal = if(Test-Path $pf){ [int]((Get-Content $pf -Raw).Trim()) }else{ %d }; "+
				"$rc = if(Test-Path '%s'){ (Get-Content '%s' -Raw).Trim() }else{ '' }; "+
				"$alive = ($rc -eq '') -and ($pidVal -gt 0) -and [bool](Get-Process -Id $pidVal -ErrorAction SilentlyContinue); "+
				"$txt = if(Test-Path '%s'){ (Get-Content '%s' -Tail %d -ErrorAction SilentlyContinue) -join \"`n\" }else{ '(no log yet)' }; "+
				"Write-Output \"ALIVE:$alive PID:$pidVal RC:$rc`n---LOG---`n$txt\"",
			t.ID, t.RemotePID, t.RemoteRC, t.RemoteRC, t.RemoteLog, t.RemoteLog, tail,
		)
		out := r.pcSSH(ctx, cfg, ps, 20)
		m.mu.Lock()
		if strings.Contains(out, "ALIVE:False") {
			if strings.Contains(out, "RC:0") {
				t.Status = "done"
				t.ExitCode = 0
			} else if strings.Contains(out, "RC:") && !strings.Contains(out, "RC:\n") && !strings.Contains(out, "RC: ") {
				t.Status = "failed"
			}
		}
		m.mu.Unlock()
		return capBytes(out, MaxShellOutFor(r.ContextWindow))
	}

	raw, err := os.ReadFile(t.LogPath)
	logTxt := "(empty log)"
	if err == nil && len(raw) > 0 {
		lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
		if len(lines) > tail {
			lines = lines[len(lines)-tail:]
		}
		logTxt = strings.Join(lines, "\n")
	}
	m.mu.Lock()
	st, code := t.Status, t.ExitCode
	m.mu.Unlock()
	return fmt.Sprintf("Task %s (phone) status=%s exit=%d\n---LOG---\n%s", t.ID, st, code, capBytes(logTxt, MaxShellOutFor(r.ContextWindow)))
}

func (m *BgManager) Kill(ctx context.Context, r *Runner, cfg config.Config, id string) string {
	m.mu.Lock()
	t, ok := m.tasks[id]
	m.mu.Unlock()
	if !ok {
		return fmt.Sprintf("error: task %q not found", id)
	}
	if t.Target == "pc" {
		ps := fmt.Sprintf(
			"$pf = Join-Path $env:LOCALAPPDATA 'bionicforge\\tasks\\%s.pid'; "+
				"$p = if(Test-Path $pf){ [int]((Get-Content $pf -Raw).Trim()) }else{ %d }; "+
				"if($p -gt 0){ Stop-Process -Id $p -Force -ErrorAction SilentlyContinue }; "+
				"schtasks.exe /End /TN '%s' 2>$null | Out-Null; schtasks.exe /Delete /TN '%s' /F 2>$null | Out-Null; "+
				"Write-Output \"STOPPED:$p\"",
			t.ID, t.RemotePID, t.ID, t.ID,
		)
		out := r.pcSSH(ctx, cfg, ps, 15)
		m.mu.Lock()
		t.Status = "killed"
		m.mu.Unlock()
		return fmt.Sprintf("Stopped PC task %s: %s", id, strings.TrimSpace(out))
	}
	m.mu.Lock()
	t.Status = "killed"
	cancel := t.cancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return fmt.Sprintf("Killed phone task %s", id)
}

func (r *Runner) scheduleTask(cfg config.Config, name string, delaySec int, title, message, command, target string) string {
	if delaySec < 1 {
		delaySec = 5
	}
	if delaySec > 86400 {
		delaySec = 86400
	}
	if strings.TrimSpace(title) == "" {
		title = "BionicForge: " + firstNonEmpty(name, "Напоминание")
	}
	if strings.TrimSpace(message) == "" {
		message = "Запланированная задача сработала."
	}
	go func() {
		time.Sleep(time.Duration(delaySec) * time.Second)
		outMsg := message
		if strings.TrimSpace(command) != "" {
			if strings.EqualFold(strings.TrimSpace(target), "pc") {
				out := r.pcSSH(context.Background(), cfg, command, 60)
				outMsg = capBytes(out, 240)
			} else {
				out, _ := r.runShell(context.Background(), cfg, command, "", 60)
				outMsg = capBytes(out, 240)
			}
		}
		PostAndroidNotification(context.Background(), title, outMsg)
	}()
	b, _ := json.Marshal(map[string]any{"scheduled": true, "delay_sec": delaySec, "title": title})
	return string(b)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
