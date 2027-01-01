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

import "io"

// FileDialog presents the native file choosers used by the download/upload
// flows. The default implementation uses zenity on desktop targets and always
// reports the dialog as cancelled on wasm targets; hosts can inject their own
// implementation through TrzszOptions.Dialog (e.g. browser file pickers).
// Both methods should return context.Canceled or an error wrapping it when
// the user cancels the dialog.
type FileDialog interface {
	// ChooseDownloadPath asks the user for a directory to save downloads into.
	ChooseDownloadPath() (string, error)
	// ChooseUploadPaths asks the user for the files (or directories when
	// directory is true) to upload.
	ChooseUploadPaths(directory bool) ([]string, error)
}

// Clipboard reads and writes the system clipboard. The default implementation
// wraps github.com/atotto/clipboard on desktop targets and is a no-op on wasm
// targets (OSC52 sequences are still emitted for the terminal to handle).
type Clipboard interface {
	Read() (string, error)
	Write(text string) error
}

// CommandRunner abstracts execution of external commands used by the CLI
// (tmux probes/refresh/status interval, stty size, cygpath conversion, ...).
// The default implementation is backed by os/exec on desktop targets and
// returns an "unsupported" error on wasm targets. The Run method inherits the
// process standard streams (needed by "tmux refresh-client" and "stty size"),
// while Output captures the command stdout.
type CommandRunner interface {
	Run(name string, args ...string) error
	Output(name string, args ...string) ([]byte, error)
}

// ConfirmDecision is the user's answer to the stop-transfer prompt. It covers
// the three choices offered by the native promptui selector.
type ConfirmDecision int

const (
	// ConfirmContinue resumes the transfer.
	ConfirmContinue ConfirmDecision = iota
	// ConfirmStopKeep stops the transfer but keeps the files received so far.
	ConfirmStopKeep
	// ConfirmStopDelete stops the transfer and deletes the received files.
	ConfirmStopDelete
)

// ConfirmPrompter asks the user what to do with an in-progress transfer when
// Ctrl-C is pressed (protocol version >= 1.1.3).
//
// in is the terminal input the native prompt reads from (a pipe fed by the
// keyboard handling), and out is where the native prompt renders itself.
// Hosts that render their own UI (e.g. a JavaScript dialog) may ignore both
// streams and return a decision directly. The default implementation runs the
// promptui selector on desktop targets and stops without a prompt on wasm.
type ConfirmPrompter interface {
	ConfirmStopTransfer(in io.ReadCloser, out io.WriteCloser) ConfirmDecision
}

// fileDialog returns the injected FileDialog or the platform default. The
// native default is bound to the filter so it can read the runtime default
// upload path.
func (filter *TrzszFilter) fileDialog() FileDialog {
	if filter.options.Dialog != nil {
		return filter.options.Dialog
	}
	return newDefaultFileDialog(filter)
}

// clipboard returns the injected Clipboard or the platform default.
func (filter *TrzszFilter) clipboard() Clipboard {
	if filter.options.Clipboard != nil {
		return filter.options.Clipboard
	}
	return defaultClipboard
}

// commandRunner returns the injected CommandRunner or the platform default.
func (filter *TrzszFilter) commandRunner() CommandRunner {
	if filter.options.Runner != nil {
		return filter.options.Runner
	}
	return defaultCommandRunner
}

// confirmPrompter returns the injected ConfirmPrompter or the platform default.
func (filter *TrzszFilter) confirmPrompter() ConfirmPrompter {
	if filter.options.Confirm != nil {
		return filter.options.Confirm
	}
	return defaultConfirmPrompter
}

// applyConfirmDecision performs the action selected by the user. It is shared
// by the desktop promptui flow and the wasm/injected prompter flow.
func (t *trzszTransfer) applyConfirmDecision(decision ConfirmDecision) {
	switch decision {
	case ConfirmStopDelete:
		t.stopTransferringFiles(true)
	case ConfirmStopKeep:
		t.stopTransferringFiles(false)
	default:
		t.resumeTransferringFiles()
	}
}
