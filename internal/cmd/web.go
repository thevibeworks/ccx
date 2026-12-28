package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/thevibeworks/ccx/internal/catalog"
	"github.com/thevibeworks/ccx/internal/config"
	"github.com/thevibeworks/ccx/internal/db"
	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/provider"
	"github.com/thevibeworks/ccx/internal/web"
)

var webCmd = &cobra.Command{
	Use:   "web",
	Short: "Everything in the browser",
	Long: `Start ccx web UI for browsing agent sessions.

Deep-link flags:
  --project [path]   Open directly to a project page
  --session <id>     Open directly to a session (full UUID or short prefix)
  --latest           Open to the most recent session in the current workspace

Links for a status line or a script: /s/<id> opens a session and /s/<id>/3.4
a step of it, whatever its workspace. The start of an id is enough while only
one session has it; otherwise the page asks which one is meant.

If the server is already running on the target port, these flags open
the browser without starting a second server.

Features:
  - Every session in one list, by workspace, account, agent and time
  - Which sessions are at work, and which wait for your answer
  - A session reads as a conversation; each step's work opens in place
  - Steps carry the numbers "ccx trace" uses: ?turn=3.4 opens turn 3, step 4
  - Find inside a session, and search inside all of them, agents included
  - Live sessions grow as you read
  - Follows the system theme; press ? for the keys

Who can read it: anybody who can reach the port; there is no login. The
server answers to localhost, IP addresses, names without a dot, names
under .localhost, .local and .internal, and the --host name. Any other
name gets a 403, because a web site could point its own name here and
read your sessions through your browser. Behind a tunnel or a reverse
proxy, name the host it is reached by:

  ccx web --allow-host ccx.example.com        (repeatable)
  CCX_ALLOW_HOSTS=ccx.example.com ccx web     (or allow_hosts in config.yaml)

Opens browser automatically. Use --no-open to disable.`,
	RunE: runWeb,
}

var (
	webPort    int
	webHost    string
	webAllow   []string
	webNoOpen  bool
	webProject string
	webSession string
	webLatest  bool
)

func init() {
	webCmd.Flags().IntVarP(&webPort, "port", "p", 8080, "port to listen on")
	webCmd.Flags().StringVar(&webHost, "host", "localhost", "host to bind to")
	webCmd.Flags().StringArrayVar(&webAllow, "allow-host", nil, "also answer to this host name, for a tunnel or a reverse proxy (repeatable)")
	webCmd.Flags().BoolVar(&webNoOpen, "no-open", false, "don't open browser automatically")
	webCmd.Flags().StringVar(&webProject, "project", "", "open project page (path or name; empty = current workspace)")
	webCmd.Flags().Lookup("project").NoOptDefVal = "."
	webCmd.Flags().StringVar(&webSession, "session", "", "open a specific session by ID or short prefix")
	webCmd.Flags().BoolVar(&webLatest, "latest", false, "open the most recent session in the current workspace")
	webCmd.MarkFlagsMutuallyExclusive("project", "session", "latest")

	rootCmd.AddCommand(webCmd)
}

func runWeb(cmd *cobra.Command, args []string) error {
	backend := provider.Default()
	addr := fmt.Sprintf("%s:%d", webHost, webPort)
	baseURL := fmt.Sprintf("http://%s", addr)

	deepPath, err := resolveDeepLink(backend, cmd)
	if err != nil {
		return err
	}
	targetURL := baseURL + deepPath

	switch other, state := whoServes(baseURL); state {
	case somethingElse:
		return fmt.Errorf("%s is taken by a server that is not ccx; choose another with --port", baseURL)
	case ccxServes:
		fmt.Printf("Already running at %s: %s\n", baseURL, describeServer(other))
		if other.Version != version {
			fmt.Fprintf(os.Stderr, "This is ccx %s, and that is what you will see there: ccx %s. Stop it, or start this one with --port %d.\n",
				version, other.versionName(), webPort+1)
		}
		if deepPath != "" {
			fmt.Printf("Opening: %s\n", targetURL)
		}
		if !webNoOpen {
			openBrowser(targetURL)
		}
		return nil
	}

	dataDir := config.DataDir()
	if err := db.Init(dataDir); err != nil {
		fmt.Printf("Warning: Could not initialize database: %v\n", err)
	}
	defer db.Close()

	fmt.Printf("Starting ccx web server...\n")
	for _, home := range backend.Homes() {
		fmt.Printf("Source: %s\n", home)
	}
	fmt.Printf("Database: %s\n", dataDir)
	if deepPath != "" {
		fmt.Printf("URL: %s\n\n", targetURL)
	} else {
		fmt.Printf("URL: %s\n\n", baseURL)
	}

	if !webNoOpen {
		openBrowser(targetURL)
	}

	web.Version = version
	return web.Serve(addr, append(webAllow, config.AllowHosts()...), backend)
}

