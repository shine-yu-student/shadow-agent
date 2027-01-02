package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"shadow.local/agent/internal/probe"
	"slices"
	"strings"
	"unicode"
)

const applicationID = "io.shadowagent.Shadow"

type Preferences struct {
	Theme, ProxyMode, Proxy, Relay, ProbePeer string
	Font, ReconnectSeconds                    int
	Compact, Restore, Remember                bool
}
type FolderSpec struct {
	Path     string
	External bool
}
type Access struct{ MediaOnly, Receive, Exclude bool }
type Permissions struct {
	Project, Build, Programs, Media, External, Admin bool
	Folders                                          map[string]Access
}
type Agent struct {
	ID, Name string
	Policy   Permissions
}
type Project struct {
	Name    string
	Folders []FolderSpec
	Agents  []Agent
}
type Config struct {
	Schema      int
	Active      string
	Preferences Preferences
	Projects    []Project
}

// A zero value belongs to settings written before reconnect was configurable.
func (p Preferences) retrySeconds() int {
	if p.ReconnectSeconds == 0 {
		return 60
	}
	return p.ReconnectSeconds
}

func newAgent(name string) Agent {
	var b [12]byte
	rand.Read(b[:])
	return Agent{ID: hex.EncodeToString(b[:]), Name: name, Policy: Permissions{Folders: map[string]Access{}}}
}
func initial() Config {
	first := newAgent("Agent 1")
	return Config{1, first.ID, Preferences{Theme: "system", Font: 14, ReconnectSeconds: 60, ProxyMode: "system", Remember: true, Restore: true}, []Project{{Name: "我的项目", Agents: []Agent{first}}}}
}

// Use the source checkout as a local project only on a fresh install.
// Opening the application never starts a session or grants project access.
func firstConfig(exe string, paths paths) Config {
	c := initial()
	dist := filepath.Dir(exe)
	root := filepath.Dir(filepath.Dir(dist))
	if filepath.Base(exe) != "shadow-agent" || filepath.Base(dist) != "dist" || filepath.Base(filepath.Dir(dist)) != "desktop" || !filepath.IsAbs(root) || root == string(os.PathSeparator) || paths.private(root) {
		return c
	}
	for _, file := range []string{"desktop/go.mod", "build.sh", "server/vercel.json"} {
		if info, err := os.Lstat(filepath.Join(root, file)); err != nil || !info.Mode().IsRegular() {
			return c
		}
	}
	c.Projects[0].Name = "Shadow Agent"
	c.Projects[0].Folders = []FolderSpec{{Path: root}}
	return c
}
func (c *Config) find(id string) (*Project, *Agent) {
	for i := range c.Projects {
		p := &c.Projects[i]
		for j := range p.Agents {
			if p.Agents[j].ID == id {
				return p, &p.Agents[j]
			}
		}
	}
	return nil, nil
}
func cloneConfig(c Config) Config {
	b, _ := json.Marshal(c)
	var out Config
	_ = json.Unmarshal(b, &out)
	return out
}
func validName(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && len([]rune(s)) <= 48 && strings.IndexFunc(s, unicode.IsControl) < 0
}
func (c *Config) validate() error {
	f := c.Preferences
	if c.Schema != 1 || !slices.Contains([]string{"system", "light", "dark"}, f.Theme) || f.Font < 12 || f.Font > 20 {
		return errors.New("不支持的设置版本、主题或文字大小")
	}
	if n := f.retrySeconds(); n < 5 || n > 300 {
		return errors.New("自动重连间隔须为 5 至 300 秒")
	}
	if f.Relay != "" {
		canonical, e := probe.RelayOrigin(f.Relay)
		if e != nil || f.Relay != canonical {
			return errors.New("中继地址无效，请填写 HTTPS 域名，不含路径、端口或参数")
		}
	}
	if f.ProbePeer != "" && (f.Relay == "" || !probe.ValidPeer(f.ProbePeer)) {
		return errors.New("自检公钥需为 64 位小写十六进制，普通配对请留空")
	}
	if _, e := probe.WithProxy(context.Background(), f.ProxyMode, f.Proxy); e != nil {
		return e
	}
	if f.ProxyMode != "manual" && f.Proxy != "" {
		return errors.New("非手动模式请清除代理地址")
	}
	ids, names := map[string]bool{}, map[string]bool{}
	for _, p := range c.Projects {
		if !validName(p.Name) || names[p.Name] || len(p.Agents) == 0 {
			return errors.New("每个项目都需要唯一名称和至少一个 Agent")
		}
		names[p.Name] = true
		paths := map[string]bool{}
		for i, r := range p.Folders {
			if !filepath.IsAbs(r.Path) || filepath.Clean(r.Path) != r.Path || strings.ContainsAny(r.Path, "\x00\r\n\t") || paths[r.Path] || i == 0 && r.External {
				return errors.New("目录无效或重复")
			}
			paths[r.Path] = true
		}
		peers := map[string]bool{}
		for _, a := range p.Agents {
			if !validName(a.Name) || peers[a.Name] || len(a.ID) != 24 || ids[a.ID] {
				return errors.New("同一项目内的 Agent 名称必须唯一，长度为 1 至 48 字符")
			}
			ids[a.ID] = true
			peers[a.Name] = true
			v := a.Policy
			if (v.Programs || v.Build) && !v.Project {
				return errors.New("项目运行权限组合无效")
			}
			for _, d := range p.Folders {
				r := v.Folders[d.Path]
				if d.External && (r.MediaOnly || r.Receive) {
					return errors.New("目录权限组合无效")
				}
			}
			for name := range v.Folders {
				if !paths[name] {
					return errors.New("目录已不在项目中")
				}
			}
		}
	}
	if !ids[c.Active] {
		return errors.New("需要选择一个 Agent")
	}
	return nil
}

