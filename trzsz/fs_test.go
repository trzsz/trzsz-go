/*
MIT License

Copyright (c) 2022-2026 The Trzsz Authors.

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
*/

package trzsz

import (
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Compile-time checks: *os.File satisfies File, and osFileSystem satisfies FileSystem.
var (
	_ File       = (*os.File)(nil)
	_ FileSystem = osFileSystem{}
	_ FileSystem = (*memoryFS)(nil)
	_ File       = (*memoryFile)(nil)
)

// recordingFS wraps another FileSystem and records every method call.
type recordingFS struct {
	inner FileSystem
	mu    sync.Mutex
	calls []string
}

func newRecordingFS(inner FileSystem) *recordingFS {
	return &recordingFS{inner: inner}
}

func mustCreateFile(t *testing.T, fsys FileSystem, name string) {
	t.Helper()
	file, err := fsys.OpenFile(name, os.O_RDWR|os.O_CREATE, 0644)
	require.NoError(t, err)
	require.NoError(t, file.Close())
}

func (r *recordingFS) record(op string) {
	r.mu.Lock()
	r.calls = append(r.calls, op)
	r.mu.Unlock()
}

func (r *recordingFS) Calls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.calls))
	copy(out, r.calls)
	return out
}

func (r *recordingFS) Contains(op string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, call := range r.calls {
		if call == op {
			return true
		}
	}
	return false
}

func (r *recordingFS) Stat(name string) (os.FileInfo, error) {
	r.record("Stat")
	return r.inner.Stat(name)
}

func (r *recordingFS) Lstat(name string) (os.FileInfo, error) {
	r.record("Lstat")
	return r.inner.Lstat(name)
}

func (r *recordingFS) Open(name string) (File, error) {
	r.record("Open")
	f, err := r.inner.Open(name)
	if err != nil {
		return nil, err
	}
	return &recordingFile{rec: r, file: f}, nil
}

func (r *recordingFS) OpenFile(name string, flag int, perm os.FileMode) (File, error) {
	r.record("OpenFile")
	f, err := r.inner.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &recordingFile{rec: r, file: f}, nil
}

func (r *recordingFS) Mkdir(name string, perm os.FileMode) error {
	r.record("Mkdir")
	return r.inner.Mkdir(name, perm)
}

func (r *recordingFS) Remove(name string) error {
	r.record("Remove")
	return r.inner.Remove(name)
}

func (r *recordingFS) RemoveAll(path string) error {
	r.record("RemoveAll")
	return r.inner.RemoveAll(path)
}

func (r *recordingFS) Chmod(name string, mode os.FileMode) error {
	r.record("Chmod")
	return r.inner.Chmod(name, mode)
}

func (r *recordingFS) EvalSymlinks(path string) (string, error) {
	r.record("EvalSymlinks")
	return r.inner.EvalSymlinks(path)
}

func (r *recordingFS) CreateTemp(dir, pattern string) (File, error) {
	r.record("CreateTemp")
	f, err := r.inner.CreateTemp(dir, pattern)
	if err != nil {
		return nil, err
	}
	return &recordingFile{rec: r, file: f}, nil
}

// recordingFile records operations performed through a File returned by the FS.
type recordingFile struct {
	rec  *recordingFS
	file File
}

func (f *recordingFile) Read(p []byte) (int, error)  { return f.file.Read(p) }
func (f *recordingFile) Write(p []byte) (int, error) { return f.file.Write(p) }
func (f *recordingFile) Close() error                { return f.file.Close() }
func (f *recordingFile) Seek(offset int64, whence int) (int64, error) {
	return f.file.Seek(offset, whence)
}
func (f *recordingFile) Truncate(size int64) error { return f.file.Truncate(size) }
func (f *recordingFile) Stat() (os.FileInfo, error) {
	return f.file.Stat()
}
func (f *recordingFile) Readdir(n int) ([]os.FileInfo, error) {
	f.rec.record("Readdir")
	return f.file.Readdir(n)
}
func (f *recordingFile) Name() string { return f.file.Name() }
func (f *recordingFile) Sync() error {
	return f.file.Sync()
}

// memoryFileInfo is an os.FileInfo backed by the in-memory FS.
type memoryFileInfo struct {
	name    string
	size    int64
	mode    os.FileMode
	dir     bool
	modTime time.Time
}

