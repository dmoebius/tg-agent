// Package config loads ~/.config/tg-agent/config.toml.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

const VMName = "tg-agent"

// DefaultOSVariant matches the default image (Ubuntu 26.04). Hosts whose
// osinfo-db is too old to know it fall back to FallbackOSVariant.
const (
	DefaultOSVariant  = "ubuntu26.04"
	FallbackOSVariant = "ubuntu24.04"
)

type Config struct {
	Telegram Telegram `toml:"telegram"`
	VM       VM       `toml:"vm"`
}

type Telegram struct {
	BotToken       string  `toml:"bot_token"`
	ChatID         int64   `toml:"chat_id"` // forum-enabled supergroup
	AllowedUserIDs []int64 `toml:"allowed_user_ids"`
}

type VM struct {
	CPUs     int `toml:"cpus"`
	MemoryMB int `toml:"memory_mb"`
	// DiskGB is the size of the data disk, which holds /home: the
	// Workspace, logins and Sessions.
	DiskGB int `toml:"disk_gb"`
	// SystemDiskGB is the size of the system disk, which holds the OS and
	// the installed tools.
	SystemDiskGB int    `toml:"system_disk_gb"`
	ImageURL     string `toml:"image_url"`
	LibvirtURI   string `toml:"libvirt_uri"`
	Network      string `toml:"network"`
	OSVariant    string `toml:"os_variant"`
	DataDir      string `toml:"data_dir"`
	// Autostart makes libvirt start the VM when the Host boots.
	Autostart bool `toml:"autostart"`
	// GPU is the VM's GPU: GPUNone (software rendering only) or GPUVirgl
	// (OpenGL on the Host's GPU through virtio-gpu and VirGL).
	GPU string `toml:"gpu"`
}

func Dir() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "tg-agent")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".config", "tg-agent")
}

func Path() string { return filepath.Join(Dir(), "config.toml") }

// Load reads the config (empty + defaults if the file does not exist yet).
// It does not validate; call Validate and fill gaps interactively.
func Load() (*Config, error) {
	p := Path()
	if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
		c := newConfig()
		c.applyDefaults()
		return c, nil
	}
	return LoadFile(p)
}

func LoadFile(p string) (*Config, error) {
	c := newConfig()
	if _, err := toml.DecodeFile(p, c); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	c.applyDefaults()
	return c, nil
}

// newConfig returns a Config with the defaults applyDefaults cannot tell
// from an explicit zero value: decoding a file keeps them for missing keys.
func newConfig() *Config {
	return &Config{VM: VM{Autostart: true}}
}

// Save writes the config with mode 0600 (it contains the bot token).
func (c *Config) Save() error {
	p := Path()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	return toml.NewEncoder(f).Encode(c)
}

func (c *Config) applyDefaults() {
	v := &c.VM
	def := func(s *string, d string) {
		if *s == "" {
			*s = d
		}
	}
	defi := func(i *int, d int) {
		if *i == 0 {
			*i = d
		}
	}
	defi(&v.CPUs, DefaultCPUs())
	defi(&v.MemoryMB, 8192)
	defi(&v.DiskGB, 60)
	defi(&v.SystemDiskGB, DefaultSystemDiskGB)
	def(&v.ImageURL, "https://cloud-images.ubuntu.com/resolute/current/resolute-server-cloudimg-amd64.img")
	def(&v.LibvirtURI, "qemu:///system")
	def(&v.Network, "default")
	def(&v.OSVariant, DefaultOSVariant)
	def(&v.GPU, GPUNone)
	h, _ := os.UserHomeDir()
	def(&v.DataDir, filepath.Join(h, ".local", "share", "tg-agent"))
	if strings.HasPrefix(v.DataDir, "~/") {
		v.DataDir = filepath.Join(h, v.DataDir[2:])
	}
}

func (c *Config) Validate() error {
	if c.Telegram.BotToken == "" {
		return errors.New("telegram.bot_token is not set")
	}
	if c.Telegram.ChatID == 0 {
		return errors.New("telegram.chat_id is not set")
	}
	if len(c.Telegram.AllowedUserIDs) == 0 {
		return errors.New("telegram.allowed_user_ids is empty (anyone in the forum could control Claude)")
	}
	return nil
}

// Remove deletes the config directory with everything in it, including the
// config file with the bot token. A missing directory is not an error. It
// reports whether the directory existed.
func Remove() (bool, error) {
	if _, err := os.Stat(Dir()); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return true, os.RemoveAll(Dir())
}
