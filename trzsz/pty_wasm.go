//go:build wasm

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
	"io"
)

// trzszPty is not available on wasm targets ( js/wasm and wasip1/wasm ).
// The library entry points ( TrzszFilter / TrzszRelay ) are stream based and
// never use it; only the CLI wrappers ( TrzszMain etc. ) reference it.
type trzszPty struct {
	stdin  io.WriteCloser
	stdout io.ReadCloser
}

func setupVirtualTerminal() error {
	return nil
}

func spawn(name string, arg ...string) (*trzszPty, error) {
	return nil, errors.New("spawning a pty is not supported on wasm")
}

func (t *trzszPty) OnResize(setTerminalColumns func(int32)) {
}

func (t *trzszPty) GetColumns() (int32, error) {
	return 0, nil
}

func (t *trzszPty) Close() {
}

func (t *trzszPty) Wait() {
}

func (t *trzszPty) Terminate() {
}

func (t *trzszPty) ExitCode() int {
	return -1
}

func syscallAccessWok(path string) error {
	return nil
}

func syscallAccessRok(path string) error {
	return nil
}

func setupConsoleOutput() {
}