func (i *memoryFileInfo) Name() string { return i.name }
func (i *memoryFileInfo) Size() int64  { return i.size }
func (i *memoryFileInfo) Mode() os.FileMode {
	if i.dir {
		return i.mode | os.ModeDir
	}
	return i.mode
}
func (i *memoryFileInfo) ModTime() time.Time { return i.modTime }
func (i *memoryFileInfo) IsDir() bool        { return i.dir }
func (i *memoryFileInfo) Sys() any           { return nil }

type memoryNode struct {
	dir      bool
	mode     os.FileMode
	data     []byte
	children map[string]*memoryNode
	modTime  time.Time
}

// memoryFS is a self-contained in-memory FileSystem for unit tests. Paths are
// rooted at a real-shaped absolute path (t.TempDir()) but never touch disk.
type memoryFS struct {
	mu    sync.Mutex
	root  string
	rootN *memoryNode
	seq   int
}

func newMemoryFS(root string) *memoryFS {
	return &memoryFS{
		root: filepath.Clean(root),
		rootN: &memoryNode{
			dir:      true,
			mode:     0755,
			children: map[string]*memoryNode{},
			modTime:  time.Now(),
		},
	}
}

func (m *memoryFS) notExist(op, name string) error {
	return &iofs.PathError{Op: op, Path: name, Err: os.ErrNotExist}
}

// resolve walks name and returns the parent directory, base name and the node
// if it already exists. err is os.ErrNotExist when the final component is absent.
func (m *memoryFS) resolve(name string) (parent *memoryNode, base string, node *memoryNode, err error) {
	name = filepath.Clean(name)
	if name == m.root {
		return nil, "", m.rootN, nil
	}
	rel := strings.TrimPrefix(name, m.root+string(filepath.Separator))
	parts := strings.Split(rel, string(filepath.Separator))
	cur := m.rootN
	for i, p := range parts {
		if !cur.dir {
			return cur, p, nil, m.notExist("stat", name)
		}
		next, ok := cur.children[p]
		if !ok {
			return cur, p, nil, m.notExist("stat", name)
		}
		if i == len(parts)-1 {
			return cur, p, next, nil
		}
		cur = next
	}
	return nil, "", nil, m.notExist("stat", name)
}

func (m *memoryFS) info(name string, n *memoryNode) os.FileInfo {
	base := filepath.Base(name)
	if name == m.root {
		base = filepath.Base(m.root)
	}
	return &memoryFileInfo{
		name:    base,
		size:    int64(len(n.data)),
		mode:    n.mode,
		dir:     n.dir,
		modTime: n.modTime,
	}
}

func (m *memoryFS) Stat(name string) (os.FileInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, _, n, err := m.resolve(name)
	if err != nil {
		return nil, err
	}
	return m.info(name, n), nil
}

func (m *memoryFS) Lstat(name string) (os.FileInfo, error) {
	return m.Stat(name)
}

func (m *memoryFS) Open(name string) (File, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, base, n, err := m.resolve(name)
	if err != nil {
		return nil, err
	}
	if name == m.root {
		base = filepath.Base(m.root)
	}
	return &memoryFile{fs: m, node: n, name: base, offset: 0}, nil
}

func (m *memoryFS) OpenFile(name string, flag int, perm os.FileMode) (File, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	parent, base, n, err := m.resolve(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if n != nil {
		if n.dir {
			return nil, &iofs.PathError{Op: "open", Path: name, Err: errors.New("is a directory")}
		}
		if flag&os.O_TRUNC != 0 {
			n.data = n.data[:0]
			n.modTime = time.Now()
		}
		f := &memoryFile{fs: m, node: n, name: base}
		if flag&os.O_APPEND != 0 {
			f.offset = int64(len(n.data))
		}
		return f, nil
	}
	if flag&os.O_CREATE == 0 {
		return nil, m.notExist("open", name)
	}
	if parent == nil || !parent.dir {
		return nil, m.notExist("open", name)
	}
	n = &memoryNode{mode: perm, children: map[string]*memoryNode{}, modTime: time.Now()}
	parent.children[base] = n
	return &memoryFile{fs: m, node: n, name: base}, nil
}

func (m *memoryFS) Mkdir(name string, perm os.FileMode) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	parent, base, n, err := m.resolve(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if n != nil {
		return &iofs.PathError{Op: "mkdir", Path: name, Err: os.ErrExist}
	}
	if parent == nil || !parent.dir {
		return m.notExist("mkdir", name)
	}
	parent.children[base] = &memoryNode{
		dir: true, mode: perm, children: map[string]*memoryNode{}, modTime: time.Now(),
	}
	return nil
}

func (m *memoryFS) MkdirAll(path string, perm os.FileMode) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	name := filepath.Clean(path)
	if name == m.root {
		return nil
	}
	rel := strings.TrimPrefix(name, m.root+string(filepath.Separator))
	cur := m.rootN
	parts := strings.Split(rel, string(filepath.Separator))
	for _, p := range parts {
		next, ok := cur.children[p]
		if !ok {
			next = &memoryNode{dir: true, mode: perm, children: map[string]*memoryNode{}, modTime: time.Now()}
			cur.children[p] = next
		} else if !next.dir {
			return &iofs.PathError{Op: "mkdir", Path: path, Err: os.ErrExist}
		}
		cur = next
	}
	return nil
}

