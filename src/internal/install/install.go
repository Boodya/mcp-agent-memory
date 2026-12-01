// Package install prints or writes MCP client configuration for this server.
package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Spec describes how a client should reach the server.
type Spec struct {
	Name    string   // server name in the client config
	Exe     string   // absolute path to this binary (stdio mode)
	Args    []string // extra args after "stdio", e.g. --data
	HTTP    bool
	URL     string
	Token   string
	Version string
}

// Clients lists supported client identifiers.
var Clients = []string{"claude-code", "vscode", "cursor", "claude-desktop"}

func (s Spec) stdioArgs() []string { return append([]string{"stdio"}, s.Args...) }

func (s Spec) entry(client string) map[string]any {
	if s.HTTP {
		e := map[string]any{"url": s.URL, "headers": map[string]string{"Authorization": "Bearer " + s.Token}}
		if client == "vscode" {
			e["type"] = "http"
		}
		return e
	}
	e := map[string]any{"command": s.Exe, "args": s.stdioArgs()}
	if client == "vscode" {
		e["type"] = "stdio"
	}
	return e
}

func rootKey(client string) string {
	if client == "vscode" {
		return "servers"
	}
	return "mcpServers"
}

func quoteArg(s string) string {
	if strings.ContainsAny(s, " \t\"") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

// claudeCodeArgs returns the arguments for `claude mcp add`.
func claudeCodeArgs(s Spec) []string {
	if s.HTTP {
		return []string{"mcp", "add", "--scope", "user", "--transport", "http", s.Name, s.URL, "--header", "Authorization: Bearer " + s.Token}
	}
	return append([]string{"mcp", "add", "--scope", "user", s.Name, "--", s.Exe}, s.stdioArgs()...)
}

// Snippet returns the manual setup text for a client.
func Snippet(client string, s Spec) (string, error) {
	switch client {
	case "claude-code":
		parts := []string{"claude"}
		for _, a := range claudeCodeArgs(s) {
			parts = append(parts, quoteArg(a))
		}
		return strings.Join(parts, " "), nil
	case "vscode", "cursor", "claude-desktop":
		if client == "claude-desktop" && s.HTTP {
			return "", errors.New("Claude Desktop config supports local (stdio) servers only: run without --http")
		}
		b, _ := json.MarshalIndent(map[string]any{rootKey(client): map[string]any{s.Name: s.entry(client)}}, "", "  ")
		p, _ := configPath(client)
		return fmt.Sprintf("Add to %s:\n%s", p, b), nil
	}
	return "", fmt.Errorf("unknown client %q (supported: %s)", client, strings.Join(Clients, ", "))
}

func configPath(client string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	appData := func(app, file string) string {
		switch runtime.GOOS {
		case "windows":
			base := os.Getenv("APPDATA")
			if base == "" {
				base = filepath.Join(home, "AppData", "Roaming")
			}
			return filepath.Join(base, app, file)
		case "darwin":
			return filepath.Join(home, "Library", "Application Support", app, file)
		default:
			return filepath.Join(home, ".config", app, file)
		}
	}
	switch client {
	case "vscode":
		return appData(filepath.Join("Code", "User"), "mcp.json"), nil
	case "claude-desktop":
		return appData("Claude", "claude_desktop_config.json"), nil
	case "cursor":
		return filepath.Join(home, ".cursor", "mcp.json"), nil
	}
	return "", fmt.Errorf("no config file for %q", client)
}

// Apply writes the configuration. It returns a human-readable description of what it did.
func Apply(client string, s Spec) (string, error) {
	if client == "claude-code" {
		bin, err := exec.LookPath("claude")
		if err != nil {
			snip, _ := Snippet(client, s)
			return "", fmt.Errorf("`claude` CLI not found in PATH. Run manually:\n%s", snip)
		}
		_ = exec.Command(bin, "mcp", "remove", "--scope", "user", s.Name).Run() // replace an old entry
		out, err := exec.Command(bin, claudeCodeArgs(s)...).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("claude mcp add failed: %v\n%s", err, out)
		}
		return strings.TrimSpace(string(out)), nil
	}
	if client == "claude-desktop" && s.HTTP {
		return "", errors.New("Claude Desktop config supports local (stdio) servers only: run without --http")
	}
	path, err := configPath(client)
	if err != nil {
		return "", err
	}
	cfg := map[string]any{}
	if raw, err := os.ReadFile(path); err == nil {
		if strings.TrimSpace(string(raw)) != "" {
			if err := json.Unmarshal(raw, &cfg); err != nil {
				snip, _ := Snippet(client, s)
				return "", fmt.Errorf("cannot parse %s (comments or invalid JSON?): %v\nAdd the entry manually.\n%s", path, err, snip)
			}
		}
		if err := os.WriteFile(path+".bak", raw, 0o600); err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	key := rootKey(client)
	servers, _ := cfg[key].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	servers[s.Name] = s.entry(client)
	cfg[key] = servers
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	out, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(path, append(out, '\n'), 0o600); err != nil {
		return "", err
	}
	return "updated " + path + " (previous version saved as .bak). Restart the client.", nil
}
