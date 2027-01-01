package notes

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const MediaFrame = 384 * 1024

var mediaID = regexp.MustCompile(`^(m[1-9][0-9]?|d[0-9a-f]{24})$`)

type Media struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Bytes  int64  `json:"bytes"`
	Digest string `json:"sha256"`
	f      *os.File
	st     os.FileInfo
}

func (m *Media) Close() { m.f.Close() }
func (m *Media) unchanged() bool {
	s, err := m.f.Stat()
	return err == nil && (!strings.HasPrefix(m.ID, "d") || sameMedia(m.st, s)) && s.Size() == m.Bytes && s.ModTime().Equal(m.st.ModTime()) && os.SameFile(s, m.st)
}
func OpenMedia(ctx context.Context, path string, idx int) (*Media, error) {
	name := filepath.Base(path)
	if idx < 1 || idx > 64 || !TextOK(name) || strings.ContainsAny(name, "\t\n\r") || strings.HasPrefix(name, ".") {
		return nil, errors.New("请选用常规媒体文件，每次最多 64 个")
	}
	kind := mediaKind(name)
	if kind == "" {
		return nil, errors.New("不支持这种媒体扩展名")
	}
	before, e := os.Lstat(path)
	if e != nil || !before.Mode().IsRegular() || before.Size() == 0 {
		return nil, errors.New("请选择非空普通媒体文件")
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	m := &Media{ID: fmt.Sprintf("m%d", idx), Name: name, Kind: kind, Bytes: before.Size(), st: before, f: f}
	if !m.unchanged() {
		f.Close()
		return nil, errors.New("文件已变化")
	}
	h := sha256.New()
	buf := make([]byte, 256*1024)
	var n int64
	for n < m.Bytes {
		if ctx.Err() != nil {
			f.Close()
			return nil, ctx.Err()
		}
		count, err := f.ReadAt(buf[:min(int64(len(buf)), m.Bytes-n)], n)
		if err != nil {
			f.Close()
			return nil, err
		}
		h.Write(buf[:count])
		n += int64(count)
	}
	if !m.unchanged() {
		f.Close()
		return nil, errors.New("媒体已变化，请重新选择")
	}
	m.Digest = fmt.Sprintf("%x", h.Sum(nil))
	return m, nil
}
func (a Action) validMedia() bool {
	if !mediaID.MatchString(a.File) {
		return false
	}
	switch a.Preset {
	case "info", "checksum":
		return a.Offset == 0 && strings.HasPrefix(a.File, "d")
	case "raw":
		return a.Offset%MediaFrame == 0
	case "frame", "audio":
		return a.Offset <= 7*24*3600*1000
	}
	return false
}
func (w *Workspace) mediaResult(ctx context.Context, a Action) Outcome {
	if a.Tool == "run" {
		return w.mediaList(ctx, a)
	}
	if strings.HasPrefix(a.File, "d") {
		item := w.catalog[a.File]
		if item == nil || w.folder == nil {
			return fail("not_shared")
		}
		if a.Preset == "checksum" {
			if w.completedID != a.File {
				return fail("conflict")
			}
			return mediaBytes(w.completedSum, false)
		}
		m, err := openListed(w.folder, item)
		if err != nil {
			return fail("conflict")
		}
		defer m.Close()
		if a.Preset == "info" {
			b, err := json.Marshal(m)
			if err != nil {
				return fail("io_error")
			}
			return mediaBytes(b, false)
		}
		return w.readMedia(ctx, a, m, true)
	}
	var m *Media
	for _, item := range w.media {
		if item.ID == a.File {
			m = item
			break
		}
	}
	if m == nil {
		return fail("not_shared")
	}
	return w.readMedia(ctx, a, m, false)
}
func (w *Workspace) readMedia(ctx context.Context, a Action, m *Media, folder bool) Outcome {
	if !m.unchanged() {
		return fail("conflict")
	}
	var data []byte
	var more bool
	if a.Preset == "raw" {
		if a.Offset >= m.Bytes {
			return fail("denied")
		}
		data = make([]byte, min(int64(MediaFrame), m.Bytes-a.Offset))
		if n, e := m.f.ReadAt(data, a.Offset); e != nil || n != len(data) {
			return fail("io_error")
		}
		more = a.Offset+int64(len(data)) < m.Bytes
	} else {
		if (a.Preset == "frame" && m.Kind == "audio") || (a.Preset == "audio" && m.Kind == "image") {
			return fail("denied")
		}
		var e error
		data, e = previewMedia(ctx, m, a)
		if e != nil || len(data) == 0 || len(data) > MediaFrame {
			return fail("command_failed")
		}
	}
	if !m.unchanged() {
		return fail("conflict")
	}
	if folder && a.Preset == "raw" {
		if a.Offset == 0 {
			w.abort()
			w.completedID = ""
			w.active = &transfer{tool: "media", file: m.ID, hash: sha256.New()}
		}
		t := w.active
		if t == nil || t.tool != "media" || t.file != m.ID || t.offset != a.Offset {
			return fail("conflict")
		}
		t.hash.Write(data)
		t.offset += int64(len(data))
		if !more {
			w.completedID = m.ID
			w.completedSum = t.hash.Sum(nil)
		}
	}
	return mediaBytes(data, more)
}
func mediaBytes(data []byte, more bool) Outcome {
	return Outcome{Code: "ok", Exit: -1, Output: base64.StdEncoding.EncodeToString(data), Rev: fmt.Sprintf("%x", sha256.Sum256(data)), More: more}
}

func mediaKind(name string) string {
	var kind string
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".bmp", ".avif", ".heic", ".heif", ".tif", ".tiff", ".jxl":
		kind = "image"
	case ".wav", ".mp3", ".flac", ".m4a", ".opus", ".ogg", ".aac", ".wma", ".aiff", ".aif", ".oga", ".alac", ".mka", ".weba":
		kind = "audio"
	case ".mp4", ".mkv", ".webm", ".mov", ".avi", ".m4v", ".mpeg", ".mpg", ".ts", ".m2ts", ".flv", ".wmv", ".3gp", ".3g2", ".ogv", ".mts":
		kind = "video"
	default:
		return ""
	}
	return kind
}
