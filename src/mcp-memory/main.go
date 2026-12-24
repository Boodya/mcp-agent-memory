// Command mcp-memory is a personal long-term memory MCP server.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Boodya/mcp-agent-memory/internal/export"
	"github.com/Boodya/mcp-agent-memory/internal/hub"
	"github.com/Boodya/mcp-agent-memory/internal/importer"
	"github.com/Boodya/mcp-agent-memory/internal/install"
	"github.com/Boodya/mcp-agent-memory/internal/mcpserver"
	"github.com/Boodya/mcp-agent-memory/internal/search"
	"github.com/Boodya/mcp-agent-memory/internal/store"
	"github.com/Boodya/mcp-agent-memory/internal/webui"
)

var version = "dev"

const usage = `mcp-memory: personal long-term memory for LLM agents (MCP server)

Usage:
  mcp-memory serve    [--addr 127.0.0.1:8765] [--no-auth] [--no-ui] [--no-agents]   HTTP server at /mcp (bearer token auth) and the web UI at /ui/
  mcp-memory ui       [--addr 127.0.0.1:8765] [--print]     open the web UI of a running server in the browser
  mcp-memory ui-passwd --user NAME [--clear]                set the web UI login; the password is read from stdin or $MCP_MEMORY_UI_PASSWORD
  mcp-memory stdio    [--no-agents]                         stdio server (a client starts it itself)
  mcp-memory hook     [--url URL] [--agent NAME] [--print-config]   Claude Code hook: wakes an idle session when the agent hub has something for it
  mcp-memory install  <client> [--http] [--apply]           set up a client: ` + "claude-code, vscode, cursor, claude-desktop" + `
  mcp-memory export   --out DIR                             write all notes as markdown files
  mcp-memory import   DIR [--map FILE] [--dry-run] [--overwrite]   import a folder of legacy markdown notes
  mcp-memory backup   [--out FILE]                          consistent copy of the database
  mcp-memory search   <query>                               run a search from the command line
  mcp-memory misses   [--limit 30]                          searches that found nothing or only approximately
  mcp-memory token                                          print the HTTP bearer token
  mcp-memory version

Common flags: --db FILE (SQLite file, or $MCP_MEMORY_DB) | --data DIR (default $MCP_MEMORY_HOME or ~/.mcp-memory)
`