func (m *memoryFS) Remove(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	parent, base, n, err := m.resolve(name)
	if err != nil {
		return err
	}
	if n.dir && len(n.children) > 0 {
		return &iofs.PathError{Op: "remove", Path: name, Err: errors.New("directory not empty")}
	}
	delete(parent.children, base)
	return nil
}

func (m *memoryFS) RemoveAll(path string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if filepath.Clean(path) == m.root {
		m.rootN.children = map[string]*memoryNode{}
		return nil
	}
	parent, base, _, err := m.resolve(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	delete(parent.children, base)
	return nil
}

func (m *memoryFS) Chmod(name string, mode os.FileMode) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, _, n, err := m.resolve(name)
	if err != nil {
		return err
	}
	n.mode = mode
	return nil
}

func (m *memoryFS) EvalSymlinks(path string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, _, n, err := m.resolve(path)
	if err != nil {
		return "", err
	}
	if n == nil {
		return "", m.notExist("eval", path)
	}
	return filepath.Clean(path), nil
}

func (m *memoryFS) CreateTemp(dir, pattern string) (File, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if dir == "" {
		dir = m.root
	}
	dir = filepath.Clean(dir)
	_, _, dirNode, err := m.resolve(dir)
	if err != nil || dirNode == nil || !dirNode.dir {
		return nil, m.notExist("mkdir", dir)
	}
	m.seq++
	name := fmt.Sprintf("%s%06d.log", strings.TrimSuffix(pattern, "*"), m.seq)
	if strings.Contains(pattern, "*") {
		name = strings.Replace(pattern, "*", fmt.Sprintf("%06d", m.seq), 1)
	} else if pattern == "" {
		name = fmt.Sprintf("tmp%06d", m.seq)
	}
	node := &memoryNode{mode: 0600, children: map[string]*memoryNode{}, modTime: time.Now()}
	dirNode.children[name] = node
	return &memoryFile{fs: m, node: node, name: name}, nil
}

// memoryFile is an in-memory File.
type memoryFile struct {
	fs     *memoryFS
	node   *memoryNode
	name   string
	offset int64
	closed bool
}

