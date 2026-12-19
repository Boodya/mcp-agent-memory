package mcpserver

import (
	"context"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Boodya/mcp-agent-memory/internal/chunker"
	"github.com/Boodya/mcp-agent-memory/internal/store"
)

// uiPrefix is where the web UI is mounted (see internal/webui.Prefix).
const uiPrefix = "/ui"

type linkIn struct {
	Path    string `json:"path" jsonschema:"note path, e.g. /reports/weekly.md (optionally with #section)"`
	Section string `json:"section,omitempty" jsonschema:"link straight to this section (heading title or slug)"`
}

func (s *server) getLink(ctx context.Context, req *mcp.CallToolRequest, in linkIn) (*mcp.CallToolResult, any, error) {
	path, section := in.Path, in.Section
	if i := strings.Index(path, "#"); i >= 0 {
		if section == "" {
			section = path[i+1:]
		}
		path = path[:i]
	}
	n, err := s.st.Get(ctx, path)
	if err != nil {
		return s.fail(ctx, req, "get_link", path, err), nil, nil
	}
	slug := ""
	if section != "" {
		sec, ok := chunker.FindSection(chunker.Sections(n.Body), section)
		if !ok {
			return s.fail(ctx, req, "get_link", n.Path, store.UserError("section not found: "+section+sectionList(n.Body))), nil, nil
		}
		slug = sec.Slug
	}
	base := s.publicBase(req)
	if base == "" {
		return s.fail(ctx, req, "get_link", n.Path, store.UserError(
			"public URL is not configured: start the server with --public-url https://host (or $MCP_MEMORY_PUBLIC_URL)")), nil, nil
	}
	return s.finish(ctx, req, store.Event{Tool: "get_link", Path: n.Path}, noteURL(base, n.Path, slug), false), nil, nil
}

// noteURL is the web UI address of a note, optionally of one section.
func noteURL(base, path, slug string) string {
	u := url.URL{Path: uiPrefix + "/note" + path}
	out := strings.TrimRight(base, "/") + u.EscapedPath()
	if slug != "" {
		f := url.URL{Fragment: slug}
		out += "#" + f.EscapedFragment()
	}
	return out
}

// publicBase is the externally visible origin of this server: the configured
// one, else what the reverse proxy forwarded with the request.
func (s *server) publicBase(req *mcp.CallToolRequest) string {
	if b := cleanBase(s.cfg.PublicURL); b != "" {
		return b
	}
	if req == nil || req.Extra == nil || req.Extra.Header == nil {
		return ""
	}
	h := req.Extra.Header
	host := firstValue(h.Get("X-Forwarded-Host"))
	if host == "" {
		host = h.Get("Host")
	}
	proto := strings.ToLower(firstValue(h.Get("X-Forwarded-Proto")))
	if proto != "https" {
		proto = "http"
	}
	if host == "" {
		return ""
	}
	return cleanBase(proto + "://" + host)
}

func firstValue(v string) string {
	if i := strings.Index(v, ","); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}

// cleanBase returns scheme://host[:port] (any path is kept without a trailing
// slash), or "" if s is not a plain http(s) origin.
func cleanBase(s string) string {
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(u.EscapedPath(), "/")
}
