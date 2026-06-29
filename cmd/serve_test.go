package cmd

import (
	"path/filepath"
	"testing"
)

func TestTutorialsSource(t *testing.T) {
	// An explicit override is used verbatim (no directory creation).
	if got, err := tutorialsSource("/explicit/dir"); err != nil || got != "/explicit/dir" {
		t.Fatalf("tutorialsSource(override) = %q, %v; want /explicit/dir, nil", got, err)
	}

	// No override falls back to ~/.lathe/tutorials.
	home := t.TempDir()
	t.Setenv("HOME", home)
	got, err := tutorialsSource("")
	if err != nil {
		t.Fatalf("tutorialsSource(\"\") error: %v", err)
	}
	if want := filepath.Join(home, ".lathe", "tutorials"); got != want {
		t.Errorf("tutorialsSource(\"\") = %q, want %q", got, want)
	}
}

func TestListenAddr(t *testing.T) {
	cases := map[string]struct {
		host string
		port int
		want string
	}{
		"loopback": {"127.0.0.1", 4242, "127.0.0.1:4242"},
		"wildcard": {"0.0.0.0", 8080, "0.0.0.0:8080"},
		"ipv6 any": {"::", 4242, "[::]:4242"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := listenAddr(tc.host, tc.port); got != tc.want {
				t.Fatalf("listenAddr(%q, %d) = %q, want %q", tc.host, tc.port, got, tc.want)
			}
		})
	}
}

func TestBrowseURL(t *testing.T) {
	cases := map[string]struct {
		host string
		port int
		want string
	}{
		"loopback shows localhost": {"127.0.0.1", 4242, "http://localhost:4242"},
		"wildcard shows localhost": {"0.0.0.0", 4242, "http://localhost:4242"},
		"ipv6 any shows localhost": {"::", 9000, "http://localhost:9000"},
		"empty shows localhost":    {"", 4242, "http://localhost:4242"},
		"external ip kept":         {"192.168.1.10", 4242, "http://192.168.1.10:4242"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := browseURL(tc.host, tc.port); got != tc.want {
				t.Fatalf("browseURL(%q, %d) = %q, want %q", tc.host, tc.port, got, tc.want)
			}
		})
	}
}

func TestIsLoopbackBind(t *testing.T) {
	for _, h := range []string{"127.0.0.1", "localhost", "::1", "[::1]"} {
		if !isLoopbackBind(h) {
			t.Errorf("isLoopbackBind(%q) = false, want true", h)
		}
	}
	for _, h := range []string{"0.0.0.0", "::", "192.168.1.10", ""} {
		if isLoopbackBind(h) {
			t.Errorf("isLoopbackBind(%q) = true, want false", h)
		}
	}
}

func TestEnvDefaultHost(t *testing.T) {
	t.Setenv("LATHE_HOST", "")
	if got := envDefaultHost(); got != defaultServeHost {
		t.Fatalf("envDefaultHost() with empty env = %q, want %q", got, defaultServeHost)
	}
	t.Setenv("LATHE_HOST", "  0.0.0.0  ")
	if got := envDefaultHost(); got != "0.0.0.0" {
		t.Fatalf("envDefaultHost() = %q, want 0.0.0.0", got)
	}
}

func TestEnvBoolDefault(t *testing.T) {
	t.Setenv("LATHE_PROGRESS", "")
	if got := envBoolDefault("LATHE_PROGRESS", true); !got {
		t.Error("empty env should return the fallback (true)")
	}
	if got := envBoolDefault("LATHE_PROGRESS", false); got {
		t.Error("empty env should return the fallback (false)")
	}
	for _, falsey := range []string{"false", "0", "f", "FALSE"} {
		t.Setenv("LATHE_PROGRESS", falsey)
		if envBoolDefault("LATHE_PROGRESS", true) {
			t.Errorf("env %q should parse to false", falsey)
		}
	}
	for _, truthy := range []string{"true", "1", "t", "TRUE"} {
		t.Setenv("LATHE_PROGRESS", truthy)
		if !envBoolDefault("LATHE_PROGRESS", false) {
			t.Errorf("env %q should parse to true", truthy)
		}
	}
	t.Setenv("LATHE_PROGRESS", "garbage")
	if !envBoolDefault("LATHE_PROGRESS", true) {
		t.Error("unparseable env should return the fallback")
	}
}

func TestEnvDefaultPort(t *testing.T) {
	t.Setenv("LATHE_PORT", "")
	if got := envDefaultPort(); got != defaultServePort {
		t.Fatalf("envDefaultPort() empty = %d, want %d", got, defaultServePort)
	}
	t.Setenv("LATHE_PORT", "8080")
	if got := envDefaultPort(); got != 8080 {
		t.Fatalf("envDefaultPort() = %d, want 8080", got)
	}
	for _, bad := range []string{"notaport", "0", "99999", "-1"} {
		t.Setenv("LATHE_PORT", bad)
		if got := envDefaultPort(); got != defaultServePort {
			t.Fatalf("envDefaultPort() with %q = %d, want fallback %d", bad, got, defaultServePort)
		}
	}
}