func (f *memoryFile) Read(p []byte) (int, error) {
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	if f.closed {
		return 0, os.ErrClosed
	}
	if f.offset >= int64(len(f.node.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.node.data[f.offset:])
	f.offset += int64(n)
	return n, nil
}

func (f *memoryFile) Write(p []byte) (int, error) {
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	if f.closed {
		return 0, os.ErrClosed
	}
	end := f.offset + int64(len(p))
	if end > int64(len(f.node.data)) {
		f.node.data = append(f.node.data, make([]byte, end-int64(len(f.node.data)))...)
	}
	copy(f.node.data[f.offset:], p)
	f.offset = end
	f.node.modTime = time.Now()
	return len(p), nil
}

func (f *memoryFile) Close() error {
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	f.closed = true
	return nil
}

func (f *memoryFile) Seek(offset int64, whence int) (int64, error) {
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	switch whence {
	case io.SeekStart:
		f.offset = offset
	case io.SeekCurrent:
		f.offset += offset
	case io.SeekEnd:
		f.offset = int64(len(f.node.data)) + offset
	default:
		return 0, fmt.Errorf("invalid whence: %d", whence)
	}
	if f.offset < 0 {
		return 0, fmt.Errorf("negative position")
	}
	return f.offset, nil
}

func (f *memoryFile) Truncate(size int64) error {
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	if size < 0 {
		return fmt.Errorf("negative size")
	}
	if size <= int64(len(f.node.data)) {
		f.node.data = f.node.data[:size]
	} else {
		f.node.data = append(f.node.data, make([]byte, size-int64(len(f.node.data)))...)
	}
	return nil
}

func (f *memoryFile) Stat() (os.FileInfo, error) {
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	return &memoryFileInfo{
		name:    f.name,
		size:    int64(len(f.node.data)),
		mode:    f.node.mode,
		dir:     f.node.dir,
		modTime: f.node.modTime,
	}, nil
}

func (f *memoryFile) Readdir(n int) ([]os.FileInfo, error) {
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	if !f.node.dir {
		return nil, errors.New("not a directory")
	}
	names := make([]string, 0, len(f.node.children))
	for name := range f.node.children {
		names = append(names, name)
	}
	sort.Strings(names)
	if n > 0 && len(names) > n {
		names = names[:n]
	}
	infos := make([]os.FileInfo, 0, len(names))
	for _, name := range names {
		node := f.node.children[name]
		infos = append(infos, &memoryFileInfo{
			name:    name,
			size:    int64(len(node.data)),
			mode:    node.mode,
			dir:     node.dir,
			modTime: node.modTime,
		})
	}
	return infos, nil
}

func (f *memoryFile) Name() string { return f.name }

func (f *memoryFile) Sync() error { return nil }

func TestOsFileSystemImplementsInterface(t *testing.T) {
	root := t.TempDir()
	fsys := osFileSystem{}

	// Mkdir + Chmod + Stat.
	dir := filepath.Join(root, "dir")
	require.NoError(t, fsys.Mkdir(dir, 0755))
	require.NoError(t, fsys.Chmod(dir, 0700))
	info, err := fsys.Stat(dir)
	require.NoError(t, err)
	assert.True(t, info.IsDir())
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0700), info.Mode().Perm())
	}

	// OpenFile / File interface round trip.
	path := filepath.Join(dir, "file.txt")
	file, err := fsys.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0644)
	require.NoError(t, err)
	_, err = file.Write([]byte("hello"))
	require.NoError(t, err)
	_, err = file.Seek(0, io.SeekStart)
	require.NoError(t, err)
	buf := make([]byte, 5)
	n, err := io.ReadFull(file, buf)
	require.NoError(t, err)
	assert.Equal(t, 5, n)
	assert.Equal(t, "hello", string(buf))
	_, err = file.Stat()
	require.NoError(t, err)
	require.NoError(t, file.Sync())
	require.NoError(t, file.Close())

	// Readdir.
	dirFile, err := fsys.Open(dir)
	require.NoError(t, err)
	entries, err := dirFile.Readdir(-1)
	require.NoError(t, err)
	require.NoError(t, dirFile.Close())
	require.Len(t, entries, 1)
	assert.Equal(t, "file.txt", entries[0].Name())

	// Remove + Lstat.
	require.NoError(t, fsys.Remove(path))
	_, err = fsys.Lstat(path)
	assert.True(t, os.IsNotExist(err))

	// RemoveAll.
	require.NoError(t, fsys.RemoveAll(dir))
	_, err = fsys.Stat(dir)
	assert.True(t, os.IsNotExist(err))

	// CreateTemp + EvalSymlinks.
	temp, err := fsys.CreateTemp(root, "trzsz_*.log")
	require.NoError(t, err)
	assert.Contains(t, filepath.Base(temp.Name()), "trzsz_")
	require.NoError(t, temp.Close())
	realRoot, err := fsys.EvalSymlinks(root)
	require.NoError(t, err)
	assert.True(t, filepath.IsAbs(realRoot))
}

