package notes

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"hash"
	"os"
	"path"
	"strings"
	"unicode"
)

// Receipt permission is independent from project access and media listing.
type receiveKey struct{}

func WithReceivers(ctx context.Context, roots ...*os.Root) context.Context {
	allowed := make(map[*os.Root]bool)
	for _, r := range roots {
		allowed[r] = true
	}
	return context.WithValue(ctx, receiveKey{}, allowed)
}
func receives(ctx context.Context, r *os.Root) bool {
	allowed, _ := ctx.Value(receiveKey{}).(map[*os.Root]bool)
	return allowed[r]
}
func uploadName(name string) bool {
	if !TextOK(name) || len(name) > 1024 || strings.ContainsAny(name, "\\:\t\r\n") || strings.HasPrefix(name, "@") {
		return false
	}
	if strings.IndexFunc(name, func(c rune) bool { return unicode.Is(unicode.Cf, c) || unicode.IsControl(c) }) >= 0 {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || len(part) > 255 || part != strings.TrimSpace(part) || strings.HasSuffix(part, ".") || strings.HasPrefix(part, ".") || strings.HasPrefix(strings.ToLower(part), "shadow-backup-") || regexpShadowSession.MatchString(strings.ToLower(part)) {
			return false
		}
	}
	ext := strings.ToLower(path.Ext(name))
	return mediaKind(name) != "" && ext != ".ts"
}

func (a Action) validPut() bool {
	if !uploadName(a.File) || a.Preset != "" || !isHex(a.Base, 32) || a.Offset%MediaFrame != 0 || len(a.Text) == 0 || len(a.Text) > MediaFrame*4/3 {
		return false
	}
	b, e := base64.StdEncoding.Strict().DecodeString(a.Text)
	return e == nil && len(b) > 0 && (!a.More || len(b) == MediaFrame) && base64.StdEncoding.EncodeToString(b) == a.Text
}

type upload struct {
	prior                 os.FileInfo
	id, name, base, stage string
	dir                   *os.Root
	file                  *os.File
	offset                int64
	hash                  hash.Hash
}

func (s *workset) clearUpload() {
	u := s.incoming
	if u == nil {
		return
	}
	u.file.Close()
	_ = u.dir.Remove(u.stage)
	u.dir.Close()
	s.incoming = nil
}

// Walk one pinned directory at a time; never follow a symlink for a component.
func receiveDir(root *os.Root, name string, create bool) (*os.Root, error) {
	dir, e := root.OpenRoot(".")
	if e != nil {
		return nil, e
	}
	parts := strings.Split(name, "/")
	for _, p := range parts[:len(parts)-1] {
		st, err := dir.Lstat(p)
		if create && errors.Is(err, os.ErrNotExist) {
			if err = dir.Mkdir(p, 0700); err == nil {
				st, err = dir.Lstat(p)
			}
		}
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			dir.Close()
			return nil, os.ErrInvalid
		}
		sub, err := dir.OpenRoot(p)
		dir.Close()
		if err != nil {
			return nil, err
		}
		after, err := sub.Stat(".")
		if err != nil || !os.SameFile(st, after) {
			sub.Close()
			return nil, os.ErrInvalid
		}
		dir = sub
	}
	return dir, nil
}

func (s *workset) put(ctx context.Context, req Action) (out Outcome) {
	defer func() {
		if !out.More {
			s.clearUpload()
		}
	}()
	id, a := req.split()
	if id == "" {
		if len(s.roots) != 1 {
			return fail("denied")
		}
		id = "r1"
	}
	r := s.byID[id]
	if r == nil || r.receive == nil {
		return fail("denied")
	}
	name := path.Base(a.File)
	if a.Offset == 0 {
		s.clearUpload()
		parent, e := receiveDir(r.receive, a.File, true)
		if e != nil {
			return fail("denied")
		}
		if _, e = parent.Lstat(name); !errors.Is(e, os.ErrNotExist) {
			parent.Close()
			return fail("conflict")
		}
		stage := ".shadow-receive-" + nonce(16)
		f, e := parent.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if e != nil {
			parent.Close()
			return fail("io_error")
		}
		s.incoming = &upload{id: id, name: a.File, base: a.Base, stage: stage, dir: parent, file: f, hash: sha256.New()}
	}
	u := s.incoming
	if u == nil || u.id != id || u.name != a.File || u.base != a.Base || u.offset != a.Offset {
		return fail("conflict")
	}
	b, e := base64.StdEncoding.Strict().DecodeString(a.Text)
	if e != nil {
		return fail("denied")
	}
	if u.prior != nil {
		st, e := u.file.Stat()
		if e != nil || !sameMedia(u.prior, st) {
			return fail("conflict")
		}
	}
	if n, e := u.file.Write(b); e != nil || n != len(b) {
		return fail("io_error")
	}
	u.hash.Write(b)
	u.offset += int64(len(b))
	if a.Offset == 0 && !mediaHeader(u.file, name) {
		return fail("denied")
	}
	if ctx.Err() != nil {
		return fail("stopped")
	}
	if a.More {
		u.prior, e = u.file.Stat()
		if e != nil || u.prior.Size() != u.offset || !singleLink(u.prior) {
			return fail("conflict")
		}
		return Outcome{Code: "ok", Exit: -1, More: true}
	}
	if hex.EncodeToString(u.hash.Sum(nil)) != a.Base {
		return fail("conflict")
	}
	if u.file.Sync() != nil {
		return fail("io_error")
	}
	// Confirm the destination still names the originally selected directory.
	end, e := receiveDir(r.receive, a.File, false)
	if e != nil {
		return fail("conflict")
	}
	defer end.Close()
	old, e1 := u.dir.Stat(".")
	now, e2 := end.Stat(".")
	file, e3 := u.file.Stat()
	st, e4 := end.Lstat(u.stage)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || !os.SameFile(old, now) || !os.SameFile(st, file) || !singleLink(st) || st.Size() != u.offset {
		return fail("conflict")
	}
	if ctx.Err() != nil {
		return fail("stopped")
	}
	// Same-directory link publishes atomically, without replacing any existing entry.
	if e := u.dir.Link(u.stage, name); e != nil {
		if errors.Is(e, os.ErrExist) {
			return fail("conflict")
		}
		return fail("io_error")
	}
	return Outcome{Code: "ok", Exit: -1, Rev: a.Base}
}
