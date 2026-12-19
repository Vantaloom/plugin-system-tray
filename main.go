// Binary `plugin-system-tray` (`official.system-tray`) keeps a native OS status-bar / system-tray
// icon resident (`wakeOnBoot: true` + active Kernel lease) across Windows, macOS, and Linux with zero CGO.
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"vantaloom.dev/sdk/go/plugin"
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
	rootDir   string
	dataDir   string
	kernelURL string
	status    *trayStatus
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

func (c *trayController) handleAction(action string) {
	switch action {
	case "open":
		if shellBin := c.findDesktopShellBinary(); shellBin != "" {
			cmd := exec.Command(shellBin, "--open-window", "--root", c.rootDir)
			cmd.Dir = c.rootDir
			cmd.Env = filterOutInternalEnv(os.Environ())
			_ = cmd.Start()
			return
		}
		openURLOrPath(c.kernelURL)
	case "folder":
		openURLOrPath(c.rootDir)
	case "restart":
		c.invokeKernelCLI("restart")
	case "quit":
		c.invokeKernelCLI("stop")
	}
}

func (c *trayController) invokeKernelCLI(sub string) {
	binName := "vantaloom"
	if runtime.GOOS == "windows" {
		binName = "vantaloom.exe"
	}
	exe := filepath.Join(c.rootDir, binName)
	if _, err := os.Stat(exe); err != nil {
		return
	}
	cmd := exec.Command(exe, sub)
	cmd.Dir = c.rootDir
	cmd.Env = filterOutInternalEnv(os.Environ())
	_ = cmd.Start()
}

func filterOutInternalEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.HasPrefix(kv, "VTL_INTERNAL_TOKEN=") || strings.HasPrefix(kv, "VTL_PLUGIN_ID=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func openURLOrPath(target string) {
	if strings.TrimSpace(target) == "" {
		return
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
			cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
		} else {
			cmd = exec.Command("explorer.exe", target)
		}
	case "darwin":
		cmd = exec.Command("open", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	_ = cmd.Start()
}

func main() {
	maybeRunPlatformHelper()

	plugin.Run("official.system-tray", func(env plugin.RuntimeEnv, scope *plugin.Scope, mux *http.ServeMux) error {
		releaseLease := env.AcquireLeaseContext(scope.Context(), "resident-system-tray")
		scope.OnDispose(releaseLease)

		ctrl := &trayController{
			rootDir:   resolvePortableRoot(env.DataDir),
			dataDir:   env.DataDir,
			kernelURL: strings.TrimRight(env.KernelURL, "/"),
			status:    &trayStatus{},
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
			ctrl.handleAction(strings.TrimSpace(req.Action))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		})

		return nil
	})
}