func TestMemoryFSBasicOperations(t *testing.T) {
	root := filepath.Join(t.TempDir(), "virtual-root")
	fsys := newMemoryFS(root)

	require.NoError(t, fsys.MkdirAll(filepath.Join(root, "a", "b"), 0755))
	info, err := fsys.Stat(filepath.Join(root, "a"))
	require.NoError(t, err)
	assert.True(t, info.IsDir())

	_, err = fsys.Stat(filepath.Join(root, "missing"))
	assert.True(t, os.IsNotExist(err))

	path := filepath.Join(root, "a", "b", "x.txt")
	file, err := fsys.OpenFile(path, os.O_RDWR|os.O_CREATE, 0644)
	require.NoError(t, err)
	_, err = file.Write([]byte("abc"))
	require.NoError(t, err)
	require.NoError(t, file.Close())

	// Reopen and read.
	reader, err := fsys.Open(path)
	require.NoError(t, err)
	data, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, "abc", string(data))
	require.NoError(t, reader.Close())

	// Readdir.
	dirReader, err := fsys.Open(filepath.Join(root, "a", "b"))
	require.NoError(t, err)
	entries, err := dirReader.Readdir(-1)
	require.NoError(t, err)
	require.NoError(t, dirReader.Close())
	require.Len(t, entries, 1)
	assert.Equal(t, "x.txt", entries[0].Name())

	// Truncate / Seek.
	writer, err := fsys.OpenFile(path, os.O_RDWR, 0)
	require.NoError(t, err)
	require.NoError(t, writer.Truncate(1))
	off, err := writer.Seek(0, io.SeekStart)
	require.NoError(t, err)
	assert.Equal(t, int64(0), off)
	require.NoError(t, writer.Close())

	// Chmod + Remove.
	require.NoError(t, fsys.Chmod(path, 0600))
	info, err = fsys.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
	require.NoError(t, fsys.Remove(path))
	require.NoError(t, fsys.RemoveAll(filepath.Join(root, "a")))
	_, err = fsys.Stat(filepath.Join(root, "a"))
	assert.True(t, os.IsNotExist(err))

	// EvalSymlinks on existing path returns it unchanged (root was created by MkdirAll).
	real, err := fsys.EvalSymlinks(root)
	require.NoError(t, err)
	assert.Equal(t, filepath.Clean(root), real)

	// CreateTemp.
	temp, err := fsys.CreateTemp("", "trzsz_*.log")
	require.NoError(t, err)
	assert.Contains(t, temp.Name(), "trzsz_")
	require.NoError(t, temp.Close())
}

func TestGetNewNameWithInjectedFS(t *testing.T) {
	root := filepath.Join(t.TempDir(), "names")
	fsys := newMemoryFS(root)
	require.NoError(t, fsys.MkdirAll(root, 0755))
	mustCreateFile(t, fsys, filepath.Join(root, "file.txt"))

	name, err := getNewName(fsys, root, "file.txt")
	require.NoError(t, err)
	assert.Equal(t, "file.txt.0", name)

	// Simulate the first candidate being taken too.
	mustCreateFile(t, fsys, filepath.Join(root, "file.txt.0"))
	name, err = getNewName(fsys, root, "file.txt")
	require.NoError(t, err)
	assert.Equal(t, "file.txt.1", name)

	name, err = getNewName(fsys, root, "missing.txt")
	require.NoError(t, err)
	assert.Equal(t, "missing.txt", name)

	_, err = getNewName(fsys, root, strings.Repeat("a", 256))
	require.Error(t, err)
}

