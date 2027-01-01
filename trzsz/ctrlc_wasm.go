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

import "io"

// autoStopConfirmPrompter is the default ConfirmPrompter on wasm targets: the
// readline/promptui based selector is unavailable, so it stops directly while
// keeping transferred files. Hosts can inject a ConfirmPrompter (e.g. a browser
// dialog) through TrzszOptions.Confirm to offer the full three-way choice.
type autoStopConfirmPrompter struct{}

func (autoStopConfirmPrompter) ConfirmStopTransfer(_ io.ReadCloser, _ io.WriteCloser) ConfirmDecision {
	return ConfirmStopKeep
}

var defaultConfirmPrompter ConfirmPrompter = autoStopConfirmPrompter{}

func (t *trzszTransfer) handleInputCtrlC() {
	t.confirmStopTransfer()
}

func (t *trzszTransfer) transformPromptInput(promptPipe *io.PipeWriter, buf []byte) {
}

func (t *trzszTransfer) confirmStopTransfer() {
	if t.trzszFilter == nil || t.trzszFilter.options.Confirm == nil {
		t.applyConfirmDecision(defaultConfirmPrompter.ConfirmStopTransfer(nil, nil))
		return
	}
	if !t.confirmPending.CompareAndSwap(false, true) {
		return
	}
	t.pauseTransferringFiles()
	go func() {
		defer t.confirmPending.Store(false)
		prompter := t.trzszFilter.confirmPrompter()
		t.applyConfirmDecision(prompter.ConfirmStopTransfer(nil, t.trzszFilter.clientOut))
	}()
}
