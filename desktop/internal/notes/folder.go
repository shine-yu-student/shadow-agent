package notes

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"shadow.local/agent/internal/desk"
)

// Only the local GTK session can add this grant. No wire command enables it.
type mediaFolderKey struct{}

func WithMediaFolder(ctx context.Context) context.Context {
	return context.WithValue(ctx, mediaFolderKey{}, true)
}

// Check container signatures as well as the extension. In particular .ts
// may be TypeScript. Never invoke a decoder just to enumerate a folder.
func mediaHeader(f *os.File, name string) bool {
	var b [600]byte
	n, _ := f.ReadAt(b[:], 0)
	if n < 12 {
		return false
	}
	h := string(b[:n])
	switch strings.ToLower(path.Ext(name)) {
	case ".png":
		return h[:8] == "\x89PNG\r\n\x1a\n"
	case ".jpg", ".jpeg":
		return h[:3] == "\xff\xd8\xff"
	case ".gif":
		return h[:6] == "GIF87a" || h[:6] == "GIF89a"
	case ".bmp":
		return h[:2] == "BM" && n >= 26 && h[6:10] == "\x00\x00\x00\x00"
	case ".tif", ".tiff":
		return h[:4] == "II*\x00" || h[:4] == "MM\x00*" || h[:4] == "II+\x00" || h[:4] == "MM\x00+"
	case ".jxl":
		return h[:2] == "\xff\x0a" || h[4:8] == "JXL "
	case ".webp":
		return h[:4] == "RIFF" && h[8:12] == "WEBP"
	case ".wav":
		return (h[:4] == "RIFF" || h[:4] == "RF64" || h[:4] == "RIFX") && h[8:12] == "WAVE"
	case ".avi":
		return h[:4] == "RIFF" && h[8:12] == "AVI "
	case ".flac":
		return h[:4] == "fLaC" || h[:3] == "ID3"
	case ".aac", ".mp3":
		return h[:3] == "ID3" || b[0] == 255 && b[1]&0xe0 == 0xe0
	case ".aif", ".aiff":
		return h[:4] == "FORM" && (h[8:12] == "AIFF" || h[8:12] == "AIFC")
	case ".ogg", ".oga", ".ogv", ".opus":
		return h[:4] == "OggS"
	case ".mkv", ".mka", ".webm", ".weba":
		return h[:4] == "\x1a\x45\xdf\xa3"
	case ".ts", ".m2ts", ".mts":
		return n >= 377 && b[0] == 71 && b[188] == 71 && b[376] == 71 || n >= 389 && b[4] == 71 && b[196] == 71 && b[388] == 71
	case ".mpg", ".mpeg":
		return h[:4] == "\x00\x00\x01\xba" || h[:4] == "\x00\x00\x01\xb3"
	case ".flv":
		return h[:4] == "FLV\x01"
	case ".wmv", ".wma":
		return h[:8] == "\x30\x26\xb2\x75\x8e\x66\xcf\x11"
	case ".mp4", ".mov", ".m4v", ".m4a", ".alac", ".3gp", ".3g2", ".avif", ".heic", ".heif":
		return h[4:8] == "ftyp" || h[4:8] == "moov" || h[4:8] == "mdat" || h[4:8] == "wide"
	}
	return false
}

func sameMedia(a, b os.FileInfo) bool {
	return singleLink(b) && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && sameChangeTime(a, b)
}
func openListed(root *os.Root, item *Media) (*Media, error) {
	guard := Workspace{root: root}
	if guard.parents(item.Name, false) != nil {
		return nil, desk.ErrConflict
	}
	f, st, e := desk.OpenRegular(root, item.Name)
	if e != nil {
		return nil, e
	}
	m := *item
	m.f = f
	if !sameMedia(item.st, st) || !mediaHeader(f, item.Name) || !m.unchanged() {
		f.Close()
		return nil, desk.ErrConflict
	}
	return &m, nil
}

// Keep metadata, not open descriptors or file contents. Unchanged entries
// retain their random session IDs. Disappeared entries are dropped on refresh.
func (w *Workspace) scanMedia(ctx context.Context) ([]*Media, error) {
	items := append([]*Media{}, w.media...)
	if w.folder == nil {
		return items, nil
	}
	previous := make(map[string]*Media, len(w.catalog))
	for _, m := range w.catalog {
		previous[m.Name] = m
	}
	catalog := make(map[string]*Media)
	err := fs.WalkDir(w.folder.FS(), ".", func(rel string, d fs.DirEntry, e error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e != nil {
			if rel == "." {
				return e
			}
			return nil
		}
		if rel == "." {
			return nil
		}
		name := d.Name()
		lower := strings.ToLower(name)
		if !TextOK(name) || strings.ContainsAny(name, "\r\n\t") || strings.HasPrefix(name, ".") || strings.HasPrefix(lower, "shadow-backup-") || regexpShadowSession.MatchString(lower) || d.IsDir() && (lower == "node_modules" || lower == "__pycache__") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		kind := mediaKind(name)
		if kind == "" || !d.Type().IsRegular() {
			return nil
		}
		st, e := d.Info()
		if e != nil || !st.Mode().IsRegular() || st.Size() == 0 || !singleLink(st) {
			return nil
		}
		m := &Media{Name: rel, Bytes: st.Size(), Kind: kind, st: st}
		if old := previous[rel]; old != nil && sameMedia(old.st, st) {
			m.ID = old.ID
		} else {
			opened, e := openListed(w.folder, m)
			if e != nil {
				return nil
			}
			opened.Close()
			var id [12]byte
			rand.Read(id[:])
			m.ID = "d" + hex.EncodeToString(id[:])
		}
		catalog[m.ID] = m
		items = append(items, m)
		return nil
	})
	if err != nil {
		return nil, err
	}
	w.catalog = catalog
	return items, nil
}

func (w *Workspace) mediaList(ctx context.Context, a Action) Outcome {
	if a.Offset == 0 {
		w.abort()
		items, e := w.scanMedia(ctx)
		if ctx.Err() != nil {
			return fail("stopped")
		}
		if e != nil {
			return fail("io_error")
		}
		b, e := json.Marshal(items)
		if e != nil {
			return fail("io_error")
		}
		body := string(b)
		w.active = &transfer{tool: "run", preset: "media", listing: body, rev: sum(body)}
	}
	t := w.active
	if t == nil || t.tool != "run" || t.preset != "media" || t.offset != a.Offset {
		return fail("conflict")
	}
	n := min(Frame, len(t.listing))
	for n < len(t.listing) && !utf8.RuneStart(t.listing[n]) {
		n--
	}
	page := t.listing[:n]
	t.listing = t.listing[n:]
	t.offset += int64(n)
	return Outcome{Code: "ok", Exit: 0, Output: page, Rev: t.rev, More: t.listing != ""}
}
