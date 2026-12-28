package cli

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/brief"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/explain"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	traceotel "github.com/UseTrace-SI/trace-cli/internal/otel"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
	"github.com/spf13/cobra"
)

func dashboardCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var port int
	var review bool
	var line string
	cmd := &cobra.Command{Use: "dashboard", Short: "Serve a local read-only web dashboard", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		start := dashboardStart{review: review}
		if c.Flags().Changed("line") {
			target, err := explain.ParseTarget(line)
			path := strings.TrimPrefix(filepath.ToSlash(target.File), "./")
			if err != nil || target.Link != nil || !manifest.Portable(path) || target.Line > attribution.MaxTextBytes {
				return errors.New("use --line FILE:LINE with a repository-relative path and a positive line number")
			}
			start.path, start.line = path, target.Line
		}
		root, err := rootFromFlag(*repoPath)
		if err != nil {
			return err
		}
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			return fmt.Errorf("listening for the dashboard: %w", err)
		}
		defer ln.Close()
		token, err := newDashboardToken()
		if err != nil {
			return err
		}
		actual := ln.Addr().(*net.TCPAddr).Port
		handler, closeHistory, err := start.open(c.Context(), root, actual, token)
		if err != nil {
			return err
		}
		defer closeHistory()
		server := &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       10 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       60 * time.Second,
			MaxHeaderBytes:    64 << 10,
		}
		// The token authorizes this launch only. Opening the URL sets it as a
		// cookie and redirects, so it does not linger in the address bar.
		fmt.Fprintf(c.OutOrStdout(), "dashboard listening on http://127.0.0.1:%d/?token=%s (Ctrl-C to stop)\n", actual, url.QueryEscape(token))
		sigCtx, stop := signal.NotifyContext(c.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		shutdownDone := make(chan struct{})
		go func() {
			defer close(shutdownDone)
			<-sigCtx.Done()
			shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = server.Shutdown(shutCtx)
		}()
		serveErr := server.Serve(ln)
		stop()
		<-shutdownDone
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return fmt.Errorf("serving the dashboard: %w", serveErr)
		}
		return nil
	}}
	cmd.Flags().IntVar(&port, "port", 8787, "port to listen on")
	cmd.Flags().StringVar(&line, "line", "", "open the line inspector at repository-relative FILE:LINE")
	cmd.Flags().BoolVar(&review, "review", false, "show committed lines and locally available Trace notes only")
	return cmd
}

type dashboardStart struct {
	review bool
	path   string
	line   int
}

func newDashboardToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("creating dashboard token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (start dashboardStart) localHandler(e *engine.Engine, port int, token string) http.Handler {
	db, redactor := e.DB.DB, e.Redactor
	api := http.NewServeMux()
	dashboardLineRoutes(api, e, token)
	api.HandleFunc("/api/brief", func(w http.ResponseWriter, r *http.Request) {
		in := brief.Selection{}
		if q := r.URL.Query(); q.Has("step") {
			step, err := strconv.ParseInt(q.Get("step"), 10, 64)
			if err != nil || step < 1 || len(q["step"]) != 1 {
				http.Error(w, "invalid step", http.StatusBadRequest)
				return
			}
			in.Step = &step
		}
		report, err := brief.Inspect(r.Context(), e, in)
		if errors.Is(err, brief.ErrSelection) {
			http.Error(w, "no saved agent turn at this step", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, "could not read the brief", http.StatusInternalServerError)
			return
		}
		writeDashboardJSON(w, struct {
			Brief brief.Report `json:"brief"`
			Text  string       `json:"text"`
		}{report, report.Text()})
	})
	api.HandleFunc("/api/stats", func(w http.ResponseWriter, r *http.Request) {
		counts := map[string]int64{}
		for _, table := range []string{"sessions", "turns", "keyframes", "ops"} {
			var n int64
			if err := db.QueryRowContext(r.Context(), "SELECT COUNT(*) FROM "+table).Scan(&n); err != nil {
				dashboardError(w, fmt.Errorf("counting %s: %w", table, err))
				return
			}
			counts[table] = n
		}
		writeDashboardJSON(w, counts)
	})
	api.HandleFunc("/api/comments", func(w http.ResponseWriter, r *http.Request) {
		exclude, err := manifest.PathExclusions(e.Root)
		if err != nil {
			http.Error(w, "could not read project exclusions", http.StatusInternalServerError)
			return
		}
		type comment struct {
			ID   string `json:"id"`
			File string `json:"file"`
			Line int    `json:"line"`
			Body string `json:"body"`
			At   int64  `json:"at"`
		}
		out, err := dashboardRows(r, db, "SELECT id,file,line,body,at FROM comments ORDER BY at DESC LIMIT 100", nil, func(rows *sql.Rows) (comment, error) {
			var c comment
			if err := rows.Scan(&c.ID, &c.File, &c.Line, &c.Body, &c.At); err != nil {
				return c, err
			}
			c.Body = redactor.Text(c.Body)
			return c, nil
		})
		if err != nil {
			dashboardError(w, fmt.Errorf("listing comments: %w", err))
			return
		}
		filtered := make([]comment, 0, len(out))
		for _, c := range out {
			if c.File != "" && (!manifest.Portable(c.File) || exclude(c.File)) {
				continue
			}
			c.File = redactor.Text(c.File)
			filtered = append(filtered, c)
		}
		writeDashboardJSON(w, filtered)
	})
	api.HandleFunc("/api/timeline", func(w http.ResponseWriter, r *http.Request) {
		exclude, err := manifest.PathExclusions(e.Root)
		if err != nil {
			http.Error(w, "could not read project exclusions", http.StatusInternalServerError)
			return
		}
		type op struct {
			At     int64  `json:"at"`
			Path   string `json:"path"`
			Kind   string `json:"kind"`
			Source string `json:"source"`
		}
		out, err := dashboardRows(r, db, "SELECT at,path,kind,source FROM ops ORDER BY at ASC,id ASC LIMIT 200", nil, func(rows *sql.Rows) (op, error) {
			var o op
			return o, rows.Scan(&o.At, &o.Path, &o.Kind, &o.Source)
		})
		if err != nil {
			dashboardError(w, fmt.Errorf("listing operations: %w", err))
			return
		}
		filtered := make([]op, 0, len(out))
		for _, o := range out {
			if o.Path != "" && (!manifest.Portable(o.Path) || exclude(o.Path)) {
				continue
			}
			o.Path = redactor.Text(o.Path)
			filtered = append(filtered, o)
		}
		writeDashboardJSON(w, filtered)
	})
	api.HandleFunc("/api/log", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit <= 0 || limit > 100 {
			limit = 20
		}
		// The original log includes safety and baseline snapshots. The
		// handoff picker only needs a short intent for steps with a turn.
		turns := q.Get("turns") == "1"
		where := " WHERE 1"
		var args []any
		if q.Has("before") {
			before, err := strconv.ParseInt(q.Get("before"), 10, 64)
			if err != nil || before <= 0 || len(q["before"]) != 1 {
				http.Error(w, "invalid cursor", http.StatusBadRequest)
				return
			}
			where += " AND k.seq<?"
			args = append(args, before)
		}
		if turns {
			where += " AND t.id IS NOT NULL"
		}
		type step struct {
			Step        int64  `json:"step"`
			Agent       string `json:"agent"`
			Prompt      string `json:"prompt"`
			At          int64  `json:"at"`
			Interrupted bool   `json:"interrupted"`
		}
		out, err := dashboardRows(r, db, `SELECT k.seq,COALESCE(s.agent,''),COALESCE(t.prompt,''),k.created_at,COALESCE(k.tag,'')='interrupted'
			FROM keyframes k LEFT JOIN turns t ON t.id=k.turn_id LEFT JOIN sessions s ON s.id=t.session_id`+
			where+" ORDER BY k.seq DESC LIMIT ?", append(args, limit), func(rows *sql.Rows) (step, error) {
			var st step
			if err := rows.Scan(&st.Step, &st.Agent, &st.Prompt, &st.At, &st.Interrupted); err != nil {
				return st, err
			}
			st.Prompt = redactor.Text(st.Prompt)
			st.Agent = textutil.Printable(redactor.Text(st.Agent))
			if turns {
				st.Agent = textutil.Truncate(st.Agent, 60)
				st.Prompt = textutil.Intent(textutil.Printable(st.Prompt))
			}
			return st, nil
		})
		if err != nil {
			dashboardError(w, fmt.Errorf("listing steps: %w", err))
			return
		}
		writeDashboardJSON(w, out)
	})
	api.HandleFunc("/api/waterfall", func(w http.ResponseWriter, r *http.Request) {
		sessionID := r.URL.Query().Get("session")
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 || limit > 100 {
			limit = 20
		}
		trees, err := traceotel.BuildSessionTrees(r.Context(), db, sessionID, limit)
		if err != nil {
			dashboardError(w, fmt.Errorf("building session waterfall: %w", err))
			return
		}
		writeDashboardJSON(w, trees)
	})
	return start.protectDashboard(api, port, token)
}

