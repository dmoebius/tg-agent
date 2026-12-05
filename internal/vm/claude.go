package vm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dmoebius/tg-agent/internal/provision"
)

// ClaudeTokenLifetime is how long a token from `claude setup-token` lasts.
const ClaudeTokenLifetime = 365 * 24 * time.Hour

// ClaudeAuth is how Claude in the VM is signed in.
type ClaudeAuth struct {
	LoggedIn bool
	// Method is claude auth status' authMethod: "oauth_token" for the
	// long-lived token, "claude.ai" for `claude auth login`, ...
	Method string
	// LoginExpires is when a `claude auth login` sign-in ends at the latest;
	// zero if unknown or not applicable.
	LoginExpires time.Time
	// TokenCreated is when the token was stored; zero without a token.
	TokenCreated time.Time
}

// UsesToken reports whether Claude uses the long-lived token.
func (a ClaudeAuth) UsesToken() bool { return a.LoggedIn && a.Method == "oauth_token" }

// TokenExpires is when the token runs out, about a year after it was made.
func (a ClaudeAuth) TokenExpires() time.Time { return a.TokenCreated.Add(ClaudeTokenLifetime) }

// claudeAuthCmd runs in a login shell, so it sees the token from ~/.profile
// like Takopi does.
var claudeAuthCmd = "bash -lc " + shellQuote(
	"claude auth status 2>/dev/null; echo; echo ---; stat -c %Y "+provision.ClaudeTokenFile+" 2>/dev/null || true")

// ClaudeAuth reports how Claude in the VM is signed in.
func (c *Conn) ClaudeAuth(ctx context.Context) (ClaudeAuth, error) {
	out, err := c.r.Output(ctx, claudeAuthCmd)
	if err != nil {
		return ClaudeAuth{}, fmt.Errorf("claude auth status in the VM: %w", err)
	}
	return parseClaudeAuth(out)
}

func parseClaudeAuth(out string) (ClaudeAuth, error) {
	status, mtime, _ := strings.Cut(out, "\n---\n")
	var s struct {
		LoggedIn       bool   `json:"loggedIn"`
		AuthMethod     string `json:"authMethod"`
		LoginExpiresAt string `json:"loginExpiresAt"`
	}
	var a ClaudeAuth
	if err := json.Unmarshal([]byte(strings.TrimSpace(status)), &s); err != nil {
		return a, fmt.Errorf("parse claude auth status: %w", err)
	}
	a.LoggedIn, a.Method = s.LoggedIn, s.AuthMethod
	if t, err := time.Parse(time.RFC3339, s.LoginExpiresAt); err == nil {
		a.LoginExpires = t
	}
	if sec, err := strconv.ParseInt(strings.TrimSpace(mtime), 10, 64); err == nil {
		a.TokenCreated = time.Unix(sec, 0)
	}
	return a, nil
}

// RunSetupToken runs `claude setup-token` in the VM on the user's terminal:
// it shows a link to approve in the browser and then prints the token, which
// it does not store anywhere.
func (c *Conn) RunSetupToken(ctx context.Context) error {
	if err := c.r.Interactive(ctx, `bash -lc 'claude setup-token'`); err != nil {
		return fmt.Errorf("claude setup-token: %w", err)
	}
	return nil
}

// CheckClaudeToken rejects what cannot be a token from `claude setup-token`,
// e.g. a paste that was cut at a line break.
func CheckClaudeToken(token string) error {
	switch {
	case token == "":
		return errors.New("no token entered")
	case strings.ContainsAny(token, " \t\r\n"):
		return errors.New("the token contains spaces or line breaks; copy it as one line")
	case !strings.HasPrefix(token, "sk-ant-"):
		return errors.New(`that does not look like a Claude token (it starts with "sk-ant-")`)
	case len(token) < 60:
		return errors.New("the token is too short; it may have been cut at a line break")
	}
	return nil
}

// StoreClaudeToken saves token in the VM, readable only by the agent user,
// and makes login shells export it (see provision.ClaudeTokenProfileLine).
// It first tries the token with a tiny request: a token that does not work
// would take precedence over a working sign-in and silence the bot, so a
// failing one is discarded and nothing changes. The token goes over SSH's
// stdin, never onto a command line.
func (c *Conn) StoreClaudeToken(ctx context.Context, token string) error {
	if err := CheckClaudeToken(token); err != nil {
		return err
	}
	f := provision.ClaudeTokenFile
	if err := c.r.Run(ctx, c.out, strings.NewReader(token+"\n"), "umask 077 && mkdir -p ~/.claude && cat > "+f+".new"); err != nil {
		return fmt.Errorf("store the token in the VM: %w", err)
	}
	out, err := c.r.Output(ctx, claudeTryTokenCmd)
	if err != nil || !answeredOK(out) {
		_, _ = c.r.Output(ctx, "rm -f "+f+".new")
		return fmt.Errorf("Claude does not accept the token, nothing changed (%v):\n%s", err, strings.TrimSpace(out))
	}
	if err := c.r.Run(ctx, c.out, nil, "mv "+f+".new "+f); err != nil {
		return fmt.Errorf("store the token in the VM: %w", err)
	}
	profile := "grep -qF " + shellQuote("claude/oauth-token") + " ~/.profile || echo " +
		shellQuote(provision.ClaudeTokenProfileLine) + " >> ~/.profile"
	if err := c.r.Run(ctx, c.out, nil, profile); err != nil {
		return fmt.Errorf("add the token to ~/.profile in the VM: %w", err)
	}
	return nil
}

// answeredOK reports whether Claude's last line of output is "OK".
func answeredOK(out string) bool {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return strings.Trim(strings.TrimSpace(lines[len(lines)-1]), ".!") == "OK"
}

// claudeTryTokenCmd sends one tiny request with the token waiting in
// oauth-token.new, overriding whatever the login shell exports.
var claudeTryTokenCmd = "bash -lc " + shellQuote(
	`CLAUDE_CODE_OAUTH_TOKEN="$(cat `+provision.ClaudeTokenFile+`.new)" claude -p "Reply with the single word OK." 2>&1`)
