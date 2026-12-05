package main

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

type Config struct {
	AppName    string
	AppVersion string
	AppConfig  string
	Mirrors    []string `toml:"mirrors"`
	Origins    []string `toml:"origins"`
	RepoDir    string   `toml:"repodir"`
	Sqlite     string   `toml:"sqlite"`
	Port       int      `toml:"web_port"`
	Mode       string   `toml:"web_mode"`
}

var DefaultConfig = Config{
	Mirrors: []string{
		"https://mirrors.wsyu.edu.cn/loongarch/archlinux",
		"https://mirrors.pku.edu.cn/loongarch/archlinux",
		"https://mirrors.nju.edu.cn/loongarch/archlinux",
		"https://mirror.iscas.ac.cn/loongarch/archlinux",
	},
	Origins: []string{
		"https://loongarchlinux.org",
	},
	RepoDir: expandUser("~/.cache/archloong"),
	Sqlite:  expandUser("~/.cache/archloong.db"),
	Port:    8080,
	Mode:    "debug",
}

func selfConfigDir() string {
	if dir, err := execDir(); err != nil || strings.HasSuffix(dir, "_obj/exe") {
		return cwdDir()
	} else {
		return dir
	}
}

func userConfigDir(name string) string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		base = expandUser("~/.config")
	}
	return filepath.Join(base, name)
}

func sysConfigDir(name string) string {
	return filepath.Join("/etc", name)
}

// legacySysConfigDir keeps the old XDG-style path working for existing
// installations that have not moved their configuration to /etc yet.
func legacySysConfigDir(name, version string) string {
	return filepath.Join("/etc/xdg", name, version)
}

func LoadConfig(name, version, cfgname string) (*Config, error) {
	config := DefaultConfig

	candidates := []string{
		path.Join(cwdDir(), cfgname),
		path.Join(selfConfigDir(), cfgname),
		path.Join(userConfigDir(name), cfgname),
		path.Join(userConfigDir(name), version, cfgname),
		path.Join(sysConfigDir(name), cfgname),
		path.Join(legacySysConfigDir(name, version), cfgname),
	}

	for _, cfg := range candidates {
		if !isFile(cfg) {
			continue
		}
		if _, err := toml.DecodeFile(cfg, &config); err != nil {
			return nil, fmt.Errorf("load %s: %w", cfg, err)
		}
		break
	}

	config.AppName = name
	config.AppVersion = version
	config.AppConfig = cfgname
	config.RepoDir = expandUser(config.RepoDir)
	config.Sqlite = expandUser(config.Sqlite)
	return &config, nil
}
