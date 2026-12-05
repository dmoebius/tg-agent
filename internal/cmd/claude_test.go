package cmd

import (
	"strings"
	"testing"
	"time"

	"github.com/dmoebius/tg-agent/internal/vm"
)

func TestClaudeAuthWarning(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	for name, tc := range map[string]struct {
		a    vm.ClaudeAuth
		want string // substring; "" means no warning
	}{
		"login ends in 2 days":  {vm.ClaudeAuth{LoggedIn: true, Method: "claude.ai", LoginExpires: now.Add(2 * day)}, "ends by"},
		"login ends in 60 days": {vm.ClaudeAuth{LoggedIn: true, Method: "claude.ai", LoginExpires: now.Add(60 * day)}, ""},
		"fresh token":           {vm.ClaudeAuth{LoggedIn: true, Method: "oauth_token", TokenCreated: now.Add(-10 * day)}, ""},
		"token 11.5 months old": {vm.ClaudeAuth{LoggedIn: true, Method: "oauth_token", TokenCreated: now.Add(-350 * day)}, "runs out around"},
		"token, no file date":   {vm.ClaudeAuth{LoggedIn: true, Method: "oauth_token"}, ""},
	} {
		got := claudeAuthWarning(tc.a, now)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestDescribeClaudeAuth(t *testing.T) {
	created := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		a    vm.ClaudeAuth
		want string
	}{
		{vm.ClaudeAuth{}, "not signed in (run `tg-agent claude-token`)"},
		{vm.ClaudeAuth{LoggedIn: true, Method: "oauth_token", TokenCreated: created}, "token, set up 2026-12-05, lasts until about 2027-12-05"},
		{vm.ClaudeAuth{LoggedIn: true, Method: "api_key"}, "signed in (api_key)"},
	} {
		if got := describeClaudeAuth(tc.a); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}
