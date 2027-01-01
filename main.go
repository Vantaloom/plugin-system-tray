// Binary `plugin-system-tray` (`official.system-tray`) keeps a native OS status-bar / system-tray
// icon resident (`wakeOnBoot: true`, kept awake) across Windows, macOS, and Linux with zero CGO.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"vantaloom.dev/sdk/go/plugin"
	"vantaloom.dev/sdk/go/proc"
)

type trayStatus struct {
	mu         sync.RWMutex
	Backend    string `json:"backend"`
	Registered bool   `json:"registered"`
	BusName    string `json:"busName,omitempty"`
	Detail     string `json:"detail,omitempty"`
}

func (s *trayStatus) set(backend string, registered bool, busName, detail string) {
	s.mu.Lock()
	s.Backend = backend
	s.Registered = registered
	s.BusName = busName
	s.Detail = detail
	s.mu.Unlock()
}

func (s *trayStatus) snapshot() (string, bool, string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Backend, s.Registered, s.BusName, s.Detail
}

type trayController struct {
	rootDir     string
	dataDir     string
	kernelURL   string
	status      *trayStatus
	reportError func(string, error)
}

func resolvePortableRoot(dataDir string) string {
	binName := "vantaloom"
	if runtime.GOOS == "windows" {
		binName = "vantaloom.exe"
	}
	cur := filepath.Clean(dataDir)
	for i := 0; i < 8; i++ {
		if _, err := os.Stat(filepath.Join(cur, binName)); err == nil {
			return cur
		}
		if _, err := os.Stat(filepath.Join(cur, "kernel", "node-identity.json")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return filepath.Clean(dataDir)
}

func (c *trayController) findDesktopShellBinary() string {
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	platDir := runtime.GOOS + "-" + runtime.GOARCH

	// 1. Check active version recorded in `<Root>/kernel/active-plugin-versions.json`.
	if raw, err := os.ReadFile(filepath.Join(c.rootDir, "kernel", "active-plugin-versions.json")); err == nil {
		var doc struct {
			Active map[string]string `json:"active"`
		}
		if json.Unmarshal(raw, &doc) == nil && doc.Active != nil {
			if ver := strings.TrimSpace(doc.Active["official.desktop-shell"]); ver != "" && !strings.Contains(ver, "..") {
				cand := filepath.Join(c.rootDir, "runtime", "store", "official.desktop-shell", ver, "bin", platDir, "plugin"+ext)
				if st, sErr := os.Stat(cand); sErr == nil && !st.IsDir() {
					return cand
				}
			}
		}
	}

	// 2. Fallback to newest version directory in `<Root>/runtime/store/official.desktop-shell/*/bin/<os-arch>/plugin(.exe)`.
	storeGlob := filepath.Join(c.rootDir, "runtime", "store", "official.desktop-shell", "*", "bin", platDir, "plugin"+ext)
	if matches, err := filepath.Glob(storeGlob); err == nil && len(matches) > 0 {
		return matches[len(matches)-1]
	}
	return ""
}

// Whatever the tray starts outlives it: stopping Vantaloom ends the tray before the command that does it is through.
func (c *trayController) handleAction(action string) error {
	switch action {
	case "open":
		if shell := c.findDesktopShellBinary(); shell != "" {
			return c.start(shell, "--open-window", "--root", c.rootDir)
		}
		return proc.Open(c.kernelURL)
	case "folder":
		return proc.Open(c.rootDir)
	case "restart":
		return c.start(c.kernelBinary(), "restart")
	case "quit":
		return c.start(c.kernelBinary(), "stop")
	}
	return fmt.Errorf("unknown action %q", action)
}

func (c *trayController) kernelBinary() string {
	name := "vantaloom"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(c.rootDir, name)
}

func (c *trayController) start(program string, args ...string) error {
	_, err := proc.StartDetached(proc.Spec{Path: program, Args: args, Dir: c.rootDir, Env: proc.UserEnviron(), ShowWindow: true})
	return err
}

// choose is a click in the menu: there is no page to show the reason on, so it goes to the log.
func (c *trayController) choose(action string) {
	if err := c.handleAction(action); err != nil {
		if c.reportError != nil {
			c.reportError("tray.action", err)
		}
		log.Printf("[system-tray] %s: %v", action, err)
	}
}

func main() {
	maybeRunPlatformHelper()

	plugin.Run("official.system-tray", func(env plugin.RuntimeEnv, scope *plugin.Scope, mux *http.ServeMux) error {
		scope.OnDispose(env.StayAwakeContext(scope.Context(), "system tray icon"))

		ctrl := &trayController{
			rootDir:     resolvePortableRoot(env.DataDir),
			dataDir:     env.DataDir,
			kernelURL:   strings.TrimRight(env.KernelURL, "/"),
			status:      &trayStatus{},
			reportError: env.ReportError,
		}

		ctx, cancel := context.WithCancel(scope.Context())
		stopPlatform := startPlatformTray(ctx, ctrl)
		scope.OnDispose(func() {
			cancel()
			if stopPlatform != nil {
				stopPlatform()
			}
		})

		mux.HandleFunc("GET /official.system-tray/api/status", func(w http.ResponseWriter, _ *http.Request) {
			backend, reg, busName, detail := ctrl.status.snapshot()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":         true,
				"os":         runtime.GOOS,
				"backend":    backend,
				"registered": reg,
				"busName":    busName,
				"detail":     detail,
				"rootDir":    ctrl.rootDir,
				"kernelUrl":  ctrl.kernelURL,
			})
		})

		mux.HandleFunc("POST /official.system-tray/api/action", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Action string `json:"action"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			if err := ctrl.handleAction(strings.TrimSpace(req.Action)); err != nil {
				env.ReportError("tray.action", err)
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		})

		return nil
	})
}