func main() {
	log.SetFlags(0)
	log.SetPrefix("mcp-memory: ")
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "serve":
		err = runServe(args)
	case "stdio":
		err = runStdio(args)
	case "ui":
		err = runUI(args)
	case "ui-passwd":
		err = runUIPasswd(args)
	case "hook":
		if err = runHook(args); errors.Is(err, errWake) {
			os.Exit(2)
		}
	case "install":
		err = runInstall(args)
	case "export":
		err = runExport(args)
	case "import":
		err = runImport(args)
	case "backup":
		err = runBackup(args)
	case "search":
		err = runSearch(args)
	case "misses":
		err = runMisses(args)
	case "token":
		err = runToken(args)
	case "version", "--version", "-v":
		fmt.Println(version)
	case "help", "--help", "-h":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

type common struct {
	fs     *flag.FlagSet
	data   string
	db     string
	canary string
}

func newCommon(name string, withCanary bool) *common {
	c := &common{fs: flag.NewFlagSet(name, flag.ContinueOnError)}
	c.fs.SetOutput(os.Stderr)
	c.fs.StringVar(&c.data, "data", "", "data directory (memory.db, token, backups; default $MCP_MEMORY_HOME or ~/.mcp-memory)")
	c.fs.StringVar(&c.db, "db", "", "path to the SQLite file (default <data>/memory.db or $MCP_MEMORY_DB); token and backups go next to it")
	if withCanary {
		c.fs.StringVar(&c.canary, "canary", "", "code word added to server instructions (to test which clients deliver them)")
	}
	return c
}

// dbPath is the explicit SQLite file: --db, else $MCP_MEMORY_DB (unless --data is given), else "".
func (c *common) dbPath() string {
	p := c.db
	if p == "" && c.data == "" {
		p = os.Getenv("MCP_MEMORY_DB")
	}
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

func (c *common) dataDir() (string, error) {
	dir := c.data
	if p := c.dbPath(); dir == "" && p != "" {
		dir = filepath.Dir(p)
	}
	if dir == "" {
		dir = os.Getenv("MCP_MEMORY_HOME")
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".mcp-memory")
	}
	return dir, os.MkdirAll(dir, 0o700)
}

func (c *common) openStore() (*store.Store, string, error) {
	dir, err := c.dataDir()
	if err != nil {
		return nil, "", err
	}
	file := c.dbPath()
	if file == "" {
		file = filepath.Join(dir, "memory.db")
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return nil, "", err
	}
	st, err := store.Open(file)
	return st, dir, err
}

func runStdio(args []string) error {
	c := newCommon("stdio", true)
	noAgents := c.fs.Bool("no-agents", false, "do not offer the agent hub tools (agent_*, task_*)")
	if err := c.fs.Parse(args); err != nil {
		return err
	}
	st, _, err := c.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg := mcpserver.Config{Version: version, Canary: c.canary}
	if !*noAgents {
		if cfg.Hub, err = hub.New(st); err != nil {
			return err
		}
	}
	srv := mcpserver.New(st, cfg)
	return srv.Run(ctx, &mcp.StdioTransport{})
}

func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func runServe(args []string) error {
	c := newCommon("serve", true)
	addr := c.fs.String("addr", "127.0.0.1:8765", "listen address")
	noAuth := c.fs.Bool("no-auth", false, "disable bearer token auth (loopback addresses only)")
	noUI := c.fs.Bool("no-ui", false, "do not serve the web UI at /ui/")
	noAgents := c.fs.Bool("no-agents", false, "turn the agent hub off: no agent_* and task_* tools, no Agents section, no triggers")
	publicURL := c.fs.String("public-url", "", "public origin for get_link, e.g. https://memory.example.com (default $MCP_MEMORY_PUBLIC_URL, else taken from the request headers)")
	if err := c.fs.Parse(args); err != nil {
		return err
	}
	if *publicURL == "" {
		*publicURL = os.Getenv("MCP_MEMORY_PUBLIC_URL")
	}
	if *noAuth && !isLoopback(*addr) {
		return errors.New("--no-auth is only allowed on a loopback address")
	}
	st, dir, err := c.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	token := ""
	if !*noAuth {
		if token, err = mcpserver.LoadOrCreateToken(dir); err != nil {
			return err
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg := mcpserver.Config{Version: version, Canary: c.canary, PublicURL: *publicURL}
	ui := webui.New(st, token, dir, version)
	if !*noAgents {
		h, err := hub.New(st)
		if err != nil {
			return err
		}
		cfg.Hub = h
		secrets := hub.NewSecrets(dir)
		disp := hub.NewDispatcher(h, secrets, version, *publicURL)
		ui.EnableHub(h, secrets, disp)
		done := make(chan struct{})
		go func() { disp.Run(ctx); close(done) }()
		defer func() { stop(); <-done }() // before the store closes
	}
	srv := mcpserver.New(st, cfg)
	var extra []func(*http.ServeMux)
	if !*noUI {
		extra = append(extra, ui.Register, func(mux *http.ServeMux) {
			mux.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, webui.Prefix, http.StatusFound) })
		})
	}
	// Requests that wait (agent_inbox, the live agents page) end with the server instead of holding up the shutdown.
	httpSrv := &http.Server{Addr: *addr, Handler: mcpserver.HTTPHandler(srv, token, extra...), ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(sctx)
	}()
	log.Printf("listening on http://%s/mcp (data: %s)", *addr, dir)
	if !*noUI {
		log.Printf("web UI: http://%s%s (run `mcp-memory ui` to open it signed in)", *addr, webui.Prefix)
	}
	if token != "" {
		log.Printf("auth: Authorization: Bearer <token>; run `mcp-memory token` to print it, `mcp-memory install <client> --http` to configure a client")
	}
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func runUI(args []string) error {
	c := newCommon("ui", false)
	addr := c.fs.String("addr", "127.0.0.1:8765", "address of the running server")
	printOnly := c.fs.Bool("print", false, "print the URL instead of opening the browser")
	if err := c.fs.Parse(args); err != nil {
		return err
	}
	dir, err := c.dataDir()
	if err != nil {
		return err
	}
	tok, err := mcpserver.LoadOrCreateToken(dir)
	if err != nil {
		return err
	}
	// The token goes in the URL fragment: it never reaches the server or its logs,
	// the page swaps it for a session cookie and removes it from the address bar.
	url := "http://" + *addr + webui.Prefix + "#token=" + tok
	if *printOnly {
		fmt.Println(url)
		return nil
	}
	if err := openBrowser(url); err != nil {
		fmt.Println("could not open a browser automatically; open this address:", url)
		return nil
	}
	fmt.Println("opened the web UI at http://" + *addr + webui.Prefix)
	return nil
}

// runUIPasswd stores the web UI login. Only a salted hash is written, to <data>/ui-credentials.json (mode 0600).
// The password is never taken from the command line, where it would show up in process lists and shell history.
func runUIPasswd(args []string) error {
	c := newCommon("ui-passwd", false)
	user := c.fs.String("user", "", "login name")
	clear := c.fs.Bool("clear", false, "remove the login (the UI then accepts the server token again)")
	if err := c.fs.Parse(args); err != nil {
		return err
	}
	dir, err := c.dataDir()
	if err != nil {
		return err
	}
	if *clear {
		if err := webui.ClearCredentials(dir); err != nil {
			return err
		}
		fmt.Println("web UI login removed")
		return nil
	}
	if strings.TrimSpace(*user) == "" {
		return errors.New("--user is required")
	}
	pw := os.Getenv("MCP_MEMORY_UI_PASSWORD")
	if pw == "" {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return errors.New("no password: pipe it on stdin or set MCP_MEMORY_UI_PASSWORD")
		}
		pw = strings.TrimRight(line, "\r\n")
	}
	cr, err := webui.NewCredentials(*user, pw)
	if err != nil {
		return err
	}
	if err := webui.SaveCredentials(dir, cr); err != nil {
		return err
	}
	fmt.Printf("web UI login saved for %q (%s)\n", cr.User, filepath.Join(dir, webui.CredsFile))
	return nil
}

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}

