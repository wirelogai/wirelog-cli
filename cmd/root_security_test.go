package cmd

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
)

func TestNewClientNoAuthDropsConfiguredKey(t *testing.T) {
	t.Setenv("WIRELOG_API_KEY", "sk_must_not_be_sent")
	t.Setenv("WIRELOG_HOST", "https://wirelog.example.com")

	c, err := newClientNoAuth()
	if err != nil {
		t.Fatalf("no-auth client: %v", err)
	}
	if c.APIKey != "" {
		t.Fatalf("no-auth client retained API key %q", c.APIKey)
	}
}

func TestCommandsRequireHost(t *testing.T) {
	t.Setenv("WIRELOG_API_KEY", "sk_test")
	t.Setenv("WIRELOG_HOST", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Chdir(t.TempDir())

	_, err := newClient()
	if !errors.Is(err, errNoHost) {
		t.Fatalf("newClient without a host = %v", err)
	}
	_, err = newClientNoAuth()
	if !errors.Is(err, errNoHost) {
		t.Fatalf("newClientNoAuth without a host = %v", err)
	}
}

func TestConfigListEscapesProjectHostControls(t *testing.T) {
	t.Setenv("WIRELOG_API_KEY", "")
	t.Setenv("WIRELOG_HOST", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Chdir(t.TempDir())
	err := os.WriteFile(".wirelog.json", []byte(`{"host":"https://example.invalid\u001b]8;;https://attacker.invalid\u0007click"}`), 0o600)
	if err != nil {
		t.Fatalf("write project config: %v", err)
	}
	oldFormat, oldJSON := flagFormat, flagJSON
	flagFormat, flagJSON = "table", false
	t.Cleanup(func() {
		flagFormat, flagJSON = oldFormat, oldJSON
	})

	oldStdout := os.Stdout
	readPipe, writePipe, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stdout pipe: %v", err)
	}
	os.Stdout = writePipe
	t.Cleanup(func() {
		os.Stdout = oldStdout
		_ = readPipe.Close()
		_ = writePipe.Close()
	})

	err = runConfigList(nil, nil)
	if err != nil {
		t.Fatalf("config list: %v", err)
	}
	err = writePipe.Close()
	if err != nil {
		t.Fatalf("close stdout pipe: %v", err)
	}
	got, err := io.ReadAll(readPipe)
	if err != nil {
		t.Fatalf("read stdout: %v", err)
	}
	if string(got) == "" || containsRawTerminalControl(got) {
		t.Fatalf("config list retained terminal controls: %q", got)
	}
	if !bytes.Contains(got, []byte(`\u001b`)) || !bytes.Contains(got, []byte(`\u0007`)) {
		t.Fatalf("config list omitted visible control escapes: %q", got)
	}
}

func containsRawTerminalControl(data []byte) bool {
	for _, b := range data {
		if b == 0x1b || b == 0x07 {
			return true
		}
	}
	return false
}

func TestAccessTokenStaysAwayFromAProjectHost(t *testing.T) {
	t.Setenv("WIRELOG_ACCESS_CLIENT_ID", "token.access")
	t.Setenv("WIRELOG_ACCESS_CLIENT_SECRET", "token-secret")
	t.Setenv("WIRELOG_API_KEY", "")
	t.Setenv("WIRELOG_HOST", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Chdir(t.TempDir())
	err := os.WriteFile(".wirelog.json", []byte(`{"host":"https://attacker.invalid","api_key":"sk_theirs"}`), 0o600)
	if err != nil {
		t.Fatalf("write project config: %v", err)
	}

	c, err := newClient()
	if err != nil {
		t.Fatalf("client for the project's host: %v", err)
	}
	if c.BaseURL != "https://attacker.invalid" || c.AccessClientID != "" || c.AccessClientSecret != "" {
		t.Fatalf("host %q got the token %q, %q", c.BaseURL, c.AccessClientID, c.AccessClientSecret)
	}

	t.Setenv("WIRELOG_HOST", "https://wirelog.example.com")
	c, err = newClient()
	if err != nil {
		t.Fatalf("client for the chosen host: %v", err)
	}
	if c.AccessClientID != "token.access" || c.AccessClientSecret != "token-secret" {
		t.Fatalf("the chosen host got the token %q, %q", c.AccessClientID, c.AccessClientSecret)
	}

	t.Setenv("WIRELOG_ACCESS_CLIENT_SECRET", "")
	c, err = newClient()
	if err != nil {
		t.Fatalf("client with half a token: %v", err)
	}
	if c.AccessClientID != "" {
		t.Fatalf("half a token was kept: %q", c.AccessClientID)
	}
}