func resolveDeepLink(backend provider.Backend, cmd *cobra.Command) (string, error) {
	projectFlagSet := cmd.Flags().Changed("project")

	switch {
	case webSession != "":
		return resolveSessionLink(backend, webSession)
	case webLatest:
		return resolveLatestLink(backend)
	case projectFlagSet:
		return resolveProjectLink(backend, webProject)
	default:
		return "", nil
	}
}

func resolveProjectLink(backend provider.Backend, path string) (string, error) {
	if path == "" || path == "." {
		cwd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("--project: %w", err)
		}
		path = cwd
	}

	project, err := findProjectByPath(backend, path)
	if err != nil {
		return "", fmt.Errorf("--project: %w", err)
	}
	if project == nil {
		return "", fmt.Errorf("--project: no project found for %s", path)
	}

	return "/project/" + project.EncodedName, nil
}

func resolveSessionLink(backend provider.Backend, sessionID string) (string, error) {
	_, sessionID = parseSessionArg(sessionID)
	projects, err := backend.DiscoverProjects()
	if err != nil {
		return "", fmt.Errorf("--session: %w", err)
	}

	// Collect all sessions, try exact then prefix match
	var allSessions []sessionWithProject
	for _, p := range projects {
		for _, s := range p.Sessions {
			allSessions = append(allSessions, sessionWithProject{session: s, project: p})
		}
	}

	// Exact match first
	for _, sp := range allSessions {
		if sp.session.ID == sessionID {
			return "/session/" + sp.project.EncodedName + "/" + sp.session.ID, nil
		}
	}

	// Prefix match
	var matches []sessionWithProject
	for _, sp := range allSessions {
		if strings.HasPrefix(sp.session.ID, sessionID) {
			matches = append(matches, sp)
		}
	}

	switch len(matches) {
	case 0:
		return "", fmt.Errorf("--session: no session matches %q", sessionID)
	case 1:
		sp := matches[0]
		return "/session/" + sp.project.EncodedName + "/" + sp.session.ID, nil
	default:
		var ids []string
		for _, sp := range matches {
			short := sp.session.ID
			if len(short) > 12 {
				short = short[:12]
			}
			ids = append(ids, short)
		}
		return "", fmt.Errorf("--session: %q is ambiguous, matches %d sessions: %s",
			sessionID, len(matches), strings.Join(ids, ", "))
	}
}

type sessionWithProject struct {
	session *parser.Session
	project *parser.Project
}

func resolveLatestLink(backend provider.Backend) (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("--latest: %w", err)
	}

	project, err := findProjectByPath(backend, cwd)
	if err != nil {
		return "", fmt.Errorf("--latest: %w", err)
	}
	if project == nil {
		return "", fmt.Errorf("--latest: no project found for current workspace")
	}

	if len(project.Sessions) == 0 {
		return "", fmt.Errorf("--latest: project has no sessions")
	}

	latest := project.Sessions[0]
	for _, s := range project.Sessions[1:] {
		if s.EndTime.After(latest.EndTime) {
			latest = s
		}
	}

	return "/session/" + project.EncodedName + "/" + latest.ID, nil
}

func findProjectByPath(backend provider.Backend, path string) (*parser.Project, error) {
	projects, err := backend.DiscoverProjects()
	if err != nil {
		return nil, err
	}

	for _, p := range projects {
		if catalog.ProjectMatchesWorkspace(p, path) {
			return p, nil
		}
	}

	for _, p := range projects {
		if catalog.ProjectMatchesName(p, path) {
			return p, nil
		}
	}

	return nil, nil
}

type serverState int

const (
	nobody serverState = iota
	ccxServes
	somethingElse
)

// server is a ccx that answers on a port. Several can run on one machine, in
// containers that share its network, and need not be the same version.
type server struct{ web.About }

func (s server) versionName() string {
	if s.Version == "" {
		return "older than 0.21"
	}
	return s.Version
}

func whoServes(baseURL string) (server, serverState) {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(baseURL + "/api/about")
	if err != nil {
		return server{}, nobody
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var s server
	if resp.StatusCode == http.StatusOK && json.Unmarshal(body, &s.About) == nil && s.Name == "ccx" {
		return s, ccxServes
	}
	// A ccx without that address answers with its own page.
	if bytes.Contains(body, []byte("github.com/thevibeworks/ccx")) {
		return server{}, ccxServes
	}
	return server{}, somethingElse
}

func describeServer(s server) string {
	out := "ccx " + s.versionName()
	if s.PID > 0 {
		out += fmt.Sprintf(", pid %d, since %s, reads %s", s.PID, s.Started.Local().Format("2006-01-02 15:04"), strings.Join(s.Homes, ", "))
	}
	return out
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		return
	}
	_ = cmd.Start()
}
