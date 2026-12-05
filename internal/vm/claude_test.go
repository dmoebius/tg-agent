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
	f := newFake()
	token := "sk-ant-oat01-" + strings.Repeat("x", 90)
	if err := conn(f).StoreClaudeToken(context.Background(), token); err != nil {
		t.Fatal(err)
	}
	store := f.cmds[0]
	if strings.Contains(store, token) || !strings.Contains(store, "umask 077") || f.stdin[store] != token+"\n" {
		t.Errorf("token must go over stdin into a private file: %q", store)
	}
	if !strings.Contains(f.cmds[1], ">> ~/.profile") || !strings.Contains(f.cmds[1], "CLAUDE_CODE_OAUTH_TOKEN") {
		t.Errorf("profile: %q", f.cmds[1])
	}
	if strings.Contains(f.cmds[1], token) {
		t.Error("token on a command line")
	}
	if err := conn(newFake()).StoreClaudeToken(context.Background(), "nope"); err == nil {
		t.Error("bad token stored")
	}
}

// TestStoreClaudeTokenProfileRuns runs the ~/.profile command in bash and
// checks the line arrives unchanged and works.
func TestStoreClaudeTokenProfileRuns(t *testing.T) {
	f := newFake()
	token := "sk-ant-oat01-" + strings.Repeat("y", 90)
	if err := conn(f).StoreClaudeToken(context.Background(), token); err != nil {
		t.Fatal(err)
	}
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
	run(f.cmds[1])
	run(f.cmds[1]) // twice: added once
	b, _ := os.ReadFile(filepath.Join(home, ".profile"))
	if string(b) != provision.ClaudeTokenProfileLine+"\n" {
		t.Fatalf(".profile = %q", b)
	}
	c := exec.Command("bash", "-c", f.cmds[0])
	c.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	c.Stdin = strings.NewReader(f.stdin[f.cmds[0]])
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("store: %v\n%s", err, out)
	}
	if fi, _ := os.Stat(filepath.Join(home, ".claude", "oauth-token")); fi == nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode: %v", fi)
	}
	if got := run(". ~/.profile; printf %s \"$CLAUDE_CODE_OAUTH_TOKEN\""); got != token {
		t.Fatalf("exported %q", got)
	}
}