func runInstall(args []string) error {
	// allow the client name before or after flags
	var client string
	var rest []string
	for _, a := range args {
		if client == "" && !strings.HasPrefix(a, "-") {
			client = a
		} else {
			rest = append(rest, a)
		}
	}
	c := newCommon("install", false)
	useHTTP := c.fs.Bool("http", false, "configure the client to connect to a running `serve` instance")
	addr := c.fs.String("addr", "127.0.0.1:8765", "address of the running server (with --http)")
	apply := c.fs.Bool("apply", false, "write the configuration instead of printing it")
	name := c.fs.String("name", "memory", "server name in the client config")
	if err := c.fs.Parse(rest); err != nil {
		return err
	}
	if client == "" {
		return fmt.Errorf("client required: %s", strings.Join(install.Clients, ", "))
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	spec := install.Spec{Name: *name, Exe: exe, HTTP: *useHTTP, URL: "http://" + *addr + "/mcp"}
	if c.db != "" {
		spec.Args = []string{"--db", c.dbPath()}
	} else if c.data != "" {
		abs, _ := filepath.Abs(c.data)
		spec.Args = []string{"--data", abs}
	}
	if *useHTTP {
		dir, err := c.dataDir()
		if err != nil {
			return err
		}
		if spec.Token, err = mcpserver.LoadOrCreateToken(dir); err != nil {
			return err
		}
	}
	if !*apply {
		snip, err := install.Snippet(client, spec)
		if err != nil {
			return err
		}
		fmt.Println(snip)
		fmt.Println("\n(use --apply to write it automatically)")
		return nil
	}
	msg, err := install.Apply(client, spec)
	if err != nil {
		return err
	}
	fmt.Println(msg)
	return nil
}

func runImport(args []string) error {
	dir := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		dir, args = args[0], args[1:]
	}
	c := newCommon("import", false)
	mapFile := c.fs.String("map", "", "JSON file with skip list and per-note overrides")
	dry := c.fs.Bool("dry-run", false, "analyse and report only, write nothing")
	overwrite := c.fs.Bool("overwrite", false, "replace notes that already exist (default: keep them)")
	verbose := c.fs.Bool("v", false, "list every planned note")
	if err := c.fs.Parse(args); err != nil {
		return err
	}
	if dir == "" {
		dir = c.fs.Arg(0)
	}
	if dir == "" {
		return errors.New("source directory required: mcp-memory import DIR")
	}
	var cfg importer.Config
	if *mapFile != "" {
		var err error
		if cfg, err = importer.LoadConfig(*mapFile); err != nil {
			return err
		}
	}
	plan, err := importer.Build(dir, cfg)
	if err != nil {
		return err
	}
	byType := map[string]int{}
	for _, it := range plan.Items {
		byType[it.Type]++
		if *verbose {
			fmt.Printf("%-10s %-60s <- %s\n", it.Type, it.Path, it.Source)
		}
	}
	fmt.Printf("planned %d notes: %v\n", len(plan.Items), byType)
	for _, g := range []struct {
		name string
		list []string
	}{{"skipped", plan.Skipped}, {"split (over 20 KB)", plan.Split}, {"secrets redacted", plan.Redacted}, {"warnings", plan.Warnings}} {
		if len(g.list) > 0 {
			fmt.Printf("\n%s (%d):\n", g.name, len(g.list))
			for _, l := range g.list {
				fmt.Println("  " + l)
			}
		}
	}
	if *dry {
		fmt.Println("\ndry run: nothing written")
		return nil
	}
	st, _, err := c.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	res := importer.Apply(context.Background(), st, plan, *overwrite)
	fmt.Printf("\ncreated %d, updated %d, unchanged %d, already existed %d, errors %d\n", res.Created, res.Updated, res.Unchanged, res.Existing, len(res.Errors))
	for _, e := range res.Errors {
		fmt.Println("  ERROR " + e)
	}
	if len(res.Errors) > 0 {
		return fmt.Errorf("%d notes failed", len(res.Errors))
	}
	return nil
}

