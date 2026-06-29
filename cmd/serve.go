package cmd

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"

	"github.com/devenjarvis/lathe/internal/config"
	"github.com/devenjarvis/lathe/internal/serve"
	"github.com/spf13/cobra"
)

const (
	defaultServePort = 4242
	defaultServeHost = "127.0.0.1"
)

var (
	servePort         int
	serveHost         string
	serveOpen         bool
	serveProgress     bool
	serveProgressDir  string
	serveUserHeader   string
	serveTutorialsDir string
)

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Start the tutorial web server and open the browser",
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := tutorialsSource(serveTutorialsDir)
		if err != nil {
			return err
		}
		// An explicit tutorials dir (e.g. a git-synced mount in a container) may
		// not exist yet at startup if a sidecar is still populating it — warn
		// rather than fail, so the Pod can come up and serve once it appears.
		if serveTutorialsDir != "" {
			if info, statErr := os.Stat(dir); statErr != nil || !info.IsDir() {
				_, _ = fmt.Fprintf(os.Stderr,
					"warning: tutorials dir %q does not exist yet; it will be served once it appears "+
						"(e.g. a git-sync sidecar populating it)\n", dir)
			}
		}
		// A dedicated progress directory (typically a separate writable volume in
		// a container, while the tutorials mount stays read-only) is created up
		// front so its writability probe in NewServer reflects the real mount.
		if serveProgressDir != "" {
			if err := os.MkdirAll(serveProgressDir, 0755); err != nil {
				return fmt.Errorf("could not create progress dir %q: %w", serveProgressDir, err)
			}
		}
		srv := serve.NewServer(dir,
			serve.WithProgress(serveProgress),
			serve.WithProgressDir(serveProgressDir),
			serve.WithUserHeader(serveUserHeader),
		)
		// An explicitly-requested progress dir that probes non-writable (a common
		// Kubernetes PVC / host bind-mount owned by another uid) silently disables
		// progress saving — surface it loudly so it's diagnosable.
		if serveProgressDir != "" && !srv.ProgressWritable() {
			_, _ = fmt.Fprintf(os.Stderr,
				"warning: progress dir %q is not writable by uid %d; reading progress will not persist "+
					"(make the volume owned by, or group-writable to, the container user — e.g. Kubernetes fsGroup)\n",
				serveProgressDir, os.Getuid())
		}
		url := browseURL(serveHost, servePort)
		fmt.Printf("Serving tutorials at %s\n", url)
		if serveOpen {
			openBrowser(url)
		}
		// The server is unauthenticated and exposes a destructive delete endpoint,
		// so it binds to loopback by default. Binding anywhere else (e.g. 0.0.0.0
		// inside a container) is an explicit opt-in via --host / $LATHE_HOST; warn
		// loudly and remind the operator to keep the tutorials mount read-only.
		if !isLoopbackBind(serveHost) {
			_, _ = fmt.Fprintf(os.Stderr,
				"warning: binding to %s exposes this unauthenticated server beyond this machine; "+
					"only do this on a trusted or isolated network, and mount the tutorials directory read-only.\n",
				serveHost)
		}
		return http.ListenAndServe(listenAddr(serveHost, servePort), srv.Handler())
	},
}

// tutorialsSource resolves where `serve` reads tutorials: the explicit override
// (e.g. a git-synced mount, decoupling the server from the ~/.lathe layout) when
// set, otherwise the default ~/.lathe/tutorials. Only the override path skips
// the directory creation config.TutorialsDir() does, since an external mount is
// managed (and may be read-only).
func tutorialsSource(override string) (string, error) {
	if override != "" {
		return override, nil
	}
	return config.TutorialsDir()
}

// listenAddr is the host:port the server binds to. net.JoinHostPort brackets an
// IPv6 host correctly (e.g. "::" -> "[::]:4242").
func listenAddr(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// browseURL is a URL a browser on this machine can open. A wildcard bind address
// (0.0.0.0 / :: / empty) isn't directly browsable, but the same machine reaches
// it via localhost; loopback addresses are shown as localhost for a friendly,
// clickable link.
func browseURL(host string, port int) string {
	switch host {
	case "", "0.0.0.0", "::", "[::]", "127.0.0.1", "::1", "[::1]":
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port))
}

// isLoopbackBind reports whether host keeps the server reachable from this
// machine only.
func isLoopbackBind(host string) bool {
	switch host {
	case "127.0.0.1", "localhost", "::1", "[::1]":
		return true
	}
	return false
}

// envOr returns the trimmed value of environment variable key, or fallback when
// it is unset or blank. Using an env var as a flag's default keeps precedence
// natural — an explicit flag overrides the env, which overrides the built-in
// default.
func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// envDefaultHost resolves the default --host value: $LATHE_HOST when set,
// otherwise loopback.
func envDefaultHost() string {
	return envOr("LATHE_HOST", defaultServeHost)
}

// envBoolDefault parses a boolean environment variable (strconv.ParseBool
// semantics: 1/t/true/0/f/false), falling back to the given default when unset
// or unparseable.
func envBoolDefault(key string, fallback bool) bool {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}

// envDefaultPort resolves the default --port value from $LATHE_PORT, falling
// back to defaultServePort when unset or invalid.
func envDefaultPort() int {
	if v := strings.TrimSpace(os.Getenv("LATHE_PORT")); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p > 0 && p <= 65535 {
			return p
		}
	}
	return defaultServePort
}

func openBrowser(url string) {
	var bin string
	switch runtime.GOOS {
	case "darwin":
		bin = "open"
	case "linux":
		bin = "xdg-open"
	default:
		return
	}
	if err := exec.Command(bin, url).Start(); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "warning: could not open browser: %v\n", err)
	}
}

func init() {
	serveCmd.Flags().IntVar(&servePort, "port", envDefaultPort(), "port to listen on (overrides $LATHE_PORT)")
	serveCmd.Flags().StringVar(&serveHost, "host", envDefaultHost(), "address to bind; use 0.0.0.0 to serve externally (overrides $LATHE_HOST)")
	serveCmd.Flags().BoolVar(&serveOpen, "open", true, "open the tutorial list in a browser on start")
	serveCmd.Flags().BoolVar(&serveProgress, "progress", envBoolDefault("LATHE_PROGRESS", true),
		"save reading progress; set --progress=false (or $LATHE_PROGRESS=false) to disable it entirely (overrides $LATHE_PROGRESS)")
	serveCmd.Flags().StringVar(&serveTutorialsDir, "tutorials-dir", envOr("LATHE_TUTORIALS_DIR", ""),
		"serve tutorials from this directory instead of ~/.lathe/tutorials (overrides $LATHE_TUTORIALS_DIR)")
	serveCmd.Flags().StringVar(&serveProgressDir, "progress-dir", envOr("LATHE_PROGRESS_DIR", ""),
		"store reading progress under this directory instead of in-place, partitioned per user (overrides $LATHE_PROGRESS_DIR)")
	serveCmd.Flags().StringVar(&serveUserHeader, "user-header", envOr("LATHE_USER_HEADER", serve.DefaultUserHeader),
		"request header carrying the authenticated username for per-user progress (overrides $LATHE_USER_HEADER)")
	rootCmd.AddCommand(serveCmd)
}
