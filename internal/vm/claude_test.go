package vm

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dmoebius/tg-agent/internal/provision"
)

func TestParseClaudeAuth(t *testing.T) {
	login := `{"loggedIn": true, "authMethod": "claude.ai", "loginExpiresAt": "2026-12-07T09:55:39.182Z", "subscriptionType": "team"}
---
`
	a, err := parseClaudeAuth(login)
	if err != nil || !a.LoggedIn || a.UsesToken() || a.LoginExpires.Format("2006-01-02") != "2026-12-07" || !a.TokenCreated.IsZero() {
		t.Fatalf("login: %+v %v", a, err)
	}
	token := `{"loggedIn": true, "authMethod": "oauth_token"}
---
1796515200
`
	a, err = parseClaudeAuth(token)
	if err != nil || !a.UsesToken() || a.TokenCreated.Unix() != 1796515200 || !a.LoginExpires.IsZero() {
		t.Fatalf("token: %+v %v", a, err)
	}
	if got := a.TokenExpires().Sub(a.TokenCreated); got != 365*24*time.Hour {
		t.Errorf("lifetime %v", got)
	}
	out := `{"loggedIn": false, "authMethod": "none"}
---
`
	if a, err := parseClaudeAuth(out); err != nil || a.LoggedIn {
		t.Fatalf("logged out: %+v %v", a, err)
	}
	if _, err := parseClaudeAuth("command not found\n---\n"); err == nil {
		t.Fatal("garbage: expected error")
	}
}

func TestCheckClaudeToken(t *testing.T) {
	good := "sk-ant-oat01-" + strings.Repeat("x", 90)
	if err := CheckClaudeToken(good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "hello", good[:40], good[:50] + "\n" + good[50:], "sk-ant-oat01- " + strings.Repeat("x", 90)} {
		if CheckClaudeToken(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestStoreClaudeToken(t *testing.T) {
	token := "sk-ant-oat01-" + strings.Repeat("x", 90)
	f := newFake()
	f.outputs[claudeTryTokenCmd] = "OK\n"
	if err := conn(f).StoreClaudeToken(context.Background(), token); err != nil {
		t.Fatal(err)
	}
	write := f.cmds[0]
	if !strings.Contains(write, "umask 077") || !strings.HasSuffix(write, "oauth-token.new") || f.stdin[write] != token+"\n" {
		t.Errorf("token must go over stdin into a private file first: %q", write)
	}
	if f.cmds[1] != claudeTryTokenCmd || !strings.HasPrefix(f.cmds[2], "mv ") || !strings.Contains(f.cmds[3], ">> ~/.profile") {
		t.Errorf("order: write, try, activate, profile: %q", f.cmds)
	}
	for _, c := range f.cmds {
		if strings.Contains(c, token) {
			t.Errorf("token on a command line: %q", c)
		}
	}

	// A token Claude rejects is discarded and never activated.
	f = newFake()
	f.outputs[claudeTryTokenCmd] = "Invalid API key · Please run /login\n"
	err := conn(f).StoreClaudeToken(context.Background(), token)
	if err == nil || !strings.Contains(err.Error(), "nothing changed") {
		t.Fatalf("rejected token: %v", err)
	}
	if indexOf(f.cmds, "mv ") >= 0 || indexOf(f.cmds, "rm -f ~/.claude/oauth-token.new") < 0 {
		t.Errorf("rejected token activated or not removed: %q", f.cmds)
	}

	if err := conn(newFake()).StoreClaudeToken(context.Background(), "nope"); err == nil {
		t.Error("bad token stored")
	}
}

// TestStoreClaudeTokenProfileRuns runs the ~/.profile command in bash and
// checks the line arrives unchanged and works.
func TestStoreClaudeTokenProfileRuns(t *testing.T) {
	f := newFake()
	f.outputs[claudeTryTokenCmd] = "OK"
	token := "sk-ant-oat01-" + strings.Repeat("y", 90)
	if err := conn(f).StoreClaudeToken(context.Background(), token); err != nil {
		t.Fatal(err)
	}
	write, activate, profile := f.cmds[0], f.cmds[2], f.cmds[3]
	home := t.TempDir()
	run := func(cmd string) string {
		c := exec.Command("bash", "-c", cmd)
		c.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", cmd, err, out)
		}
		return string(out)
	}
	run("touch ~/.profile")
	run(profile)
	run(profile) // twice: added once
	b, _ := os.ReadFile(filepath.Join(home, ".profile"))
	if string(b) != provision.ClaudeTokenProfileLine+"\n" {
		t.Fatalf(".profile = %q", b)
	}
	c := exec.Command("bash", "-c", write)
	c.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	c.Stdin = strings.NewReader(f.stdin[write])
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("store: %v\n%s", err, out)
	}
	run(activate)
	if fi, _ := os.Stat(filepath.Join(home, ".claude", "oauth-token")); fi == nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode: %v", fi)
	}
	if got := run(". ~/.profile; printf %s \"$CLAUDE_CODE_OAUTH_TOKEN\""); got != token {
		t.Fatalf("exported %q", got)
	}
}

func TestAnsweredOK(t *testing.T) {
	for out, want := range map[string]bool{
		"OK\n":                     true,
		"OK.":                      true,
		"Warning: something\nOK\n": true,
		"Failed to authenticate. API Error: 401 OAuth access token is invalid.": false,
		"":           false,
		"OK, but no": false,
	} {
		if got := answeredOK(out); got != want {
			t.Errorf("%q: got %v", out, got)
		}
	}
}
