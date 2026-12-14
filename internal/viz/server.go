package viz

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

//go:embed web/*
var webAssets embed.FS

// appkitBin resolves the appkit CLI executable: prefers "appkit" in PATH,
// falling back to the current executable when invoked via `go run ./cmd/appkit viz`.
func appkitBin() string {
	if p, err := exec.LookPath("appkit"); err == nil && p != "" {
		return p
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		base := filepath.Base(exe)
		if !strings.HasSuffix(base, ".test") {
			return exe
		}
	}
	return "appkit"
}

type appServer struct {
	root string

	mu   sync.RWMutex
	snap *WorkspaceSnapshot
}

func newAppServer(root string) (*appServer, error) {
	s := &appServer{root: root}
	if err := s.rescan(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *appServer) rescan() error {
	snap, err := ScanWorkspace(s.root)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.snap = snap
	s.mu.Unlock()
	return nil
}

func (s *appServer) snapshot() *WorkspaceSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap
}

// Serve scans root and serves the embedded AppKit Studio web UI on addr.
func Serve(root, addr string) error {
	srv, err := newAppServer(root)
	if err != nil {
		return fmt.Errorf("initial workspace scan failed: %w", err)
	}
	handler, err := newMux(srv)
	if err != nil {
		return err
	}
	snap := srv.snapshot()
	log.Printf("appkit viz listening on http://%s (root=%s, repos=%d, contracts=%d, routes=%d, tables=%d)",
		addr, snap.RootPath, len(snap.Repos), len(snap.Contracts), snap.Summary.RouteCount, snap.Summary.TableCount)
	return http.ListenAndServe(addr, handler)
}

// requireSameOriginPOST protects local side-effecting POST endpoints against cross-site
// requests (CSRF / DNS-rebinding / simple text/plain POST from arbitrary websites).
func requireSameOriginPOST(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(r.Host) {
			writeJSONError(w, http.StatusForbidden, "non-loopback Host header rejected")
			return
		}
		if strings.TrimSpace(r.Header.Get("X-AppKit-Studio")) != "1" {
			writeJSONError(w, http.StatusForbidden, "missing required X-AppKit-Studio header")
			return
		}
		if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" && sfs != "same-origin" && sfs != "none" {
			writeJSONError(w, http.StatusForbidden, "cross-site request rejected")
			return
		}
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !strings.EqualFold(u.Host, r.Host) {
				writeJSONError(w, http.StatusForbidden, "cross-origin request rejected")
				return
			}
		}
		ct := strings.TrimSpace(r.Header.Get("Content-Type"))
		mediaType, _, err := mime.ParseMediaType(ct)
		if err != nil || mediaType != "application/json" {
			writeJSONError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
			return
		}
		next(w, r)
	}
}

func isLoopbackHost(hostport string) bool {
	host := strings.TrimSpace(hostport)
	if host == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	lower := strings.ToLower(strings.TrimSuffix(host, "."))
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func newMux(srv *appServer) (http.Handler, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/workspace", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("refresh") == "1" {
			if err := srv.rescan(); err != nil {
				writeJSONError(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
		writeJSON(w, http.StatusOK, srv.snapshot())
	})

	mux.HandleFunc("POST /api/checks", requireSameOriginPOST(func(w http.ResponseWriter, r *http.Request) {
		repoFilter := strings.TrimSpace(r.URL.Query().Get("repo"))
		report := RunWorkspaceChecks(r.Context(), srv.snapshot().Repos, repoFilter)
		writeJSON(w, http.StatusOK, report)
	}))

	mux.HandleFunc("GET /api/doctor", func(w http.ResponseWriter, r *http.Request) {
		res := RunDoctor(r.Context(), srv.root)
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("POST /api/plan/sync", requireSameOriginPOST(func(w http.ResponseWriter, r *http.Request) {
		repoName := strings.TrimSpace(r.URL.Query().Get("repo"))
		if repoName == "" {
			writeJSONError(w, http.StatusBadRequest, "missing repo query parameter")
			return
		}
		var target *RepoInfo
		for _, repo := range srv.snapshot().Repos {
			if repo.Name == repoName {
				cp := repo
				target = &cp
				break
			}
		}
		if target == nil {
			writeJSONError(w, http.StatusNotFound, "repo not found: "+repoName)
			return
		}
		preview := RunPlanSyncPreview(r.Context(), *target)
		writeJSON(w, http.StatusOK, preview)
	}))

	mux.HandleFunc("POST /api/plan/apply", requireSameOriginPOST(func(w http.ResponseWriter, r *http.Request) {
		var req PlanApplyRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		var target *RepoInfo
		for _, repo := range srv.snapshot().Repos {
			if repo.Name == req.Repo {
				cp := repo
				target = &cp
				break
			}
		}
		if target == nil {
			writeJSONError(w, http.StatusNotFound, "repo not found: "+req.Repo)
			return
		}
		res := RunPlanApply(r.Context(), *target, req)
		writeJSON(w, http.StatusOK, res)
	}))

	mux.HandleFunc("POST /api/plan/new", requireSameOriginPOST(func(w http.ResponseWriter, r *http.Request) {
		var req PlanNewRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		res := RunPlanNewPreview(r.Context(), req)
		writeJSON(w, http.StatusOK, res)
	}))

	mux.HandleFunc("GET /api/contract/refs", func(w http.ResponseWriter, r *http.Request) {
		relPath := strings.TrimSpace(r.URL.Query().Get("relPath"))
		if relPath == "" {
			writeJSONError(w, http.StatusBadRequest, "missing relPath query parameter")
			return
		}
		writeJSON(w, http.StatusOK, ListContractGitRefs(srv.root, relPath))
	})

	mux.HandleFunc("POST /api/contract/check", requireSameOriginPOST(func(w http.ResponseWriter, r *http.Request) {
		var req ContractCheckRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		res := RunContractCompatCheck(r.Context(), srv.root, req)
		writeJSON(w, http.StatusOK, res)
	}))

	mux.HandleFunc("POST /api/runtime/probe", requireSameOriginPOST(func(w http.ResponseWriter, r *http.Request) {
		var req RuntimeProbeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		res := RunRuntimeProbe(r.Context(), req)
		writeJSON(w, http.StatusOK, res)
	}))

	mux.HandleFunc("POST /api/outbox/list", requireSameOriginPOST(func(w http.ResponseWriter, r *http.Request) {
		var req OutboxListRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		res := RunOutboxList(r.Context(), req)
		writeJSON(w, http.StatusOK, res)
	}))

	mux.HandleFunc("POST /api/outbox/replay", requireSameOriginPOST(func(w http.ResponseWriter, r *http.Request) {
		var req OutboxReplayRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		res := RunOutboxReplay(r.Context(), req)
		writeJSON(w, http.StatusOK, res)
	}))

	sub, err := fs.Sub(webAssets, "web")
	if err != nil {
		return nil, fmt.Errorf("embed web fs: %w", err)
	}
	fileSrv := http.FileServer(http.FS(sub))
	mux.Handle("/", fileSrv)
	return mux, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