func TestResolveAbsoluteDirWithInjectedFS(t *testing.T) {
	root := filepath.Join(t.TempDir(), "dirs")
	fsys := newMemoryFS(root)
	require.NoError(t, fsys.MkdirAll(filepath.Join(root, "ok"), 0755))
	mustCreateFile(t, fsys, filepath.Join(root, "file"))

	dir, err := resolveAbsoluteDir(fsys, filepath.Join(root, "ok"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Clean(filepath.Join(root, "ok")), dir)

	_, err = resolveAbsoluteDir(fsys, filepath.Join(root, "missing"))
	require.Error(t, err)

	_, err = resolveAbsoluteDir(fsys, filepath.Join(root, "file"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a directory")

	_, err = resolveAbsoluteDir(fsys, "relative/path")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not an absolute path")
}

func TestCheckPathWritableWithInjectedFS(t *testing.T) {
	// Failure branches are fully served by the in-memory FS.
	root := filepath.Join(t.TempDir(), "writable")
	mem := newMemoryFS(root)
	require.NoError(t, mem.MkdirAll(filepath.Join(root, "sub"), 0755))
	mustCreateFile(t, mem, filepath.Join(root, "file"))

	err := checkPathWritable(mem, filepath.Join(root, "missing"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "No such directory")

	err = checkPathWritable(mem, filepath.Join(root, "file"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Not a directory")

	require.NoError(t, checkPathWritable(mem, filepath.Join(root, "sub")))
}

func TestCheckPathsReadableWithInjectedFS(t *testing.T) {
	// Real disk tree wrapped by a recording FS: proves calls go through injection.
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "dir", "sub"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "dir", "a.txt"), []byte("a"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "dir", "sub", "b.txt"), []byte("b"), 0644))

	rec := newRecordingFS(osFileSystem{})
	files, err := checkPathsReadable(rec, []string{filepath.Join(root, "dir")}, true)
	require.NoError(t, err)
	// dir + a.txt + sub + b.txt
	assert.Len(t, files, 4)
	for _, op := range []string{"Stat", "Open", "Readdir", "EvalSymlinks"} {
		assert.True(t, rec.Contains(op), "expected %s call via injected FS", op)
	}

	// The directory and its file exist only inside the injected filesystem.
	memRoot := filepath.Join(t.TempDir(), "mem-tree")
	mem := newMemoryFS(memRoot)
	require.NoError(t, mem.MkdirAll(filepath.Join(memRoot, "dir", "sub"), 0755))
	mustCreateFile(t, mem, filepath.Join(memRoot, "dir", "sub", "virtual.txt"))
	memFiles, err := checkPathsReadable(mem, []string{filepath.Join(memRoot, "dir")}, true)
	require.NoError(t, err)
	require.Len(t, memFiles, 3)
	assert.Equal(t, "virtual.txt", memFiles[2].getFileName())
	assert.Equal(t, "dir", memFiles[0].getFileName())
	assert.True(t, memFiles[0].IsDir)
}

func TestDoCreateFileWithMemoryFS(t *testing.T) {
	root := filepath.Join(t.TempDir(), "create-file")
	fsys := newMemoryFS(root)
	transfer := newPathTestTransfer(root)
	transfer.fs = fsys

	path := filepath.Join(root, "a.txt")
	writer, err := transfer.doCreateFile(path, "a.txt", true, nil)
	require.NoError(t, err)
	require.NotNil(t, writer)
	_, err = writer.Write([]byte("payload"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	info, err := fsys.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, int64(7), info.Size())
	assert.Equal(t, os.FileMode(0644), info.Mode().Perm())

	// Existing file with a different requested mode triggers Chmod through FS.
	require.NoError(t, fsys.Chmod(path, 0600))
	perm := uint32(0644)
	writer, err = transfer.doCreateFile(path, "a.txt", true, &perm)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	info, err = fsys.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0644), info.Mode().Perm())
	assert.Contains(t, transfer.createdFiles, path)

	// Opening a directory fails as "Not a regular file".
	require.NoError(t, fsys.Mkdir(filepath.Join(root, "adir"), 0755))
	_, err = transfer.doCreateFile(filepath.Join(root, "adir"), "adir", true, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Not a regular file")
}

func TestCreateFileConflictRenameWithMemoryFS(t *testing.T) {
	root := filepath.Join(t.TempDir(), "conflict")
	fsys := newMemoryFS(root)
	require.NoError(t, fsys.MkdirAll(root, 0755))
	mustCreateFile(t, fsys, filepath.Join(root, "dup.txt"))

	transfer := newPathTestTransfer(root)
	transfer.fs = fsys
	transfer.transferConfig.Overwrite = false

	writer, name, err := transfer.createFile("dup.txt", true, nil)
	require.NoError(t, err)
	assert.Equal(t, "dup.txt.0", name)
	require.NoError(t, writer.Close())
	_, err = fsys.Stat(filepath.Join(root, "dup.txt.0"))
	require.NoError(t, err)
}

func TestCreateDirOrFileNestedWithMemoryFS(t *testing.T) {
	root := filepath.Join(t.TempDir(), "nested")
	fsys := newMemoryFS(root)
	transfer := newPathTestTransfer(root)
	transfer.fs = fsys

	src := &sourceFile{
		PathID:  0,
		RelPath: []string{"dir", "sub", "file.txt"},
	}
	writer, name, err := transfer.createDirOrFile(src, true)
	require.NoError(t, err)
	assert.Equal(t, "dir", name)
	_, err = writer.Write([]byte("nested"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	_, err = fsys.Stat(filepath.Join(root, "dir", "sub", "file.txt"))
	require.NoError(t, err)
	info, err := fsys.Stat(filepath.Join(root, "dir"))
	require.NoError(t, err)
	assert.True(t, info.IsDir())
}

func TestDoCreateDirectoryWithMemoryFS(t *testing.T) {
	root := filepath.Join(t.TempDir(), "mkdir")
	fsys := newMemoryFS(root)
	transfer := newPathTestTransfer(root)
	transfer.fs = fsys

	dir := filepath.Join(root, "newdir")
	require.NoError(t, transfer.doCreateDirectory(dir, "newdir", nil))
	info, err := fsys.Stat(dir)
	require.NoError(t, err)
	assert.True(t, info.IsDir())
	assert.Contains(t, transfer.createdFiles, dir)

	// Creating an existing directory with nil perm is a no-op success.
	require.NoError(t, transfer.doCreateDirectory(dir, "newdir", nil))

	// Existing regular file is rejected.
	filePath := filepath.Join(root, "file")
	mustCreateFile(t, fsys, filePath)
	err = transfer.doCreateDirectory(filePath, "file", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Not a directory")
}

func TestArchiveReaderUsesInjectedFS(t *testing.T) {
	testPath := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(testPath, "dir"), 0755))
	content := "archive member content"
	require.NoError(t, os.WriteFile(filepath.Join(testPath, "dir", "file.txt"), []byte(content), 0644))

	rec := newRecordingFS(osFileSystem{})
	srcFiles, err := checkPathsReadable(rec, []string{filepath.Join(testPath, "dir")}, true)
	require.NoError(t, err)

	transfer := newTransfer(nil, nil)
	transfer.fs = rec
	transfer.transferConfig.Overwrite = false
	transfer.transferConfig.Protocol = kProtocolVersion4

	archiveFiles := transfer.archiveSourceFiles(srcFiles)
	require.Len(t, archiveFiles, 1)
	reader, err := transfer.newArchiveReader(archiveFiles[0])
	require.NoError(t, err)
	data, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	assert.Contains(t, string(data), content)
	assert.True(t, rec.Contains("Open"))
}

func TestTraceLoggerUsesInjectedFS(t *testing.T) {
	root := filepath.Join(t.TempDir(), "trace")
	fsys := newMemoryFS(root)
	logger := newTraceLogger(fsys)

	msg := logger.writeTraceLog([]byte("<ENABLE_TRZSZ_TRACE_LOG>"), "svrout")
	assert.Contains(t, string(msg), "Writing trace log to")
	assert.True(t, fsys.containsTemp())

	msg = logger.writeTraceLog([]byte("<DISABLE_TRZSZ_TRACE_LOG>"), "svrout")
	assert.Contains(t, string(msg), "Closed trace log at")
}

func (m *memoryFS) containsTemp() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for name := range m.rootN.children {
		if strings.HasPrefix(name, "trzsz_") {
			return true
		}
	}
	return false
}

func TestTrzszOptionsFSInjection(t *testing.T) {
	rec := newRecordingFS(osFileSystem{})
	filter := &TrzszFilter{options: TrzszOptions{FS: rec}}
	_, ok := filter.fileSystem().(*recordingFS)
	assert.True(t, ok)

	// UploadFiles routes Stat through the injected FS and fails before any
	// queueing when the path is missing.
	err := filter.UploadFiles([]string{filepath.Join(t.TempDir(), "missing")})
	require.Error(t, err)
	assert.True(t, rec.Contains("Stat"))

	// Nil FS falls back to the native implementation.
	assert.IsType(t, osFileSystem{}, (&TrzszFilter{}).fileSystem())
	assert.IsType(t, osFileSystem{}, (&trzszTransfer{}).fileSystem())

	// The constructor wires the injected FS into the trace logger.
	clientIn, _ := io.Pipe()
	serverOut, _ := io.Pipe()
	_, clientOut := io.Pipe()
	_, serverIn := io.Pipe()
	f := NewTrzszFilter(clientIn, clientOut, serverIn, serverOut, TrzszOptions{
		FS:             rec,
		DetectTraceLog: true,
	})
	require.NotNil(t, f.logger)
	assert.True(t, f.logger.fs == FileSystem(rec))
	_ = clientIn.Close()
	_ = serverOut.Close()
}
