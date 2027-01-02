// Package desk implements local tools. It has no dependency on the network client.
package desk

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"shadow.local/agent/internal/diagnostic"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const Limit = 1 << 20
const Version = "Shadow Agent 0.22.0"

var ErrPreview = errors.New("文件较大，请使用共享副本")
var ErrConflict = errors.New("磁盘文件已变更。请先把草稿另存，再重新读取")

type Document struct {
	Name   string
	Body   string
	Exists bool
	digest [32]byte
	mode   fs.FileMode
}

func localName(s string) (string, error) {
	if s == "" || strings.ContainsAny(s, "\r\n\x00") || !filepath.IsLocal(s) || filepath.Clean(s) == "." {
		return "", errors.New("请填写工作目录内的相对文件名")
	}
	for _, v := range strings.Split(filepath.ToSlash(s), "/") {
		if v == ".." {
			return "", errors.New("文件名不能含有上级目录")
		}
	}
	return filepath.Clean(s), nil
}

// OpenRegular validates a locally selected name and rejects links, devices
// and replacements between inspection and open. It does not load the file.
func OpenRegular(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	path, err := localName(name)
	if err != nil {
		return nil, nil, err
	}
	info, err := root.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errors.New("只支持普通文件")
	}
	f, err := root.OpenFile(path, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return nil, nil, err
	}
	got, err := f.Stat()
	if err != nil || !got.Mode().IsRegular() || !os.SameFile(info, got) {
		f.Close()
		return nil, nil, ErrConflict
	}
	return f, got, nil
}
func validate(body string) error {
	if len(body) > Limit {
		return errors.New("文本超过 1 MiB")
	}
	if !utf8.ValidString(body) || strings.IndexByte(body, 0) >= 0 {
		return errors.New("只能编辑不含 NUL 的 UTF-8 文本")
	}
	return nil
}

// Read also represents a missing file as an unsaved document.
func Read(root *os.Root, name string) (Document, error) {
	path, err := localName(name)
	if err != nil {
		return Document{}, err
	}
	info, err := root.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Document{Name: path, mode: 0600}, nil
	}
	if err != nil {
		return Document{}, err
	}
	if !info.Mode().IsRegular() {
		return Document{}, errors.New("只支持普通文件，不打开目录、链接或设备")
	}
	if info.Size() > Limit {
		return Document{Name: path, Exists: true}, ErrPreview
	}
	f, err := root.OpenFile(path, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return Document{}, err
	}
	defer f.Close()
	got, err := f.Stat()
	if err != nil {
		return Document{}, err
	}
	if !got.Mode().IsRegular() || !os.SameFile(info, got) {
		return Document{}, ErrConflict
	}
	data, err := io.ReadAll(io.LimitReader(f, Limit+1))
	if err != nil {
		return Document{}, err
	}
	body := string(data)
	if err = validate(body); err != nil {
		return Document{}, err
	}
	return Document{Name: path, Body: body, Exists: true, digest: sha256.Sum256(data), mode: got.Mode().Perm()}, nil
}
func randomName() string {
	var id [12]byte
	rand.Read(id[:])
	return fmt.Sprintf(".shadow-%x", id)
}

// Save stages in the same directory. An unseen destination is never overwritten.
func Save(root *os.Root, old Document, body string) (Document, error) {
	if err := validate(body); err != nil {
		return Document{}, err
	}
	name, err := localName(old.Name)
	if err != nil {
		return Document{}, err
	}
	tmp := filepath.Join(filepath.Dir(name), randomName()+".tmp")
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return Document{}, err
	}
	defer root.Remove(tmp)
	_, err = f.WriteString(body)
	if err == nil && old.Exists {
		err = f.Chmod(old.mode)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return Document{}, err
	}
	if closeErr != nil {
		return Document{}, closeErr
	}
	current, err := Read(root, name)
	if err != nil {
		return Document{}, err
	}
	if old.Exists != current.Exists || old.digest != current.digest || old.mode != current.mode {
		return Document{}, ErrConflict
	}
	if old.Exists {
		err = root.Rename(tmp, name)
	} else {
		// Use an atomic, no-replace link. Fall back to exclusive creation on FAT.
		err = root.Link(tmp, name)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			var out *os.File
			out, err = root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err == nil {
				_, err = out.WriteString(body)
				if err == nil {
					err = out.Sync()
				}
				ce := out.Close()
				if err == nil {
					err = ce
				}
			}
		}
	}
	if err != nil {
		return Document{}, err
	}
	return Read(root, name)
}
func List(root *os.Root, name string) ([]string, error) {
	if name == "" {
		name = "."
	}
	if name != "." {
		v, err := localName(name)
		if err != nil {
			return nil, err
		}
		name = v
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	f, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(301)
	if err != nil && err != io.EOF {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.Type()&os.ModeSymlink != 0 {
			continue
		}
		n := e.Name()
		if strings.HasPrefix(n, ".partial-") && len(n) == len(".partial-")+32 {
			continue
		}
		if strings.ContainsAny(n, "\r\n") || !utf8.ValidString(n) {
			continue
		}
		if e.IsDir() {
			n += "/"
		}
		names = append(names, n)
	}
	sort.Strings(names)

	return names, nil
}

// Measure performs only fixed operations on a fresh temporary directory.
// Even when an operation fails, the cleanup step is measured separately.
func Measure(ctx context.Context, root *os.Root, progress func(int, diagnostic.Receipt)) (r diagnostic.Receipt, err error) {
	const file = "check.txt"
	const sample = "Shadow Agent · 本机读写验证\n"
	sub := randomName()
	created, staged := false, false
	var dir *os.Root
	stage := func(index int, fn func() error) error {
		start := time.Now()
		e := fn()
		r.Record(index, start, e)
		if progress != nil {
			progress(index, r)
		}
		return e
	}
	defer func() {
		if !created {
			return
		}
		ce := stage(diagnostic.Cleanup, func() error {
			var remove, closeErr error
			if dir != nil {
				if staged {
					remove = dir.Remove(file)
					if errors.Is(remove, fs.ErrNotExist) {
						remove = nil
					}
				}
				closeErr = dir.Close()
			}
			return errors.Join(remove, closeErr, root.Remove(sub))
		})
		err = errors.Join(err, ce)
	}()
	err = stage(diagnostic.Write, func() error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if e := root.Mkdir(sub, 0700); e != nil {
			return e
		}
		created = true
		var e error
		dir, e = root.OpenRoot(sub)
		if e != nil {
			return e
		}
		// Create exclusively, never remove a preexisting file.
		f, e := dir.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if e != nil {
			return e
		}
		staged = true
		_, e = f.WriteString(sample)
		if e == nil {
			e = f.Sync()
		}
		return errors.Join(e, f.Close())
	})
	if err != nil {
		return
	}
	err = stage(diagnostic.Read, func() error {
		if e := ctx.Err(); e != nil {
			return e
		}
		got, e := Read(dir, file)
		if e != nil {
			return e
		}
		if !got.Exists || got.Body != sample {
			return errors.New("读回内容不符")
		}
		return nil
	})
	if err != nil {
		return
	}
	err = stage(diagnostic.Version, func() error {
		if e := ctx.Err(); e != nil {
			return e
		}
		exe, e := os.Executable()
		if e != nil {
			return e
		}
		result := Run(ctx, filepath.Join(root.Name(), sub), []string{exe, "--version"})
		if result.Err != nil {
			return result.Err
		}
		if strings.TrimSpace(result.Text) != Version {
			return errors.New("版本命令输出不符")
		}
		return nil
	})
	return
}
