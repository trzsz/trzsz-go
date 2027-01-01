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

import "fmt"

// unsupportedCommandRunner is the default CommandRunner on wasm targets, where
// no external processes can be spawned. The tmux probes short-circuit on the
// missing TMUX environment variable before reaching the runner, and hosts can
// inject a working CommandRunner when a host process API is available.
type unsupportedCommandRunner struct{}

func (unsupportedCommandRunner) Run(name string, _ ...string) error {
	return fmt.Errorf("command execution is not supported on wasm: %s", name)
}

func (unsupportedCommandRunner) Output(name string, _ ...string) ([]byte, error) {
	return nil, fmt.Errorf("command execution is not supported on wasm: %s", name)
}

var defaultCommandRunner CommandRunner = unsupportedCommandRunner{}
