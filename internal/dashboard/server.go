// Package dashboard provides a local-only, embedded web UI for Stash
// launched via `stash start`. All static assets are compiled directly into
// the Go binary via //go:embed so Stash remains a single portable executable.
package dashboard

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/harshpatel5940/stash/internal/debuglog"
	"github.com/harshpatel5940/stash/internal/keychain"
)

//go:embed web/*
var webFS embed.FS

// Options configures the local dashboard server.
type Options struct {
	Port          int
	StashBin      string
	Version       string
	DebugMode     bool
	InAppMode     bool
	KeychainStore keychain.Store
	SkipLaunchctl bool
}

// Job tracks a live CLI command executed from the dashboard with SSE streaming.
type Job struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Args      []string  `json:"args"`
	StartedAt time.Time `json:"started_at"`
	Finished  bool      `json:"finished"`
	ExitCode  int       `json:"exit_code"`
	Error     string    `json:"error,omitempty"`

	mu          sync.Mutex
	lines       []string
	subscribers map[chan string]struct{}
	finishedAt  time.Time
	done        chan struct{} // closed when the job finishes
}

// Done returns a channel that is closed once the job has finished.
func (j *Job) Done() <-chan struct{} {
	return j.done
}

func (j *Job) appendLine(line string) {
	j.mu.Lock()
	j.lines = append(j.lines, line)
	for ch := range j.subscribers {
		select {
		case ch <- line:
		default:
		}
	}
	j.mu.Unlock()
}

func (j *Job) finish(exitCode int, errMsg string) {
	j.mu.Lock()
	if j.Finished {
		j.mu.Unlock()
		return
	}
	j.Finished = true
	j.ExitCode = exitCode
	j.Error = errMsg
	j.finishedAt = time.Now()
	for ch := range j.subscribers {
		close(ch)
		delete(j.subscribers, ch)
	}
	if j.done != nil {
		close(j.done)
	}
	j.mu.Unlock()
}

func (j *Job) subscribe() ([]string, chan string, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	snapshot := make([]string, len(j.lines))
	copy(snapshot, j.lines)
	if j.Finished {
		return snapshot, nil, true
	}
	ch := make(chan string, 128)
	if j.subscribers == nil {
		j.subscribers = make(map[chan string]struct{})
	}
	j.subscribers[ch] = struct{}{}
	return snapshot, ch, false
}

func (j *Job) unsubscribe(ch chan string) {
	if ch == nil {
		return
	}
	j.mu.Lock()
	if _, ok := j.subscribers[ch]; ok {
		delete(j.subscribers, ch)
		close(ch)
	}
	j.mu.Unlock()
}

// Server hosts the embedded Stash dashboard on 127.0.0.1.
type Server struct {
	opts     Options
	token    string
	mux      *http.ServeMux
	httpSrv  *http.Server
	listener net.Listener
	cache    *stateCache
	bgCancel context.CancelFunc

	jobsMu sync.RWMutex
	jobs   map[string]*Job
}

// NewServer constructs a dashboard server with a fresh random session token.
func NewServer(opts Options) (*Server, error) {
	if opts.StashBin == "" {
		if exe, err := os.Executable(); err == nil {
			opts.StashBin = exe
		}
	}
	if opts.Version == "" {
		opts.Version = "2.0.0"
	}

	tokBytes := make([]byte, 16)
	if _, err := rand.Read(tokBytes); err != nil {
		return nil, fmt.Errorf("failed generating session token: %w", err)
	}

	s := &Server{
		opts:  opts,
		token: hex.EncodeToString(tokBytes),
		mux:   http.NewServeMux(),
		cache: newStateCache(),
		jobs:  make(map[string]*Job),
	}

	s.registerRoutes()
	return s, nil
}

// Token returns the per-session CSRF/API token.
func (s *Server) Token() string {
	return s.token
}

// Start binds to 127.0.0.1 and begins serving requests.
func (s *Server) Start() (string, error) {
	addr := fmt.Sprintf("127.0.0.1:%d", s.opts.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		// Fall back to an ephemeral localhost port if requested port is busy
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", fmt.Errorf("failed to bind localhost listener: %w", err)
		}
	}
	s.listener = ln
	s.httpSrv = &http.Server{
		Handler:           s.mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		if err := s.httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			debuglog.Errorf("dashboard", "server error: %v", err)
		}
	}()

	bgCtx, cancel := context.WithCancel(context.Background())
	s.bgCancel = cancel
	s.startBackgroundWarmer(bgCtx)

	url := fmt.Sprintf("http://%s/?token=%s", ln.Addr().String(), s.token)
	debuglog.Infof("dashboard", "listening on http://%s", ln.Addr().String())
	return url, nil
}

// Shutdown gracefully stops the HTTP server and background cache warmer.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.bgCancel != nil {
		s.bgCancel()
	}
	if s.httpSrv == nil {
		return nil
	}
	return s.httpSrv.Shutdown(ctx)
}

