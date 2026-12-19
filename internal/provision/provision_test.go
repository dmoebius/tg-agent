package provision

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/dmoebius/tg-agent/internal/config"
	"gopkg.in/yaml.v3"
)

func TestUserDataIsValidCloudConfig(t *testing.T) {
	ud, err := UserData(&config.Config{}, "ssh-ed25519 AAAA test")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ud, "#cloud-config\n") {
		t.Fatal("missing header")
	}
	var v map[string]any
	if err := yaml.Unmarshal([]byte(ud), &v); err != nil {
		t.Fatal(err)
	}
	files, _ := Files(config.Telegram{}, "")
	if len(v["write_files"].([]any)) != len(files) || len(files) != 3 {
		t.Fatal("write_files")
	}
}

func TestUserDataMatchesFiles(t *testing.T) {
	ud, err := UserData(&config.Config{}, "ssh-ed25519 AAAA test")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		WriteFiles []struct{ Path, Permissions string } `yaml:"write_files"`
		Runcmd     []string                             `yaml:"runcmd"`
	}
	if err := yaml.Unmarshal([]byte(ud), &v); err != nil {
		t.Fatal(err)
	}
	files, _ := Files(config.Telegram{}, "")
	for i, f := range files {
		got := v.WriteFiles[i]
		if got.Path != f.Path || got.Permissions != fmt.Sprintf("%#o", f.Mode) {
			t.Errorf("write_files[%d] = %+v, want %s %#o", i, got, f.Path, f.Mode)
		}
	}
	if len(v.Runcmd) != 1 || v.Runcmd[0] != Command {
		t.Errorf("runcmd = %v", v.Runcmd)
	}
}

func TestFilesKeepsTakopiProjects(t *testing.T) {
	files, err := Files(config.Telegram{BotToken: "tok"}, "[projects.foo]\npath = \"/x\"\n")
	if err != nil {
		t.Fatal(err)
	}
	tk := files[0].Content
	if !strings.Contains(tk, "projects.foo") || !strings.Contains(tk, `bot_token = "tok"`) {
		t.Fatalf("takopi.toml:\n%s", tk)
	}
}

func TestScriptsAreValidBash(t *testing.T) {
	for name, s := range map[string]string{"provision.sh": script, "move-home.sh": moveHome} {
		cmd := exec.Command("bash", "-n")
		cmd.Stdin = strings.NewReader(s)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
}

func TestScriptAddsClaudeTokenProfileLine(t *testing.T) {
	if !strings.Contains(script, "\n"+ClaudeTokenProfileLine+"\n") {
		t.Errorf("provision.sh does not add ClaudeTokenProfileLine:\n%s", ClaudeTokenProfileLine)
	}
}

func TestScriptLiftsVirglGLVersion(t *testing.T) {
	if !strings.Contains(script, "export MESA_GL_VERSION_OVERRIDE=4.6 MESA_GLSL_VERSION_OVERRIDE=460") {
		t.Error("provision.sh does not set the Mesa GL version override for login shells")
	}
}