// protectDashboard serves the dashboard on 127.0.0.1:port. Every request
// must name this server in its Host header, which defeats DNS rebinding: a
// page on attacker.example that rebinds its name to 127.0.0.1 still sends
// Host: attacker.example. History is only served to a browser holding this
// launch's token cookie, so other local pages and processes cannot read it.
func (start dashboardStart) protectDashboard(api http.Handler, port int, token string) http.Handler {
	attributes := ""
	if start.review {
		attributes += " data-notes"
	}
	if start.line > 0 {
		attributes += fmt.Sprintf(` data-line="%d"`, start.line)
	}
	page := strings.Replace(dashboardHTML, "<body>", "<body"+attributes+">", 1)
	cookieName := "trace_dashboard_" + strconv.Itoa(port)
	allowedHosts := map[string]bool{}
	for _, host := range []string{"127.0.0.1", "localhost", "[::1]"} {
		allowedHosts[host+":"+strconv.Itoa(port)] = true
	}
	authorized := func(r *http.Request) bool {
		cookie, err := r.Cookie(cookieName)
		return err == nil && subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(token)) == 1
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cache-Control", "no-store")
		if !allowedHosts[strings.ToLower(r.Host)] {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/manifest.json":
			// Browsers fetch manifests without cookies; it holds no history.
			h.Set("Content-Type", "application/manifest+json")
			fmt.Fprint(w, dashboardManifest)
			return
		case "/sw.js":
			// Earlier versions registered a service worker on this shared
			// localhost port. Serve one that removes itself.
			h.Set("Content-Type", "application/javascript")
			fmt.Fprint(w, dashboardSW)
			return
		case "/":
			if supplied := r.URL.Query().Get("token"); supplied != "" {
				if subtle.ConstantTimeCompare([]byte(supplied), []byte(token)) != 1 {
					http.Error(w, "invalid dashboard token; open the URL printed by trace dashboard", http.StatusForbidden)
					return
				}
				// Lax, not Strict: a Strict cookie is withheld when the URL is
				// opened from a link on another site, and the redirect below
				// would then fail. Lax is as safe here: other sites' subresource
				// and fetch requests still carry no cookie, every route is
				// GET-only and read-only, and the Host check stops rebinding.
				// The dashboard is plain HTTP on loopback only (127.0.0.1,
				// localhost, [::1]): http clients would not send a Secure
				// cookie back, and there is no network path to leak on.
				http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			}
			if !authorized(r) {
				http.Error(w, "open the URL printed by trace dashboard", http.StatusForbidden)
				return
			}
			h.Set("Content-Type", "text/html; charset=utf-8")
			h.Set("Content-Security-Policy", "default-src 'none'; script-src 'sha256-"+dashboardScriptHash+"'; style-src 'unsafe-inline'; connect-src 'self'; manifest-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
			fmt.Fprint(w, page)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		if !authorized(r) {
			http.Error(w, "dashboard token required", http.StatusForbidden)
			return
		}
		// Keep the launch path out of the URL, the HTML and browser history.
		// The initial lookup has the same access checks as a manual selection.
		if start.line > 0 && r.URL.Path == "/api/lines" && r.URL.RawQuery == "start=1" {
			r = r.Clone(r.Context())
			r.URL.RawQuery = url.Values{"path": {start.path}, "line": {strconv.Itoa(start.line)}}.Encode()
		}
		api.ServeHTTP(w, r)
	})
}

// dashboardRows collects every row of a query, reporting scan and iteration
// errors instead of serving a silently truncated list. An empty result
// encodes as [] rather than null.
func dashboardRows[T any](r *http.Request, db *sql.DB, query string, args []any, scan func(*sql.Rows) (T, error)) ([]T, error) {
	rows, err := db.QueryContext(r.Context(), query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func dashboardError(w http.ResponseWriter, err error) {
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

func writeDashboardJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

// Keep the entire local view offline and in the single CLI binary. Only
// static assets are embedded in the HTML. Recorded text arrives as JSON.
//
//go:embed dashboard/index.html
var dashboardPage string

//go:embed dashboard/style.css
var dashboardStyle string

//go:embed dashboard/app.js
var dashboardApp string

//go:embed dashboard/lines.js
var dashboardLines string

var dashboardScript = dashboardApp + "\n" + dashboardLines

var dashboardScriptHash = func() string {
	sum := sha256.Sum256([]byte(dashboardScript))
	return base64.StdEncoding.EncodeToString(sum[:])
}()

var dashboardHTML = strings.NewReplacer("/* trace-style */", dashboardStyle, "/* trace-script */", dashboardScript).Replace(dashboardPage)

const dashboardManifest = `{"name":"Trace dashboard","short_name":"Trace","start_url":"/","display":"standalone","background_color":"#faf9f5","theme_color":"#171713"}`

const dashboardSW = `self.addEventListener('install',()=>self.skipWaiting());self.addEventListener('activate',e=>e.waitUntil(self.registration.unregister()));`
