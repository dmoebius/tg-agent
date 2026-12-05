package cmd

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dmoebius/tg-agent/internal/prompt"
	"github.com/dmoebius/tg-agent/internal/vm"
)

// ClaudeToken signs Claude in the VM in with a long-lived token: it runs
// `claude setup-token` there, asks for the token it prints, stores it in the
// VM and restarts Takopi. The VM must be running.
func ClaudeToken(ctx context.Context) error {
	m, err := setup(ctx)
	if err != nil {
		return err
	}
	if st, err := m.State(ctx); err != nil || st != vm.Running {
		return fmt.Errorf("VM must be running (state=%v, err=%v); run `tg-agent start`", st, err)
	}
	c, err := m.Connect(ctx, 0)
	if err != nil {
		return err
	}
	return setupClaudeToken(ctx, c)
}

// setupClaudeToken runs the token flow on the user's terminal.
func setupClaudeToken(ctx context.Context, c *vm.Conn) error {
	if !prompt.Interactive() {
		return errors.New("setting up Claude's token needs a terminal; run `tg-agent claude-token` in one")
	}
	fmt.Println(`Setting up a token for Claude that lasts a year (Claude subscription).
Open the link shown below in your browser and approve; Claude then prints the
token. Copy it in one piece (it starts with "sk-ant-") and paste it here.`)
	if err := c.RunSetupToken(ctx); err != nil {
		return err
	}
	var token string
	for {
		t, err := prompt.Secret("Token")
		if err != nil {
			return err
		}
		if err := vm.CheckClaudeToken(t); err != nil {
			fmt.Println(" ", err)
			continue
		}
		token = t
		break
	}
	if err := c.StoreClaudeToken(ctx, token); err != nil {
		return err
	}
	a, err := c.ClaudeAuth(ctx)
	if err != nil {
		return err
	}
	if !a.UsesToken() {
		return fmt.Errorf("the token is stored, but Claude does not accept it (auth method %q); run `tg-agent claude-token` again with a fresh token", a.Method)
	}
	fmt.Printf("Claude uses the token now, until about %s.\n", a.TokenExpires().Format(time.DateOnly))
	fmt.Println("Restarting Takopi ...")
	return c.RestartTakopi(ctx)
}

// ensureClaude makes sure Claude in the VM is signed in, setting up a token
// interactively if it is not. It warns when the sign-in ends soon.
func ensureClaude(ctx context.Context, c *vm.Conn) error {
	a, err := c.ClaudeAuth(ctx)
	if err != nil {
		return err
	}
	if !a.LoggedIn {
		if !prompt.Interactive() {
			return errors.New("Claude is not signed in in the VM; run `tg-agent claude-token` in a terminal")
		}
		fmt.Println("Claude is not signed in in the VM.")
		return setupClaudeToken(ctx, c)
	}
	if w := claudeAuthWarning(a, time.Now()); w != "" {
		fmt.Println("warning:", w)
	}
	return nil
}

// claudeAuthWarning returns a warning if Claude's sign-in ends within the
// next weeks, empty otherwise.
func claudeAuthWarning(a vm.ClaudeAuth, now time.Time) string {
	switch {
	case a.UsesToken() && !a.TokenCreated.IsZero() && a.TokenExpires().Sub(now) < 30*24*time.Hour:
		return fmt.Sprintf("Claude's token runs out around %s; renew it with `tg-agent claude-token`", a.TokenExpires().Format(time.DateOnly))
	case !a.UsesToken() && !a.LoginExpires.IsZero() && a.LoginExpires.Sub(now) < 14*24*time.Hour:
		return fmt.Sprintf("Claude's sign-in ends by %s, then the bot stops answering; run `tg-agent claude-token` for a token that lasts a year", a.LoginExpires.Local().Format(time.DateOnly))
	}
	return ""
}

// describeClaudeAuth formats Claude's sign-in.
func describeClaudeAuth(a vm.ClaudeAuth) string {
	switch {
	case !a.LoggedIn:
		return "not signed in (run `tg-agent claude-token`)"
	case a.UsesToken() && a.TokenCreated.IsZero():
		return "token"
	case a.UsesToken():
		return fmt.Sprintf("token, set up %s, lasts until about %s", a.TokenCreated.Format(time.DateOnly), a.TokenExpires().Format(time.DateOnly))
	case !a.LoginExpires.IsZero():
		return fmt.Sprintf("sign-in (%s), ends by %s", a.Method, a.LoginExpires.Local().Format(time.DateOnly))
	}
	return "signed in (" + a.Method + ")"
}
