//go:build !wasm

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
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ncruces/zenity"
)

var parentWindowID = getParentWindowID()

func zenityExecutable() bool {
	_, e := exec.LookPath("zenity")
	return e == nil
}

func zenityErrorWithTips(err error) error {
	if errors.Is(err, zenity.ErrCanceled) {
		return context.Canceled
	}
	if isRunningOnMacOS() || isRunningOnWindows() || zenityExecutable() {
		return fmt.Errorf("open file dialog failed: %v", err)
	}
	tips := "'zenity' needs to be installed on your local Linux desktop."
	if os.Getenv("WSL_DISTRO_NAME") == "" {
		return simpleTrzszError("%s", tips)
	}
	name := ""
	if len(os.Args) > 0 {
		name = filepath.Base(os.Args[0])
	}
	if !strings.HasSuffix(name, ".exe") {
		name += ".exe"
	}
	return simpleTrzszError("%s Or use the Windows version '%s' in WSL.", tips, name)
}

func chooseDownloadPathDialog() (string, error) {
	options := []zenity.Option{
		zenity.Title("Choose a folder to save file(s)"),
		zenity.Directory(),
		zenity.ShowHidden(),
	}
	if isRunningOnMacOS() || isRunningOnWindows() {
		options = append(options, zenity.Attach(parentWindowID))
	}
	path, err := zenity.SelectFile(options...)
	if err != nil {
		return "", zenityErrorWithTips(err)
	}
	if len(path) == 0 {
		return "", context.Canceled
	}
	return path, nil
}

// nativeFileDialog is the zenity-backed FileDialog used by the CLI. It is
// bound to the filter so the runtime default upload path is honored.
type nativeFileDialog struct {
	filter *TrzszFilter
}

func newDefaultFileDialog(filter *TrzszFilter) FileDialog {
	return nativeFileDialog{filter: filter}
}

func (d nativeFileDialog) ChooseDownloadPath() (string, error) {
	return chooseDownloadPathDialog()
}

func (d nativeFileDialog) ChooseUploadPaths(directory bool) ([]string, error) {
	defaultPath := ""
	if path := d.filter.defaultUploadPath.Load(); path != nil {
		defaultPath = *path
	}
	return chooseUploadPathsDialog(defaultPath, directory)
}

func chooseUploadPathsDialog(defaultPath string, directory bool) ([]string, error) {
	options := []zenity.Option{
		zenity.Title("Choose some files to send"),
		zenity.ShowHidden(),
	}
	if defaultPath != "" {
		options = append(options, zenity.Filename(defaultPath))
	}
	if directory {
		options = append(options, zenity.Directory())
	}
	if isRunningOnMacOS() || isRunningOnWindows() {
		options = append(options, zenity.Attach(parentWindowID))
	}
	files, err := zenity.SelectFileMultiple(options...)
	if err != nil {
		return nil, zenityErrorWithTips(err)
	}
	if len(files) == 0 {
		return nil, context.Canceled
	}
	return files, nil
}