// Handler exposes the underlying http.Handler for unit testing.
func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) registerRoutes() {
	// Embedded static files (index.html, style.css, app.js)
	sub, err := fs.Sub(webFS, "web")
	if err == nil {
		fileServer := http.FileServer(http.FS(sub))
		s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" || r.URL.Path == "/index.html" {
				// Prevent stale browser caching during upgrades
				w.Header().Set("Cache-Control", "no-store")
			}
			fileServer.ServeHTTP(w, r)
		})
	}

	// Authenticated API endpoints
	s.mux.HandleFunc("/api/overview", s.requireAuth(s.handleOverview))
	s.mux.HandleFunc("/api/backups", s.requireAuth(s.handleBackups))
	s.mux.HandleFunc("/api/backups/inspect", s.requireAuth(s.handleBackupInspect))
	s.mux.HandleFunc("/api/restore/interactive", s.requireAuth(s.handleInteractiveRestore))
	s.mux.HandleFunc("/api/bloat", s.requireAuth(s.handleBloat))
	s.mux.HandleFunc("/api/bloat/clean", s.requireAuth(s.handleBloatClean))
	s.mux.HandleFunc("/api/bloat/reveal", s.requireAuth(s.handleBloatReveal))
	s.mux.HandleFunc("/api/bloat/thin-apfs", s.requireAuth(s.handleThinAPFS))
	s.mux.HandleFunc("/api/orphans/vault", s.requireAuth(s.handleVaultOrphans))
	s.mux.HandleFunc("/api/git", s.requireAuth(s.handleGit))
	s.mux.HandleFunc("/api/git/inspect", s.requireAuth(s.handleGitInspect))
	s.mux.HandleFunc("/api/git/action", s.requireAuth(s.handleGitAction))
	s.mux.HandleFunc("/api/autopilot/run", s.requireAuth(s.handleAutopilotRun))
	s.mux.HandleFunc("/api/drift", s.requireAuth(s.handleDrift))
	s.mux.HandleFunc("/api/drives", s.requireAuth(s.handleDrives))
	s.mux.HandleFunc("/api/drives/register", s.requireAuth(s.handleDriveRegister))
	s.mux.HandleFunc("/api/drives/unregister", s.requireAuth(s.handleDriveUnregister))
	s.mux.HandleFunc("/api/drives/daemon", s.requireAuth(s.handleDriveDaemon))
	s.mux.HandleFunc("/api/cloud", s.requireAuth(s.handleCloud))
	s.mux.HandleFunc("/api/cloud/test", s.requireAuth(s.handleCloudTest))
	s.mux.HandleFunc("/api/cloud/sync", s.requireAuth(s.handleCloudSync))
	s.mux.HandleFunc("/api/cloud/machines", s.requireAuth(s.handleCloudMachines))
	s.mux.HandleFunc("/api/cloud/backups", s.requireAuth(s.handleCloudBackups))
	s.mux.HandleFunc("/api/cloud/pull", s.requireAuth(s.handleCloudPull))
	s.mux.HandleFunc("/api/schedule", s.requireAuth(s.handleSchedule))
	s.mux.HandleFunc("/api/system", s.requireAuth(s.handleSystem))
	s.mux.HandleFunc("/api/system/init", s.requireAuth(s.handleSystemInit))
	s.mux.HandleFunc("/api/system/login-item", s.requireAuth(s.handleSystemLoginItem))
	s.mux.HandleFunc("/api/system/install-cli", s.requireAuth(s.handleSystemInstallCLI))
	s.mux.HandleFunc("/api/system/touchid-sudo", s.requireAuth(s.handleTouchIDSudo))
	s.mux.HandleFunc("/api/system/update-check", s.requireAuth(s.handleUpdateCheck))
	s.mux.HandleFunc("/api/config/scope", s.requireAuth(s.handleConfigScope))
	s.mux.HandleFunc("/api/key", s.requireAuth(s.handleKey))
	s.mux.HandleFunc("/api/key/qr", s.requireAuth(s.handleKeyQR))
	s.mux.HandleFunc("/api/key/escrow", s.requireAuth(s.handleKeyEscrow))
	s.mux.HandleFunc("/api/finish", s.requireAuth(s.handleFinish))
	s.mux.HandleFunc("/api/finish/open", s.requireAuth(s.handleFinishOpen))
	s.mux.HandleFunc("/api/logs", s.requireAuth(s.handleLogs))
	s.mux.HandleFunc("/api/logs/view", s.requireAuth(s.handleLogView))
	s.mux.HandleFunc("/api/logs/clean", s.requireAuth(s.handleLogsClean))
	s.mux.HandleFunc("/api/run", s.requireAuth(s.handleRunJob))
	s.mux.HandleFunc("/api/jobs/", s.requireAuth(s.handleJobStream))
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimSpace(r.Header.Get("X-Stash-Token"))
		if got == "" {
			got = strings.TrimSpace(r.URL.Query().Get("token"))
		}
		if len(got) != len(s.token) || subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
			writeJSONError(w, http.StatusUnauthorized, "missing or invalid session token")
			return
		}
		next(w, r)
	}
}

