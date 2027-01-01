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
	"io"
	"os"
	"path/filepath"
)

// File is the subset of *os.File used by the transfer engine.
//
// *os.File satisfies this interface on every target supported by Go,
// including wasip1/wasm (through WASI preopened directories). Hosts that
// inject a custom FileSystem may return their own implementations.
type File interface {
	io.ReadWriteCloser
	Seek(offset int64, whence int) (int64, error)
	Truncate(size int64) error
	Stat() (os.FileInfo, error)
	Readdir(n int) ([]os.FileInfo, error)
	Name() string
	Sync() error
}

// FileSystem abstracts the filesystem operations performed by the transfer
// engine. The default osFileSystem delegates to the standard os package and
// preserves the native CLI behavior. A custom implementation can be injected
// through TrzszOptions.FS, which is useful for WASM / browser hosts or for
// testing.
type FileSystem interface {
	Stat(name string) (os.FileInfo, error)
	Lstat(name string) (os.FileInfo, error)
	Open(name string) (File, error)
	OpenFile(name string, flag int, perm os.FileMode) (File, error)
	Mkdir(name string, perm os.FileMode) error
	Remove(name string) error
	RemoveAll(path string) error
	Chmod(name string, mode os.FileMode) error
	EvalSymlinks(path string) (string, error)
	CreateTemp(dir, pattern string) (File, error)
}

// FileSystemAccess optionally checks permissions in the same namespace as Stat.
// Other filesystems enforce permissions when the transfer opens or creates a file.
type FileSystemAccess interface {
	CheckReadable(path string) error
	CheckWritable(path string) error
}

// osFileSystem is the default FileSystem backed by the operating system.
type osFileSystem struct{}

func (osFileSystem) CheckReadable(path string) error { return syscallAccessRok(path) }
func (osFileSystem) CheckWritable(path string) error { return syscallAccessWok(path) }

func (osFileSystem) Stat(name string) (os.FileInfo, error) {
	return os.Stat(name)
}

func (osFileSystem) Lstat(name string) (os.FileInfo, error) {
	return os.Lstat(name)
}

func (osFileSystem) Open(name string) (File, error) {
	return os.Open(name)
}

func (osFileSystem) OpenFile(name string, flag int, perm os.FileMode) (File, error) {
	return os.OpenFile(name, flag, perm)
}

func (osFileSystem) Mkdir(name string, perm os.FileMode) error {
	return os.Mkdir(name, perm)
}

func (osFileSystem) Remove(name string) error {
	return os.Remove(name)
}

func (osFileSystem) RemoveAll(path string) error {
	return os.RemoveAll(path)
}

func (osFileSystem) Chmod(name string, mode os.FileMode) error {
	return os.Chmod(name, mode)
}

func (osFileSystem) EvalSymlinks(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}

func (osFileSystem) CreateTemp(dir, pattern string) (File, error) {
	return os.CreateTemp(dir, pattern)
}

// fileSystem returns the injected FileSystem or the default os implementation.
func (filter *TrzszFilter) fileSystem() FileSystem {
	if filter.options.FS != nil {
		return filter.options.FS
	}
	return osFileSystem{}
}

// fileSystem returns the transfer's FileSystem or the default os implementation.
// The nil guard also covers transfers constructed directly in tests.
func (t *trzszTransfer) fileSystem() FileSystem {
	if t.fs != nil {
		return t.fs
	}
	return osFileSystem{}
}
