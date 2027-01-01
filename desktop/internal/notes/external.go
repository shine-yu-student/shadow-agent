package notes

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"shadow.local/agent/internal/desk"
)

// Only explicitly selected roots are eligible. The switch is a separate,
// one-session grant and cannot be set over the wire.
type externalKey struct{}

func WithExternal(ctx context.Context) context.Context {
	return context.WithValue(ctx, externalKey{}, true)
}
func externalEnabled(ctx context.Context) bool {
	v, _ := ctx.Value(externalKey{}).(bool)
	return v
}

func privatePart(p string) bool {
	p = strings.ToLower(p)
	if excluded(p) {
		return true
	}
	for _, fragment := range []string{"password", "passwd", "private", "token", "keyring", "cookie", "sudoers", "id_ed25519", "id_ecdsa", "access_key", "apikey", "api_key", "auth.log", "kubeconfig", "wpa_supplicant", "wireguard", "system-connections"} {
		if strings.Contains(p, fragment) {
			return true
		}
	}
	switch p {
	case "ssh", "ssl", "shadow", "shadow-", "gshadow", "gnupg", "security", "pam.d", "audit", "secrets", "keyrings", "credentials", "pki":
		return true
	}
	return false
}
func CheckExternal(root *os.Root) error {
	if root.Name() == "/etc" {
		return nil
	}
	if err := checkRoot(root); err != nil {
		return err
	}
	p, e := filepath.EvalSymlinks(root.Name())
	if e != nil {
		return e
	}
	for _, deny := range []string{"/proc", "/sys", "/dev", "/run", "/root", "/boot"} {
		if p == deny || strings.HasPrefix(p, deny+"/") {
			return errors.New("请选择普通配置目录或日志目录")
		}
	}
	for _, part := range strings.Split(filepath.ToSlash(p), "/") {
		if part == ".config" {
			continue
		}
		if privatePart(part) {
			return errors.New("外部目录不支持隐藏或敏感路径")
		}
	}
	return nil
}
func (w *Workspace) externalName(name string) bool {
	if w.etcOnly {
		switch name {
		case "hosts", "hostname", "locale.gen", "locale.conf", "vconsole.conf", "resolv.conf", "fstab", "os-release", "pacman.conf", "mkinitcpio.conf":
			return true
		}
		return false
	}
	if !projectPath("project/" + name) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if privatePart(part) {
			return false
		}
	}
	n := strings.ToLower(path.Base(name))
	switch n {
	case "os-release", "hosts", "hostname", "locale.gen", "vconsole.conf", "resolv.conf", "fstab":
		return true
	}
	switch path.Ext(n) {
	case ".log", ".conf", ".config", ".service", ".socket", ".timer", ".mount", ".target", ".rules", ".properties", ".list", ".network", ".link", ".desktop", ".cfg", ".preset", ".ini", ".md", ".txt", ".json", ".yaml", ".yml", ".toml", ".xml", ".csv":
		return true
	}
	return sourceText(n)
}

// No temp files are created in external directories. Snapshots are taken on
// demand, with consistent pages even if a log is subsequently appended to.
const maxExternal = 8 << 20

func (w *Workspace) refreshExternal(ctx context.Context) error {
	docs := map[string]string{}
	err := fs.WalkDir(w.root.FS(), ".", func(name string, d fs.DirEntry, e error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if name == "." {
			return e
		}
		if e != nil {
			return nil
		}
		if d.IsDir() {
			if w.etcOnly || privatePart(d.Name()) || !projectPath("project/"+name) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !w.externalName(name) {
			return nil
		}
		info, err := d.Info()
		if err == nil && info.Mode().IsRegular() && singleLink(info) && info.Size() <= maxExternal && info.Mode().Perm()&0444 != 0 {
			docs[name] = ""
		}
		return nil
	})
	if err == nil {
		w.docs = docs
	}
	return err
}
func (w *Workspace) externalAction(ctx context.Context, a Action) Outcome {
	if a.Tool == "run" && a.Preset == "scope" {
		return w.scope()
	}
	if a.Tool == "list" {
		if a.Offset == 0 && w.refreshExternal(ctx) != nil {
			return fail("io_error")
		}
		return w.listProject(a)
	}
	if a.Tool != "read" || !strings.HasPrefix(a.File, "project/") {
		return fail("denied")
	}
	name := strings.TrimPrefix(a.File, "project/")
	if !w.externalName(name) {
		return fail("denied")
	}
	if a.Offset == 0 {
		w.abort()
		if w.parents(name, false) != nil {
			return fail("not_shared")
		}
		f, st, e := desk.OpenRegular(w.root, name)
		if e != nil {
			return fail("not_shared")
		}
		defer f.Close()
		if !singleLink(st) || st.Size() > maxExternal {
			return fail("denied")
		}
		data, e := io.ReadAll(io.LimitReader(f, maxExternal+1))
		if e != nil || len(data) > maxExternal {
			return fail("io_error")
		}
		end, e := w.root.Lstat(name)
		if e != nil || !sameMedia(st, end) || int64(len(data)) != st.Size() || w.parents(name, false) != nil {
			return fail("conflict")
		}
		body := string(data)
		if !TextOK(body) {
			return fail("denied")
		}
		w.active = &transfer{tool: "read", file: name, listing: body, rev: sum(body)}
	}
	t := w.active
	if t == nil || t.tool != "read" || t.file != name || a.Offset != t.offset {
		return fail("conflict")
	}
	n := min(Frame, len(t.listing))
	for n < len(t.listing) && !utf8.RuneStart(t.listing[n]) {
		n--
	}
	body := t.listing[:n]
	t.listing = t.listing[n:]
	t.offset += int64(n)
	return Outcome{Code: "ok", Exit: -1, Output: body, Rev: t.rev, More: t.listing != ""}
}