// passphraseEnv is read by `stash restore`/`phoenix`/`verify` when no
// --passphrase flag is given.
const passphraseEnv = "STASH_PASSPHRASE"

func (s *Server) startJob(title string, args []string, extraEnv ...string) (*Job, error) {
	if s.opts.StashBin == "" {
		return nil, fmt.Errorf("stash executable path unavailable")
	}

	idBytes := make([]byte, 6)
	_, _ = rand.Read(idBytes)
	job := &Job{
		ID:          hex.EncodeToString(idBytes),
		Title:       title,
		Args:        args,
		StartedAt:   time.Now(),
		subscribers: make(map[chan string]struct{}),
		done:        make(chan struct{}),
	}

	s.jobsMu.Lock()
	s.pruneJobsLocked(time.Now())
	s.jobs[job.ID] = job
	s.jobsMu.Unlock()

	debuglog.Infof("dashboard", "starting job id=%s title=%q args=%v", job.ID, title, args)

	go func() {
		cmd := exec.Command(s.opts.StashBin, args...)
		cmd.Env = append(os.Environ(), "CLICOLOR=0", "NO_COLOR=1")
		cmd.Env = append(cmd.Env, extraEnv...)

		stdout, err := cmd.StdoutPipe()
		if err != nil {
			job.finish(1, err.Error())
			return
		}
		stderr, err := cmd.StderrPipe()
		if err != nil {
			job.finish(1, err.Error())
			return
		}

		if err := cmd.Start(); err != nil {
			job.finish(1, err.Error())
			return
		}

		var wg sync.WaitGroup
		streamPipe := func(r io.Reader) {
			defer wg.Done()
			sc := bufio.NewScanner(r)
			// Allow long lines (brew/git output) instead of stopping at 64 KiB.
			sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
			for sc.Scan() {
				job.appendLine(debuglog.Redact(sc.Text()))
			}
			// If scanning stopped early, keep draining so the child never
			// blocks on a full pipe and the job can finish.
			_, _ = io.Copy(io.Discard, r)
		}

		wg.Add(2)
		go streamPipe(stdout)
		go streamPipe(stderr)
		wg.Wait()

		if err := cmd.Wait(); err != nil {
			code := 1
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			}
			job.finish(code, err.Error())
			s.warmAfterJob()
			return
		}
		job.finish(0, "")
		s.warmAfterJob()
	}()

	return job, nil
}

const (
	// jobRetention is how long a finished job's log stays streamable.
	jobRetention = time.Hour
	// maxFinishedJobs caps how many finished jobs are kept in memory.
	maxFinishedJobs = 50
)

// pruneJobsLocked drops finished jobs older than jobRetention and, beyond
// maxFinishedJobs, the oldest finished ones. Running jobs are never dropped.
// Caller must hold jobsMu.
func (s *Server) pruneJobsLocked(now time.Time) {
	type finished struct {
		id string
		at time.Time
	}
	var keep []finished
	for id, j := range s.jobs {
		j.mu.Lock()
		done, at := j.Finished, j.finishedAt
		j.mu.Unlock()
		if !done {
			continue
		}
		if now.Sub(at) > jobRetention {
			delete(s.jobs, id)
			continue
		}
		keep = append(keep, finished{id, at})
	}
	if len(keep) <= maxFinishedJobs {
		return
	}
	sort.Slice(keep, func(a, b int) bool { return keep[a].at.After(keep[b].at) })
	for _, f := range keep[maxFinishedJobs:] {
		delete(s.jobs, f.id)
	}
}

func (s *Server) handleJobStream(w http.ResponseWriter, r *http.Request) {
	// Expect /api/jobs/<id>/stream
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/jobs/")
	parts := strings.Split(trimmed, "/")
	if len(parts) < 1 || parts[0] == "" {
		writeJSONError(w, http.StatusNotFound, "missing job id")
		return
	}
	id := parts[0]

	s.jobsMu.RLock()
	job, ok := s.jobs[id]
	s.jobsMu.RUnlock()
	if !ok {
		writeJSONError(w, http.StatusNotFound, "job not found")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	snapshot, ch, finished := job.subscribe()
	defer job.unsubscribe(ch)

	sendEvent := func(event string, payload any) {
		b, _ := json.Marshal(payload)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, string(b))
		flusher.Flush()
	}

	for _, line := range snapshot {
		sendEvent("log", map[string]string{"line": line})
	}
	if finished {
		sendEvent("done", map[string]any{"exit_code": job.ExitCode, "error": job.Error})
		return
	}

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case line, open := <-ch:
			if !open {
				job.mu.Lock()
				code, errMsg := job.ExitCode, job.Error
				job.mu.Unlock()
				sendEvent("done", map[string]any{"exit_code": code, "error": errMsg})
				return
			}
			sendEvent("log", map[string]string{"line": line})
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
