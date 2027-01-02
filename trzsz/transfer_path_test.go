/*
MIT License

Copyright (c) 2022-2027 The Trzsz Authors.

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
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func newPathTestTransfer(root string) *trzszTransfer {
	return &trzszTransfer{
		rootPath:    root,
		fileNameMap: make(map[int]string),
		transferConfig: transferConfig{
			Overwrite: true,
		},
	}
}

func createPathTestSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			// Creating symbolic links on Windows may require Developer Mode or a privilege.
			t.Skipf("cannot create symbolic link: %v", err)
		}
		t.Fatal(err)
	}
}

func checkRealDir(t *testing.T, path string) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		t.Fatalf("%q is not a real directory: mode %v", path, info.Mode())
	}
}

func createPathTestFile(t *testing.T, transfer *trzszTransfer, srcFile *sourceFile, content string) string {
	t.Helper()
	file, _, err := transfer.createDirOrFile(srcFile, true)
	if err != nil {
		t.Fatal(err)
	}
	if file == nil {
		t.Fatal("expected a file writer")
	}
	if _, err := file.Write([]byte(content)); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(transfer.rootPath, filepath.Join(srcFile.RelPath...))
}

func TestCreateReplacesDirLink(t *testing.T) {
	tests := []struct {
		name   string
		nested bool
	}{
		{name: "top"},
		{name: "nested", nested: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			outside := t.TempDir()
			link := filepath.Join(root, "top")
			if tt.nested {
				if err := os.Mkdir(link, 0755); err != nil {
					t.Fatal(err)
				}
				link = filepath.Join(link, "sub")
			}
			createPathTestSymlink(t, outside, link)

			transfer := newPathTestTransfer(root)
			filePath := createPathTestFile(t, transfer, &sourceFile{
				RelPath: []string{"top", "sub", "file.txt"},
			}, "inside")

			checkRealDir(t, filepath.Join(root, "top"))
			checkRealDir(t, filepath.Join(root, "top", "sub"))
			data, err := os.ReadFile(filePath)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != "inside" {
				t.Fatalf("file content = %q, want %q", data, "inside")
			}

			outsideFile := filepath.Join(outside, "file.txt")
			if !tt.nested {
				outsideFile = filepath.Join(outside, "sub", "file.txt")
			}
			if _, err := os.Lstat(outsideFile); !os.IsNotExist(err) {
				t.Fatalf("file was created through the symbolic link: %s", outsideFile)
			}
		})
	}
}

func TestCreateKeepsDanglingLink(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, "top")
	createPathTestSymlink(t, filepath.Join(root, "missing"), link)

	transfer := newPathTestTransfer(root)
	transfer.transferConfig.Overwrite = false
	file, name, err := transfer.createDirOrFile(&sourceFile{
		PathID:  1,
		RelPath: []string{"top", "file.txt"},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if name != "top.1" {
		if file != nil {
			_ = file.Close()
		}
		t.Fatalf("local name = %q, want %q", name, "top.1")
	}
	if file == nil {
		t.Fatal("expected a file writer")
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("existing dangling symlink was replaced")
	}
}

func TestCreateReplacesFileLink(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	top := filepath.Join(root, "top")
	if err := os.Mkdir(top, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(top, "file.txt")
	createPathTestSymlink(t, outside, link)

	transfer := newPathTestTransfer(root)
	createPathTestFile(t, transfer, &sourceFile{
		RelPath: []string{"top", "file.txt"},
	}, "inside")

	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		t.Fatalf("destination is not a regular file: mode %v", info.Mode())
	}
	data, err := os.ReadFile(link)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "inside" {
		t.Fatalf("destination content = %q, want %q", data, "inside")
	}
	data, err = os.ReadFile(outside)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "outside" {
		t.Fatalf("symlink target was modified: %q", data)
	}
}

func TestCreateReplacesDirLinkAtEnd(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	marker := filepath.Join(outside, "marker")
	if err := os.WriteFile(marker, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	top := filepath.Join(root, "top")
	if err := os.Mkdir(top, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(top, "sub")
	createPathTestSymlink(t, outside, link)

	transfer := newPathTestTransfer(root)
	_, _, err := transfer.createDirOrFile(&sourceFile{
		RelPath: []string{"top", "sub"},
		IsDir:   true,
	}, true)
	if err != nil {
		t.Fatal(err)
	}

	checkRealDir(t, link)
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "outside" {
		t.Fatalf("symlink target was modified: %q", data)
	}
}

func TestCreateAllowsRootLink(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "real")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	rootLink := filepath.Join(parent, "receive")
	createPathTestSymlink(t, root, rootLink)

	transfer := newPathTestTransfer(rootLink)
	createPathTestFile(t, transfer, &sourceFile{
		RelPath: []string{"top", "sub", "file.txt"},
	}, "ok")

	want := filepath.Join(root, "top", "sub", "file.txt")
	data, err := os.ReadFile(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "ok" {
		t.Fatalf("file content = %q, want %q", data, "ok")
	}
}

func TestCreateRejectsOtherTypes(t *testing.T) {
	t.Run("directory as file", func(t *testing.T) {
		root := t.TempDir()
		top := filepath.Join(root, "top")
		if err := os.MkdirAll(filepath.Join(top, "file.txt"), 0755); err != nil {
			t.Fatal(err)
		}
		transfer := newPathTestTransfer(root)
		_, _, err := transfer.createDirOrFile(&sourceFile{
			RelPath: []string{"top", "file.txt"},
		}, true)
		if err == nil || !strings.Contains(err.Error(), "Not a regular file") {
			t.Fatalf("error = %v, want Not a regular file", err)
		}
	})

	t.Run("file as directory", func(t *testing.T) {
		root := t.TempDir()
		top := filepath.Join(root, "top")
		if err := os.WriteFile(top, []byte("not a directory"), 0600); err != nil {
			t.Fatal(err)
		}
		transfer := newPathTestTransfer(root)
		_, _, err := transfer.createDirOrFile(&sourceFile{
			RelPath: []string{"top", "sub", "file.txt"},
		}, true)
		if err == nil || !strings.Contains(err.Error(), "Not a directory") {
			t.Fatalf("error = %v, want Not a directory", err)
		}
	})
}

func TestCreateLstatErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows reports a different error for paths below a regular file")
	}

	for _, name := range []string{"file", "directory"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			top := filepath.Join(root, "top")
			if err := os.WriteFile(top, []byte("not a directory"), 0600); err != nil {
				t.Fatal(err)
			}
			transfer := newPathTestTransfer(root)
			path := filepath.Join(top, "child")

			var err error
			if name == "file" {
				_, err = transfer.doCreateFile(path, "top", true, nil)
			} else {
				err = transfer.doCreateDirectory(path, "top", nil)
			}
			if err == nil || !strings.Contains(err.Error(), "Lstat path") {
				t.Fatalf("error = %v, want Lstat path error", err)
			}
		})
	}
}

func TestCreateFilePerm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix file permission semantics")
	}

	root := t.TempDir()
	top := filepath.Join(root, "top")
	if err := os.Mkdir(top, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(top, "file.txt")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}

	transfer := newPathTestTransfer(root)
	perm := uint32(0644)
	file, err := transfer.doCreateFile(path, "top", true, &perm)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0644 {
		t.Fatalf("file mode = %04o, want 0644", got)
	}

	// An already matching mode should remain accepted.
	file, err = transfer.doCreateFile(path, "top", true, &perm)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCreateFileTruncate(t *testing.T) {
	root := t.TempDir()
	top := filepath.Join(root, "top")
	if err := os.Mkdir(top, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(top, "file.txt")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}

	transfer := newPathTestTransfer(root)
	file, err := transfer.doCreateFile(path, "top", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 0 {
		t.Fatalf("file was not truncated: %q", data)
	}
}

func TestCreateFileNoTruncate(t *testing.T) {
	root := t.TempDir()
	top := filepath.Join(root, "top")
	if err := os.Mkdir(top, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(top, "file.txt")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}

	transfer := newPathTestTransfer(root)
	perm := uint32(0644)
	file, err := transfer.doCreateFile(path, "top", false, &perm)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "keep" {
		t.Fatalf("file content = %q, want keep", data)
	}
}

func TestCreateFileNoTruncatePerm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix file permission semantics")
	}

	root := t.TempDir()
	top := filepath.Join(root, "top")
	if err := os.Mkdir(top, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(top, "file.txt")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}

	transfer := newPathTestTransfer(root)
	perm := uint32(0644)
	file, err := transfer.doCreateFile(path, "top", false, &perm)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Fatalf("file mode = %04o, want 0600", got)
	}
}

func TestCreateFilePermWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows read-only attribute semantics")
	}

	root := t.TempDir()
	top := filepath.Join(root, "top")
	if err := os.Mkdir(top, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(top, "file.txt")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0444); err != nil {
		t.Fatal(err)
	}

	transfer := newPathTestTransfer(root)
	perm := uint32(0644)
	file, err := transfer.doCreateFile(path, "top", true, &perm)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0200 == 0 {
		t.Fatalf("file is still read-only: mode %v", info.Mode())
	}
}

func TestCreateDirPerm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix directory permission semantics")
	}

	root := t.TempDir()
	top := filepath.Join(root, "top")
	if err := os.Mkdir(top, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(top, 0700); err != nil {
		t.Fatal(err)
	}

	transfer := newPathTestTransfer(root)
	perm := uint32(0755)
	_, _, err := transfer.createDirOrFile(&sourceFile{
		RelPath: []string{"top"},
		IsDir:   true,
		Perm:    &perm,
	}, true)
	if err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(top)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0755 {
		t.Fatalf("directory mode = %04o, want 0755", got)
	}

	// An already matching mode should remain accepted.
	_, _, err = transfer.createDirOrFile(&sourceFile{
		RelPath: []string{"top"},
		IsDir:   true,
		Perm:    &perm,
	}, true)
	if err != nil {
		t.Fatal(err)
	}
}

func TestCreateDirPermWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows read-only attribute semantics")
	}

	root := t.TempDir()
	top := filepath.Join(root, "top")
	if err := os.Mkdir(top, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(top, 0444); err != nil {
		t.Fatal(err)
	}

	transfer := newPathTestTransfer(root)
	perm := uint32(0755)
	if err := transfer.doCreateDirectory(top, "top", &perm); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(top)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() {
		t.Fatalf("%q is not a directory", top)
	}
	if info.Mode().Perm()&0200 == 0 {
		t.Fatalf("directory is still marked read-only: mode %v", info.Mode())
	}
}

func TestCreateNewDirPerm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix directory permission semantics")
	}

	root := t.TempDir()
	transfer := newPathTestTransfer(root)
	perm := uint32(0755)
	_, _, err := transfer.createDirOrFile(&sourceFile{
		RelPath: []string{"top"},
		IsDir:   true,
		Perm:    &perm,
	}, true)
	if err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(filepath.Join(root, "top"))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm() & 0700; got != 0700 {
		t.Fatalf("directory owner mode = %04o, want at least 0700", got)
	}
}

func TestCreateKeepsParentPerm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix directory permission semantics")
	}

	root := t.TempDir()
	top := filepath.Join(root, "top")
	sub := filepath.Join(top, "sub")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(top, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sub, 0710); err != nil {
		t.Fatal(err)
	}

	transfer := newPathTestTransfer(root)
	filePerm := uint32(0644)
	file, _, err := transfer.createDirOrFile(&sourceFile{
		RelPath: []string{"top", "sub", "file.txt"},
		Perm:    &filePerm,
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if file == nil {
		t.Fatal("expected a file writer")
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	for path, want := range map[string]os.FileMode{
		top: 0700,
		sub: 0710,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("directory %q mode = %04o, want %04o", path, got, want)
		}
	}
}

func TestDuplicateFileNameNearLimit(t *testing.T) {
	for _, size := range []int{251, 252, 253} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			root := t.TempDir()
			stem := strings.Repeat("a", size-len(".csv"))
			name := stem + ".csv"

			if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
				t.Fatal(err)
			}

			for i := 1; i <= 2; i++ {
				want := fmt.Sprintf("%s.%d.csv", stem, i)
				got, err := getNewName(root, name, false)
				if err != nil {
					t.Fatal(err)
				}
				if got != want {
					t.Fatalf("got %q, want %q", got, want)
				}
				if len(got) > 255 {
					t.Fatalf("generated name is too long: %d bytes", len(got))
				}
				if err := os.WriteFile(filepath.Join(root, got), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
		})
	}

	for _, size := range []int{254, 255} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			root := t.TempDir()
			stem := strings.Repeat("a", size-len(".csv"))
			name := stem + ".csv"

			if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
				t.Fatal(err)
			}

			if _, err := getNewName(root, name, false); err == nil {
				t.Fatalf("expected an error for duplicate of %d-byte name", size)
			}
		})
	}
}

func TestCreateDuplicateFileName(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		// Normal extensions.
		{"report.csv", "report.1.csv"},
		{"image.png", "image.1.png"},
		{"成绩.final.CSV", "成绩.final.1.CSV"},
		{"my.project.notes.md", "my.project.notes.1.md"},

		// Hidden files and dot edge cases.
		{".bashrc", ".bashrc.1"},
		{".env", ".env.1"},
		{".env.local", ".env.1.local"},
		{".gz", ".gz.1"},
		{".bashrc.gz", ".bashrc.1.gz"},
		{".bashrc.tar.gz", ".bashrc.1.tar.gz"},

		// Compression extensions.
		{"A.gz", "A.1.gz"},
		{"archive.tar.gz", "archive.1.tar.gz"},
		{"report.csv.gz", "report.1.csv.gz"},
		{"archive.tar.Z", "archive.1.tar.Z"},
		{"archive.tar.GZ", "archive.1.tar.GZ"},
		{"archive.tar.bz", "archive.1.tar.bz"},
		{"archive.tar.bz2", "archive.1.tar.bz2"},
		{"archive.tar.bz3", "archive.1.tar.bz3"},
		{"archive.tar.xz", "archive.1.tar.xz"},
		{"archive.tar.lz", "archive.1.tar.lz"},
		{"archive.tar.lzma", "archive.1.tar.lzma"},
		{"archive.tar.lzo", "archive.1.tar.lzo"},
		{"archive.tar.lz4", "archive.1.tar.lz4"},
		{"archive.tar.lz5", "archive.1.tar.lz5"},
		{"archive.tar.lrz", "archive.1.tar.lrz"},
		{"archive.tar.br", "archive.1.tar.br"},
		{"archive.tar.zst", "archive.1.tar.zst"},
		{"archive.tar.zstd", "archive.1.tar.zstd"},

		// Only one compression extension layer is recognized.
		{"archive.tar.gz.zst", "archive.tar.1.gz.zst"},

		// Non-compression extensions are not combined.
		{"archive.tar.zip", "archive.tar.1.zip"},
		{"archive.tar.gz.zip", "archive.tar.gz.1.zip"},

		// No extension and trailing dot.
		{"Makefile", "Makefile.1"},

		// Multi-segment hidden names with compression suffix.
		{".a.b.gz", ".a.1.b.gz"},
		{"..gz", "..1.gz"},
	}

	if runtime.GOOS != "windows" {
		tests = append(tests, []struct {
			name string
			want string
		}{
			// Trailing dot is not treated as an extension.
			{"A.", "A..1"},
			{"report.", "report..1"},
			{"archive.tar.gz.", "archive.tar.gz..1"},
		}...)
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			transfer := newPathTestTransfer(root)
			transfer.transferConfig.Overwrite = false

			for i, want := range []string{tc.name, tc.want} {
				f, name, err := transfer.createFile(tc.name, true, nil)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
				if name != want {
					t.Fatalf("local name = %q, want %q (iteration %d)", name, want, i)
				}
				if _, err := os.Stat(filepath.Join(root, want)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestCreateDuplicateFileNameIncrements(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "archive.tar.gz"), nil, 0600); err != nil {
		t.Fatal(err)
	}

	transfer := newPathTestTransfer(root)
	transfer.transferConfig.Overwrite = false

	for i, want := range []string{
		"archive.1.tar.gz",
		"archive.2.tar.gz",
		"archive.3.tar.gz",
	} {
		f, name, err := transfer.createFile("archive.tar.gz", true, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if name != want {
			t.Fatalf("local name = %q, want %q (iteration %d)", name, want, i)
		}
	}
}

func TestCreateDuplicateDirectoryName(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "logs.2026"), 0755); err != nil {
		t.Fatal(err)
	}

	transfer := newPathTestTransfer(root)
	transfer.transferConfig.Overwrite = false

	for i, src := range []*sourceFile{
		{PathID: 1, RelPath: []string{"logs.2026"}, IsDir: true},
		{PathID: 2, RelPath: []string{"logs.2026", "report.csv"}},
	} {
		f, local, err := transfer.createDirOrFile(src, true)
		if err != nil {
			t.Fatal(err)
		}
		if f != nil {
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}

		want := []string{"logs.2026.1", "logs.2026.2"}[i]
		if local != want {
			t.Fatalf("local name = %q, want %q", local, want)
		}
		info, err := os.Stat(filepath.Join(root, local))
		if err != nil {
			t.Fatal(err)
		}
		if !info.IsDir() {
			t.Fatalf("%q is not a directory", local)
		}
	}
}

func TestCreateReusesLocalName(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "top"), 0755); err != nil {
		t.Fatal(err)
	}

	transfer := newPathTestTransfer(root)
	transfer.transferConfig.Overwrite = false
	srcFiles := []*sourceFile{
		{PathID: 7, RelPath: []string{"top", "first.txt"}},
		{PathID: 7, RelPath: []string{"top", "second.txt"}},
	}

	for i, srcFile := range srcFiles {
		file, name, err := transfer.createDirOrFile(srcFile, true)
		if err != nil {
			t.Fatal(err)
		}
		if name != "top.1" {
			t.Fatalf("file %d local name = %q, want top.1", i, name)
		}
		if file == nil {
			t.Fatalf("file %d: expected a file writer", i)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCreateRejectsInvalidPath(t *testing.T) {
	root := t.TempDir()
	transfer := &trzszTransfer{
		rootPath: root,
		transferConfig: transferConfig{
			Overwrite: true,
		},
	}

	tests := []struct {
		name string
		file *sourceFile
	}{
		{
			name: "nil source file",
			file: nil,
		},
		{
			name: "empty relative path",
			file: &sourceFile{},
		},
		{
			name: "parent traversal",
			file: &sourceFile{
				RelPath: []string{"top", "..", "outside.txt"},
			},
		},
		{
			name: "absolute component",
			file: &sourceFile{
				RelPath: []string{"top", string(os.PathSeparator) + "outside.txt"},
			},
		},
		{
			name: "path separator",
			file: &sourceFile{
				RelPath: []string{"top", "sub/file.txt", "name.txt"},
			},
		},
		{
			name: "backslash",
			file: &sourceFile{
				RelPath: []string{"top", `sub\file.txt`, "name.txt"},
			},
		},
		{
			name: "nul byte",
			file: &sourceFile{
				RelPath: []string{"top", "bad\x00name", "name.txt"},
			},
		},
		{
			name: "negative path id",
			file: &sourceFile{
				PathID:  -1,
				RelPath: []string{"top", "file.txt"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := transfer.createDirOrFile(tt.file, true)
			if err == nil {
				t.Fatal("expected an error")
			}
		})
	}

	outsideFile := filepath.Join(root, "outside.txt")
	if _, err := os.Stat(outsideFile); !os.IsNotExist(err) {
		t.Errorf("unexpected file created: %s, stat error: %v", outsideFile, err)
	}
}

func TestCreateRejectsOutsidePath(t *testing.T) {
	root := t.TempDir()
	transfer := &trzszTransfer{
		rootPath: root,
	}

	sibling := filepath.Join(root, "sibling")
	if err := os.Mkdir(sibling, 0755); err != nil {
		t.Fatal(err)
	}

	filePath := filepath.Join(sibling, "outside.txt")
	if _, err := transfer.doCreateFile(filePath, "top", true, nil); err == nil {
		t.Fatal("doCreateFile should reject a path outside the top-level directory")
	}
	if _, err := os.Lstat(filePath); !os.IsNotExist(err) {
		t.Errorf("unexpected file created: %s, lstat error: %v", filePath, err)
	}

	dirPath := filepath.Join(sibling, "outside")
	if err := transfer.doCreateDirectory(dirPath, "top", nil); err == nil {
		t.Fatal("doCreateDirectory should reject a path outside the top-level directory")
	}
	if _, err := os.Lstat(dirPath); !os.IsNotExist(err) {
		t.Errorf("unexpected directory created: %s, lstat error: %v", dirPath, err)
	}

	// Also reject a top-level name that escapes the receive root or equals it.
	for _, tt := range []struct {
		name      string
		localName string
	}{
		{name: "outside root", localName: "../outside"},
		{name: "receive root", localName: "."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			topPath := filepath.Join(root, tt.localName)
			filePath := filepath.Join(topPath, "file.txt")
			if _, err := transfer.doCreateFile(filePath, tt.localName, true, nil); err == nil {
				t.Fatal("doCreateFile should reject an invalid top-level path")
			}
			if err := transfer.doCreateDirectory(topPath, tt.localName, nil); err == nil {
				t.Fatal("doCreateDirectory should reject an invalid top-level path")
			}
			if _, err := os.Lstat(filePath); !os.IsNotExist(err) {
				t.Errorf("unexpected file created: %s, lstat error: %v", filePath, err)
			}
			if tt.localName == "." {
				entries, err := os.ReadDir(root)
				if err != nil {
					t.Fatal(err)
				}
				if len(entries) != 1 ||
					entries[0].Name() != "sibling" ||
					!entries[0].IsDir() {
					t.Errorf("receive root entries = %v, want only the existing sibling directory", entries)
				}
			} else if _, err := os.Lstat(topPath); !os.IsNotExist(err) {
				t.Errorf("unexpected directory created: %s, lstat error: %v", topPath, err)
			}
		})
	}
}

func TestCreateErrors(t *testing.T) {
	root := t.TempDir()
	transfer := newPathTestTransfer(root)

	t.Run("open file", func(t *testing.T) {
		path := filepath.Join(root, "top", "file.txt")
		_, err := transfer.doCreateFile(path, "top", true, nil)
		if err == nil {
			t.Fatal("expected OpenFile to fail when the parent directory is missing")
		}
		if !strings.Contains(err.Error(), "Create file") {
			t.Fatalf("error = %v, want a file creation error", err)
		}
		if _, err := os.Lstat(filepath.Join(root, "top")); !os.IsNotExist(err) {
			t.Fatalf("unexpected parent directory: lstat error: %v", err)
		}
	})

	t.Run("make directory", func(t *testing.T) {
		path := filepath.Join(root, "top", "sub")
		err := transfer.doCreateDirectory(path, "top", nil)
		if err == nil {
			t.Fatal("expected Mkdir to fail when the parent directory is missing")
		}
		var pathErr *os.PathError
		if !errors.As(err, &pathErr) || pathErr.Op != "mkdir" {
			t.Fatalf("error = %v, want a mkdir PathError", err)
		}
		if _, err := os.Lstat(filepath.Join(root, "top")); !os.IsNotExist(err) {
			t.Fatalf("unexpected parent directory: lstat error: %v", err)
		}
	})
}

func TestCreateRejectsInvalidName(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "dest")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}

	transfer := &trzszTransfer{
		rootPath: root,
		transferConfig: transferConfig{
			Overwrite: true,
		},
	}

	tests := []struct {
		name     string
		fileName string
	}{
		{name: "empty", fileName: ""},
		{name: "dot", fileName: "."},
		{name: "parent", fileName: ".."},
		{name: "parent traversal", fileName: "../outside.txt"},
		{name: "path separator", fileName: "dir/file.txt"},
		{name: "backslash", fileName: `dir\file.txt`},
		{name: "nul byte", fileName: "bad\x00name"},
	}
	if filepath.VolumeName(`C:foo`) != "" {
		tests = append(tests, struct {
			name     string
			fileName string
		}{name: "volume name", fileName: `C:foo`})
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file, _, err := transfer.createFile(tt.fileName, true, nil)
			if err == nil {
				if file != nil {
					_ = file.Close()
				}
				t.Fatalf("expected an error for file name %q", tt.fileName)
			}
		})
	}

	outside := filepath.Join(parent, "outside.txt")
	if _, err := os.Lstat(outside); !os.IsNotExist(err) {
		t.Errorf("unexpected file created outside destination: %s, lstat error: %v", outside, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("destination was unexpectedly modified: %v", entries)
	}
}

func assertNoSpecialModeBits(t *testing.T, path string) {
	t.Helper()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	const specialModeBits = os.ModeSetuid | os.ModeSetgid | os.ModeSticky
	if got := info.Mode() & specialModeBits; got != 0 {
		t.Errorf("%q has unexpected special mode bits: %v", path, got)
	}
}

func TestCreateMasksSpecialModeBits(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "plan9" {
		t.Skip("Unix special permission semantics")
	}

	// Simulate untrusted metadata containing Go's special FileMode flags.
	perm := uint32(os.ModeSetuid | os.ModeSetgid | os.ModeSticky | 0777)

	t.Run("new file", func(t *testing.T) {
		root := t.TempDir()
		top := filepath.Join(root, "top")
		if err := os.Mkdir(top, 0755); err != nil {
			t.Fatal(err)
		}

		transfer := newPathTestTransfer(root)
		path := filepath.Join(top, "file.txt")

		file, err := transfer.doCreateFile(path, "top", true, &perm)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}

		assertNoSpecialModeBits(t, path)
	})

	t.Run("existing file", func(t *testing.T) {
		root := t.TempDir()
		top := filepath.Join(root, "top")
		if err := os.Mkdir(top, 0755); err != nil {
			t.Fatal(err)
		}

		path := filepath.Join(top, "file.txt")
		if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}

		transfer := newPathTestTransfer(root)
		file, err := transfer.doCreateFile(path, "top", true, &perm)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}

		assertNoSpecialModeBits(t, path)
	})

	t.Run("new directory", func(t *testing.T) {
		root := t.TempDir()
		transfer := newPathTestTransfer(root)
		path := filepath.Join(root, "top")

		if err := transfer.doCreateDirectory(path, "top", &perm); err != nil {
			t.Fatal(err)
		}

		assertNoSpecialModeBits(t, path)
	})

	t.Run("existing directory", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "top")
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}

		transfer := newPathTestTransfer(root)
		if err := transfer.doCreateDirectory(path, "top", &perm); err != nil {
			t.Fatal(err)
		}

		assertNoSpecialModeBits(t, path)
	})
}

func TestGetNewNameReturnsLstatError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows reports a different error for paths below a regular file")
	}

	root := t.TempDir()
	notDir := filepath.Join(root, "not-dir")
	if err := os.WriteFile(notDir, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(notDir, "file.txt")
	_, err := getNewName(notDir, "file.txt", false)
	if err == nil {
		t.Fatal("expected an Lstat error")
	}

	expected := "Lstat path [" + target + "] failed"
	if !strings.Contains(err.Error(), expected) {
		t.Fatalf("error = %v, want %q", err, expected)
	}
}