type paths struct{ Config, Data, Run string }

func locations() (paths, error) {
	home, e := os.UserHomeDir()
	if e != nil {
		return paths{}, e
	}
	get := func(key, def string) string {
		v := os.Getenv(key)
		if !filepath.IsAbs(v) {
			v = def
		}
		return filepath.Join(v, applicationID)
	}
	p := paths{get("XDG_CONFIG_HOME", filepath.Join(home, ".config")), get("XDG_DATA_HOME", filepath.Join(home, ".local", "share")), get("XDG_RUNTIME_DIR", filepath.Join(os.TempDir(), fmt.Sprintf("shadow-%d", os.Getuid())))}
	for _, dir := range []string{p.Run, p.Data, p.Config} {
		if e := os.MkdirAll(dir, 0700); e != nil {
			return paths{}, e
		}
		st, e := os.Lstat(dir)
		if e != nil || !st.IsDir() || !owned(st) {
			return paths{}, errors.New("应用目录不属于当前用户或不是独立目录")
		}
		if st.Mode().Perm() != 0700 {
			if e = os.Chmod(dir, 0700); e != nil {
				return paths{}, e
			}
		}
	}
	return p, nil
}
func (p paths) private(path string) bool {
	for _, dir := range []string{p.Run, p.Data, p.Config} {
		canonical, e := filepath.EvalSymlinks(dir)
		if e != nil {
			return true
		}
		if path == canonical || strings.HasPrefix(path, canonical+string(os.PathSeparator)) || strings.HasPrefix(canonical, path+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}
func atomicWrite(file string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(file), ".save-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err != nil {
		return err
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), file)
}
func privateRead(file string) ([]byte, error) {
	s, e := os.Lstat(file)
	if e != nil {
		return nil, e
	}
	if !s.Mode().IsRegular() || s.Mode().Perm()&0077 != 0 || !owned(s) || s.Size() > 8<<20 {
		return nil, errors.New("本机设置文件的权限或类型异常，请检查文件所有者和权限 0600")
	}
	return os.ReadFile(file)
}
func (p paths) configFile() string { return filepath.Join(p.Config, "settings.json") }
func (p paths) keyFile() string    { return filepath.Join(p.Data, "probe.key") }
func (p paths) load() (c Config, err error) {
	b, e := privateRead(p.configFile())
	if errors.Is(e, os.ErrNotExist) {
		exe, _ := os.Executable()
		c = firstConfig(exe, p)
		return c, p.save(c)
	}
	if e != nil {
		return c, e
	}
	if e = json.Unmarshal(b, &c); e != nil {
		return c, errors.New("设置损坏，已保留原文件 " + p.configFile())
	}
	return c, c.validate()
}
func (p paths) save(c Config) error {
	if e := c.validate(); e != nil {
		return e
	}
	b, e := json.MarshalIndent(c, "", "  ")
	if e != nil {
		return e
	}
	if len(b) > 8<<20 {
		return errors.New("设置文件过大")
	}
	return atomicWrite(p.configFile(), append(b, '\n'))
}
func (p paths) loadKey(relay string) (string, error) {
	b, e := privateRead(p.keyFile())
	if errors.Is(e, os.ErrNotExist) {
		return "", nil
	}
	if e != nil {
		return "", e
	}
	record := strings.TrimSuffix(string(b), "\n")
	clear(b)
	if probe.ValidKey(record) {
		return "", errors.New("旧版口令未绑定中继。请确认中继地址后在本机重新输入一次口令")
	}
	stored, k, ok := strings.Cut(record, "\n")
	if !ok {
		return "", errors.New("请替换或清除无效口令文件")
	}
	if relay == "" || stored != relay {
		return "", nil
	}
	if !probe.ValidKey(k) {
		return "", errors.New("已保存的口令格式无效，请在设置中替换或清除")
	}
	return k, nil
}
func (p paths) storeKey(relay, k string) error {
	if k == "" {
		e := os.Remove(p.keyFile())
		if errors.Is(e, os.ErrNotExist) {
			return nil
		}
		return e
	}
	if !probe.ValidKey(k) {
		return errors.New("请输入 64 位小写十六进制口令")
	}
	canonical, e := probe.RelayOrigin(relay)
	if e != nil || relay != canonical {
		return errors.New("保存口令前请先填写中继地址")
	}
	return atomicWrite(p.keyFile(), []byte(relay+"\n"+k+"\n"))
}
