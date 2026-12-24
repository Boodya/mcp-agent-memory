package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/Boodya/mcp-agent-memory/internal/hub"
)

// errWake makes main exit with status 2: Claude Code then wakes the session and
// shows it what the hook printed to stderr.
var errWake = errors.New("wake")

const watchRound = 45 * time.Second

// hookInput is the part of the Claude Code hook input that is used here.
type hookInput struct {
	Event     string `json:"hook_event_name"`
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
}

// watchFunc waits for unread events newer than after.
type watchFunc func(ctx context.Context, agent string, after int64) (ev []hub.Event, known bool, err error)

// runHook connects a local Claude Code session to the agent hub:
//
//	SessionStart  tells Claude the name it has in the hub
//	Stop          keeps waiting in the background and wakes the idle session when something arrives
//	SessionEnd    stops the waiting
func runHook(args []string) error {
	c := newCommon("hook", false)
	agent := c.fs.String("agent", "", "fixed agent name (default: <folder>-<start of the session id>)")
	base := c.fs.String("url", "", "origin of a remote server, e.g. https://memory.example.com (default: the local database)")
	tokenFile := c.fs.String("token-file", "", "file with the token of the remote server (default: $MCP_MEMORY_TOKEN)")
	printConfig := c.fs.Bool("print-config", false, "print the hooks section for Claude Code's settings.json")
	if err := c.fs.Parse(args); err != nil {
		return err
	}
	if *printConfig {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		fmt.Println(hookConfig(exe, args))
		return nil
	}
	var in hookInput
	if err := json.NewDecoder(io.LimitReader(os.Stdin, 1<<20)).Decode(&in); err != nil {
		return fmt.Errorf("this command is run by Claude Code hooks (see --print-config): %w", err)
	}
	name, channel := hookAgentName(in, *agent)
	if in.Event == "SessionStart" {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"hookSpecificOutput": map[string]any{
			"hookEventName": "SessionStart",
			"additionalContext": fmt.Sprintf("Agent hub (memory MCP): if the user asks this session to work with other agents, check in as %q (channel %q). "+
				"After that you are woken automatically when a message arrives, so do not wait for it by polling.", name, channel),
		}})
	}
	dir, err := c.dataDir()
	if err != nil {
		return err
	}
	st := &watchState{path: filepath.Join(dir, "watch", regexp.MustCompile(`[^\p{L}\p{N}._-]`).ReplaceAllString(name, "_")+".json")}
	switch in.Event {
	case "SessionEnd":
		return st.release()
	case "Stop":
	default:
		return nil
	}

	var watch watchFunc
	if *base != "" {
		if watch, err = remoteWatch(*base, *tokenFile); err != nil {
			return err
		}
	} else {
		store, _, err := c.openStore()
		if err != nil {
			return err
		}
		defer store.Close()
		h, err := hub.New(store)
		if err != nil {
			return err
		}
		watch = func(ctx context.Context, agent string, after int64) ([]hub.Event, bool, error) {
			return h.Watch(ctx, agent, after, watchRound)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	msg, err := watchLoop(ctx, st, name, watch, os.Getppid)
	if err != nil || msg == "" {
		return err
	}
	fmt.Fprintln(os.Stderr, msg)
	return errWake
}

// watchLoop waits until there is something to wake the session for. It returns
// "" when the watch is over: a newer watcher took its place, the session ended,
// or the agent never checked in.
func watchLoop(ctx context.Context, st *watchState, name string, watch watchFunc, parent func() int) (string, error) {
	nonce, after, err := st.acquire()
	if err != nil {
		return "", err
	}
	ppid := parent()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { // a long poll must not outlive the session: it would count as listening
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
				if parent() != ppid || !st.held(nonce) {
					cancel()
					return
				}
			}
		}
	}()
	failures := 0
	for {
		ev, known, err := watch(ctx, name, after)
		switch {
		case ctx.Err() != nil:
			return "", nil
		case err != nil:
			failures++ // the server restarts or the laptop sleeps: keep trying, ever slower
			select {
			case <-ctx.Done():
				return "", nil
			case <-time.After(min(time.Duration(failures)*5*time.Second, 2*time.Minute)):
			}
			continue
		case !known:
			return "", nil
		}
		failures = 0
		if len(ev) > 0 {
			// Remember what was announced: if Claude ignores it, the next Stop must not wake it for the same events again.
			if !st.announce(nonce, ev[len(ev)-1].ID) {
				return "", nil
			}
			return wakeMessage(name, ev), nil
		}
	}
}