func runExport(args []string) error {
	c := newCommon("export", false)
	out := c.fs.String("out", "", "output directory (required)")
	if err := c.fs.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return errors.New("--out is required")
	}
	st, _, err := c.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	notes, err := st.All(context.Background())
	if err != nil {
		return err
	}
	n, err := export.Write(notes, *out)
	if err != nil {
		return err
	}
	fmt.Printf("exported %d notes to %s\n", n, *out)
	return nil
}

func runBackup(args []string) error {
	c := newCommon("backup", false)
	out := c.fs.String("out", "", "backup file (default: <data>/backups/memory-<timestamp>.db)")
	if err := c.fs.Parse(args); err != nil {
		return err
	}
	st, dir, err := c.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	dest := *out
	if dest == "" {
		dest = filepath.Join(dir, "backups", "memory-"+time.Now().Format("20060102-150405")+".db")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	if err := st.Backup(context.Background(), dest); err != nil {
		return err
	}
	fmt.Println("backup written to", dest)
	return nil
}

func runSearch(args []string) error {
	var query []string
	var rest []string
	for i := 0; i < len(args); i++ {
		if strings.HasPrefix(args[i], "-") {
			rest = append(rest, args[i])
			if !strings.Contains(args[i], "=") && i+1 < len(args) {
				i++
				rest = append(rest, args[i])
			}
		} else {
			query = append(query, args[i])
		}
	}
	c := newCommon("search", false)
	limit := c.fs.Int("limit", search.DefaultLimit, "max results")
	if err := c.fs.Parse(rest); err != nil {
		return err
	}
	st, _, err := c.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	res, err := search.New(st).Search(context.Background(), search.Params{Query: strings.Join(query, " "), Limit: *limit})
	if err != nil {
		return err
	}
	fmt.Printf("%d results (stage %d, approx=%v)\n", len(res.Hits), res.Stage, res.Approx)
	for i, h := range res.Hits {
		p := h.Path
		if h.Anchor != "" {
			p += "#" + h.Anchor
		}
		fmt.Printf("%d. %s [%s] score=%.2f stage=%d\n   %s\n", i+1, p, h.Type, h.Score, h.Stage, h.Snippet)
	}
	if len(res.DidYouMean) > 0 {
		fmt.Println("did you mean:", strings.Join(res.DidYouMean, ", "))
	}
	return nil
}

func runMisses(args []string) error {
	c := newCommon("misses", false)
	limit := c.fs.Int("limit", 30, "max rows")
	if err := c.fs.Parse(args); err != nil {
		return err
	}
	st, _, err := c.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	ms, err := st.Misses(context.Background(), *limit)
	if err != nil {
		return err
	}
	if len(ms) == 0 {
		fmt.Println("no misses recorded")
		return nil
	}
	for _, m := range ms {
		fmt.Printf("%s  stage %d  results %d  %q\n", m.When.Format("2006-01-02 15:04"), m.Stage, m.Results, m.Query)
	}
	return nil
}

func runToken(args []string) error {
	c := newCommon("token", false)
	if err := c.fs.Parse(args); err != nil {
		return err
	}
	dir, err := c.dataDir()
	if err != nil {
		return err
	}
	tok, err := mcpserver.LoadOrCreateToken(dir)
	if err != nil {
		return err
	}
	_, err = io.WriteString(os.Stdout, tok+"\n")
	return err
}
