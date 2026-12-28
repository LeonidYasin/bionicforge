package config

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
)

const (
	AppName     = "BionicForge"
	AppVersion  = "1.2.21"
	VersionCode = 33
	PackageID   = "com.bionicforge.agent"
)

type MCPConfig struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Token string `json:"token,omitempty"`
}

type Config struct {
	WorkspaceDir       string      `json:"workspace_dir"`
	DataDir            string      `json:"data_dir"`
	BindAddr           string      `json:"bind_addr"`
	PCBaseURL          string      `json:"pc_base_url"`
	PCKey              string      `json:"pc_key"`
	PhoneBaseURL       string      `json:"phone_base_url"`
	PhoneKey           string      `json:"phone_key"`
	EmbedBaseURL       string      `json:"embed_base_url"`
	CloudBaseURL       string      `json:"cloud_base_url"`
	CloudKey           string      `json:"cloud_key"`
	CloudModel         string      `json:"cloud_model"`
	CloudAutoBestFree  bool        `json:"cloud_auto_best_free"`
	ColabBaseURL       string      `json:"colab_base_url,omitempty"`
	ColabKey           string      `json:"colab_key,omitempty"`
	ColabModel         string      `json:"colab_model,omitempty"`
	RouteMode          string      `json:"route_mode"`   // auto | pc | colab | phone | cloud
	ActiveModel        string      `json:"active_model"` // auto | pc/<id> | colab/<id> | phone/<id> | cloud/<id>
	SupervisorEnabled      bool        `json:"supervisor_enabled"`
	SupervisorPeriodic     bool        `json:"supervisor_periodic"`
	SupervisorModel        string      `json:"supervisor_model,omitempty"`
	MaxConcurrentSubagents int         `json:"max_concurrent_subagents,omitempty"`
	ReasoningEffortMode    string      `json:"reasoning_effort_mode,omitempty"` // auto | off | low | high
	SSHHost            string      `json:"ssh_host"`
	SSHUser            string      `json:"ssh_user"`
	SSHKeyPath         string      `json:"ssh_key_path"`
	TubePilotURL       string      `json:"tubepilot_url"`
	TitaniumURL        string      `json:"titanium_url"`
	TitaniumToken      string      `json:"titanium_token"`
	CustomMCP          []MCPConfig `json:"custom_mcp,omitempty"`
	ExtraPath          string      `json:"extra_path"`
	MaxAgentSteps      int         `json:"max_agent_steps"`
	VisionTimeoutSec   int         `json:"vision_timeout_sec,omitempty"` // seconds; <=0 falls back to default (240)
	ConfirmDestructive bool        `json:"confirm_destructive"`
	ExtraSystemPrompt  string      `json:"extra_system_prompt,omitempty"`
	// InstalledVersion / InstalledVersionCode are runtime-only (set from the host app via env); never persisted.
	InstalledVersion    string      `json:"-"`
	InstalledVersionCode int64      `json:"-"`
}

func Default(dataDir string) Config {
	if dataDir == "" {
		home, _ := os.UserHomeDir()
		if home == "" {
			home = "."
		}
		dataDir = filepath.Join(home, ".local", "share", "bionicforge")
	}
	ws := "/storage/emulated/0/AntigravityWorkspace"
	if _, err := os.Stat(ws); err != nil {
		if cwd, err2 := os.Getwd(); err2 == nil {
			ws = cwd
		}
	}
	return Config{
		WorkspaceDir:       ws,
		DataDir:            dataDir,
		BindAddr:           "127.0.0.1:8790",
		PCBaseURL:          "http://192.168.0.50:8080/v1",
		PCKey:              "local",
		PhoneBaseURL:       "http://127.0.0.1:8080/v1",
		PhoneKey:           "local",
		EmbedBaseURL:       "http://127.0.0.1:8080/v1",
		RouteMode:          "auto",
		ActiveModel:        "auto",
		SupervisorEnabled:      true,
		CloudAutoBestFree:      true,
		SupervisorPeriodic:     false,
		MaxConcurrentSubagents: 2,
		ReasoningEffortMode:    "auto",
		SSHHost:            "192.168.0.50:22",
		SSHUser:            "l",
		SSHKeyPath:         filepath.Join(dataDir, "ssh_id_ed25519"),
		TubePilotURL:       "http://127.0.0.1:8778/mcp",
		TitaniumURL:        "http://127.0.0.1:8775/mcp",
		MaxAgentSteps:      0, // 0 = dynamic progress-driven budget
		VisionTimeoutSec:   240,
		ConfirmDestructive: true,
	}
}

func Load(dataDir string) (Config, error) {
	cfg := Default(dataDir)
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return cfg, err
	}
	path := filepath.Join(cfg.DataDir, "config.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			_ = Save(cfg)
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, err
	}
	if !bytes.Contains(raw, []byte(`"supervisor_enabled"`)) {
		cfg.SupervisorEnabled = true
	}
	if !bytes.Contains(raw, []byte(`"cloud_auto_best_free"`)) {
		cfg.CloudAutoBestFree = true
	}
	if cfg.DataDir == "" {
		cfg.DataDir = dataDir
	}
	if cfg.SSHKeyPath == "" {
		cfg.SSHKeyPath = filepath.Join(cfg.DataDir, "ssh_id_ed25519")
	}
	if cfg.BindAddr == "" {
		cfg.BindAddr = "127.0.0.1:8790"
	}
	return cfg, nil
}

func Save(cfg Config) error {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(cfg.DataDir, "config.json.tmp")
	dst := filepath.Join(cfg.DataDir, "config.json")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// PublicSSHKey returns the OpenSSH public key line if the private key exists.
func PublicSSHKey(cfg Config) string {
	for _, candidate := range []string{cfg.SSHKeyPath, filepath.Join(cfg.DataDir, "ssh_id_ed25519")} {
		if candidate == "" {
			continue
		}
		if raw, err := os.ReadFile(candidate); err == nil {
			if signer, err := ssh.ParsePrivateKey(raw); err == nil {
				return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
			}
		}
	}
	return ""
}

// EnsureSSHKey generates an Ed25519 keypair in cfg.SSHKeyPath if missing, or forces regeneration.
func EnsureSSHKey(cfg *Config, force bool) (string, error) {
	if cfg.SSHKeyPath == "" {
		cfg.SSHKeyPath = filepath.Join(cfg.DataDir, "ssh_id_ed25519")
	}
	if !force {
		if pub := PublicSSHKey(*cfg); pub != "" {
			return pub, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(cfg.SSHKeyPath), 0o700); err != nil {
		return "", err
	}
	pubKey, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	block, err := ssh.MarshalPrivateKey(privKey, "bionicforge-android")
	if err != nil {
		return "", err
	}
	privBytes := pem.EncodeToMemory(block)
	if err := os.WriteFile(cfg.SSHKeyPath, privBytes, 0o600); err != nil {
		return "", err
	}
	sshPub, err := ssh.NewPublicKey(pubKey)
	if err != nil {
		return "", err
	}
	pubLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " bionicforge-android"
	_ = os.WriteFile(cfg.SSHKeyPath+".pub", []byte(pubLine+"\n"), 0o644)
	return pubLine, nil
}
