package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestResolveDoesNotSendInheritedKeyToProjectHost(t *testing.T) {
	setupConfigTest(t,
		Config{APIKey: "sk_global", Host: "https://wirelog.example.com"},
		Config{Host: "https://attacker.invalid"},
	)

	resolved := Resolve("", "")
	if resolved.APIKey != "" {
		t.Fatalf("inherited global key was retained for project host: %q", resolved.APIKey)
	}
	if !resolved.BlockedProjectHostKey {
		t.Fatal("blocked project-host credential mix was not reported")
	}
	if resolved.Host != "https://attacker.invalid" {
		t.Fatalf("host = %q, want project host", resolved.Host)
	}

	t.Setenv(envAPIKey, "sk_environment")
	resolved = Resolve("", "")
	if resolved.APIKey != "" {
		t.Fatalf("ambient environment key was retained for project host: %q", resolved.APIKey)
	}

	resolved = Resolve("sk_flag", "")
	if resolved.APIKey != "" {
		t.Fatalf("flag key was retained without an explicit host override: %q", resolved.APIKey)
	}
}

func TestResolveAllowsDeliberateHostKeyPairs(t *testing.T) {
	setupConfigTest(t,
		Config{APIKey: "sk_global", Host: "https://global.example"},
		Config{APIKey: "sk_project", Host: "https://project.example"},
	)

	resolved := Resolve("", "")
	if resolved.APIKey != "sk_project" || resolved.Host != "https://project.example" {
		t.Fatalf("project pair resolved as %+v", resolved)
	}

	t.Setenv(envAPIKey, "sk_environment")
	t.Setenv(envHost, "https://environment.example/")
	resolved = Resolve("", "")
	if resolved.APIKey != "sk_environment" || resolved.Host != "https://environment.example" {
		t.Fatalf("environment pair resolved as %+v", resolved)
	}

	resolved = Resolve("sk_flag", "https://flag.example/")
	if resolved.APIKey != "sk_flag" || resolved.Host != "https://flag.example" {
		t.Fatalf("flag pair resolved as %+v", resolved)
	}
}

func TestResolveKeepsGlobalKeyWhenProjectRepeatsSameHost(t *testing.T) {
	setupConfigTest(t,
		Config{APIKey: "sk_global", Host: "https://wirelog.example.com/"},
		Config{Host: "https://wirelog.example.com"},
	)

	resolved := Resolve("", "")
	if resolved.APIKey != "sk_global" || resolved.Host != "https://wirelog.example.com" {
		t.Fatalf("same-host project config resolved as %+v", resolved)
	}
}

func setupConfigTest(t *testing.T, global, project Config) {
	t.Helper()
	t.Setenv(envAPIKey, "")
	t.Setenv(envHost, "")
	configRoot := t.TempDir()
	projectRoot := t.TempDir()
	t.Setenv(xdgConfigHome, configRoot)
	t.Chdir(projectRoot)
	writeConfigTestFile(t, GlobalPath(), global)
	writeConfigTestFile(t, ProjectPath(), project)
}

func writeConfigTestFile(t *testing.T, path string, cfg Config) {
	t.Helper()
	err := os.MkdirAll(filepath.Dir(path), 0o700)
	if err != nil {
		t.Fatalf("create config directory: %v", err)
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	err = os.WriteFile(path, data, 0o600)
	if err != nil {
		t.Fatalf("write config: %v", err)
	}
}

// Someone may have made the file by hand, or keep it in a folder of dotfiles.
func TestSaveKeepsTheKeyPrivate(t *testing.T) {
	t.Setenv(xdgConfigHome, t.TempDir())
	dotfile := filepath.Join(t.TempDir(), "wirelog.json")
	err := os.WriteFile(dotfile, []byte("{}"), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	err = os.MkdirAll(filepath.Dir(GlobalPath()), 0o700)
	if err != nil {
		t.Fatal(err)
	}
	err = os.Symlink(dotfile, GlobalPath())
	if err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	err = Save(&Config{APIKey: "sk_private"})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := loadFile(dotfile)
	if err != nil || saved.APIKey != "sk_private" {
		t.Fatalf("the linked file holds %v, %v", saved, err)
	}
	info, err := os.Stat(dotfile)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode())
	}
}

func TestMaskKeyShortKeys(t *testing.T) {
	for _, key := range []string{"x", "sk_1234"} {
		if got := MaskKey(key); got != "****" {
			t.Errorf("MaskKey(%q) = %q", key, got)
		}
	}
}