// wakeMessage names the senders only. The contents are read through agent_inbox,
// where they are marked as coming from another agent.
func wakeMessage(name string, ev []hub.Event) string {
	var from []string
	seen := map[string]bool{}
	for _, e := range ev {
		if !seen[e.Actor] {
			seen[e.Actor] = true
			from = append(from, e.Actor)
		}
	}
	return fmt.Sprintf("Agent hub: %d new for %s, from %s. Read it with agent_inbox(agent=%q) and act on it if it concerns your work.",
		len(ev), name, strings.Join(from, ", "), name)
}

// watchState makes sure one watcher runs per agent: every Stop starts a new one,
// and the older one leaves when it sees that the file has another nonce.
type watchState struct{ path string }

type watchFile struct {
	Nonce     string `json:"nonce"`
	Announced int64  `json:"announced"`
}

func (s *watchState) read() watchFile {
	var f watchFile
	if b, err := os.ReadFile(s.path); err == nil {
		_ = json.Unmarshal(b, &f)
	}
	return f
}

func (s *watchState) write(f watchFile) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(f)
	tmp := fmt.Sprintf("%s.%d.tmp", s.path, os.Getpid())
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *watchState) acquire() (nonce string, announced int64, err error) {
	f := s.read()
	f.Nonce = fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	return f.Nonce, f.Announced, s.write(f)
}

func (s *watchState) held(nonce string) bool { return s.read().Nonce == nonce }

func (s *watchState) announce(nonce string, id int64) bool {
	f := s.read()
	if f.Nonce != nonce {
		return false
	}
	f.Announced = id
	return s.write(f) == nil
}

func (s *watchState) release() error {
	f := s.read()
	if f.Nonce == "" {
		return nil
	}
	f.Nonce = ""
	return s.write(f)
}

var notName = regexp.MustCompile(`[^\p{Ll}\p{Lo}\p{N}]+`)

// hookAgentName derives a stable name from the folder and the session id, so
// that parallel sessions in one project get different names without any setup.
func hookAgentName(in hookInput, fixed string) (name, channel string) {
	channel = strings.Trim(notName.ReplaceAllString(strings.ToLower(filepath.Base(filepath.ToSlash(in.Cwd))), "-"), "-")
	if r := []rune(channel); len(r) > 30 {
		channel = strings.TrimRight(string(r[:30]), "-")
	}
	if channel == "" {
		channel = "claude"
	}
	if fixed != "" {
		return strings.ToLower(fixed), channel
	}
	id := notName.ReplaceAllString(strings.ToLower(in.SessionID), "")
	if len(id) > 4 {
		id = id[:4]
	}
	return strings.Trim(channel+"-"+id, "-"), channel
}

func remoteWatch(base, tokenFile string) (watchFunc, error) {
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(hostPort(u)))) {
		return nil, errors.New("--url must be https://host (plain http only for this machine)")
	}
	token := strings.TrimSpace(os.Getenv("MCP_MEMORY_TOKEN"))
	if tokenFile != "" {
		b, err := os.ReadFile(tokenFile)
		if err != nil {
			return nil, err
		}
		token = strings.TrimSpace(string(b))
	}
	if token == "" {
		return nil, errors.New("no token: set MCP_MEMORY_TOKEN or --token-file")
	}
	client := &http.Client{Timeout: watchRound + 20*time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, agent string, after int64) ([]hub.Event, bool, error) {
		q := url.Values{"agent": {agent}, "after": {fmt.Sprint(after)}, "wait": {fmt.Sprint(int(watchRound.Seconds()))}}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String()+"/ui/api/hub/watch?"+q.Encode(), nil)
		if err != nil {
			return nil, false, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err != nil {
			return nil, false, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, false, fmt.Errorf("server answered %s", resp.Status)
		}
		var out struct {
			Known  bool        `json:"known"`
			Events []hub.Event `json:"events"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out)
		return out.Events, out.Known, err
	}, nil
}

func hostPort(u *url.URL) string {
	if u.Port() == "" {
		return u.Hostname() + ":80"
	}
	return u.Host
}

// hookConfig is the settings.json fragment that installs this command.
func hookConfig(exe string, args []string) string {
	call := []string{"hook"}
	for _, a := range args {
		if a != "--print-config" && a != "-print-config" {
			call = append(call, a)
		}
	}
	entry := func(extra map[string]any) []any {
		h := map[string]any{"type": "command", "command": exe, "args": call}
		for k, v := range extra {
			h[k] = v
		}
		return []any{map[string]any{"hooks": []any{h}}}
	}
	b, _ := json.MarshalIndent(map[string]any{"hooks": map[string]any{
		"SessionStart": entry(nil),
		"Stop":         entry(map[string]any{"asyncRewake": true, "timeout": 86400}),
		"SessionEnd":   entry(nil),
	}}, "", "  ")
	return string(b)
}
