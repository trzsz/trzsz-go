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
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeFileDialog records the paths requested from the dialog.
type fakeFileDialog struct {
	downloadPath  string
	downloadErr   error
	uploadPaths   []string
	uploadErr     error
	uploadDir     bool
	uploadCalls   int
	downloadCalls int
}

func (d *fakeFileDialog) ChooseDownloadPath() (string, error) {
	d.downloadCalls++
	return d.downloadPath, d.downloadErr
}

func (d *fakeFileDialog) ChooseUploadPaths(directory bool) ([]string, error) {
	d.uploadCalls++
	d.uploadDir = directory
	return d.uploadPaths, d.uploadErr
}

// fakeClipboard records clipboard writes and can return a canned read value.
type fakeClipboard struct {
	mu       sync.Mutex
	writes   []string
	readText string
	readErr  error
	writeErr error
}

func (c *fakeClipboard) Read() (string, error) {
	return c.readText, c.readErr
}

func (c *fakeClipboard) Write(text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes = append(c.writes, text)
	return c.writeErr
}

func (c *fakeClipboard) snapshotWrites() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.writes...)
}

// fakeCommandRunner records every Run/Output invocation.
type fakeCommandRunner struct {
	mu      sync.Mutex
	runs    []commandCall
	outputs []commandCall
	out     []byte
	outErr  error
	runErr  error
}

type commandCall struct {
	name string
	args []string
}

func (r *fakeCommandRunner) Run(name string, args ...string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runs = append(r.runs, commandCall{name: name, args: append([]string(nil), args...)})
	return r.runErr
}

func (r *fakeCommandRunner) Output(name string, args ...string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.outputs = append(r.outputs, commandCall{name: name, args: append([]string(nil), args...)})
	if r.outErr != nil {
		return nil, r.outErr
	}
	return r.out, nil
}

func (r *fakeCommandRunner) runCalls() []commandCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]commandCall(nil), r.runs...)
}

func (r *fakeCommandRunner) outputCalls() []commandCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]commandCall(nil), r.outputs...)
}

// fakeConfirmPrompter returns a canned decision and records the IO it receives.
type fakeConfirmPrompter struct {
	mu       sync.Mutex
	decision ConfirmDecision
	calls    int
	lastIn   io.ReadCloser
	lastOut  io.WriteCloser
}

func (p *fakeConfirmPrompter) ConfirmStopTransfer(in io.ReadCloser, out io.WriteCloser) ConfirmDecision {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.lastIn = in
	p.lastOut = out
	return p.decision
}

func (p *fakeConfirmPrompter) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func TestTrzszOptionsServicesNilDefaults(t *testing.T) {
	filter := &TrzszFilter{}

	require.NotNil(t, filter.fileDialog())
	require.NotNil(t, filter.clipboard())
	require.NotNil(t, filter.commandRunner())
	require.NotNil(t, filter.confirmPrompter())

	assert.Equal(t, defaultClipboard, filter.clipboard())
	assert.Equal(t, defaultCommandRunner, filter.commandRunner())
	assert.Equal(t, defaultConfirmPrompter, filter.confirmPrompter())
}

func TestTrzszOptionsServicesInjected(t *testing.T) {
	dialog := &fakeFileDialog{downloadPath: "/tmp/saved", uploadPaths: []string{"/tmp/a"}}
	clip := &fakeClipboard{}
	runner := &fakeCommandRunner{}
	confirm := &fakeConfirmPrompter{decision: ConfirmStopKeep}

	filter := &TrzszFilter{options: TrzszOptions{
		Dialog:    dialog,
		Clipboard: clip,
		Runner:    runner,
		Confirm:   confirm,
	}}

	path, err := filter.chooseDownloadPath()
	require.NoError(t, err)
	assert.Equal(t, "/tmp/saved", path)
	assert.Equal(t, 1, dialog.downloadCalls)

	paths, err := filter.chooseUploadPaths(true)
	require.NoError(t, err)
	assert.Equal(t, []string{"/tmp/a"}, paths)
	assert.True(t, dialog.uploadDir)
	assert.Equal(t, 1, dialog.uploadCalls)

	assert.Same(t, clip, filter.clipboard())
	assert.Same(t, runner, filter.commandRunner())
	assert.Same(t, confirm, filter.confirmPrompter())
}

func TestFileDialogCancellation(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(*TrzszFilter, *trzszTransfer) error
	}{
		{"download", (*TrzszFilter).downloadFiles},
		{"upload", func(f *TrzszFilter, transfer *trzszTransfer) error {
			return f.uploadFiles(transfer, false, false)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, err := range []error{context.Canceled, fmt.Errorf("file picker: %w", context.Canceled)} {
				dialog := &fakeFileDialog{downloadErr: err, uploadErr: err}
				filter := &TrzszFilter{options: TrzszOptions{Dialog: dialog}, trigger: &trzszTrigger{}}
				pair := newStreamPair(t, kProtocolVersion)
				pair.sender.tunnelConnected = false
				pair.receiver.tunnelConnected = false
				require.NoError(t, tc.run(filter, pair.receiver))
				action, err := pair.sender.recvAction()
				require.NoError(t, err)
				require.False(t, action.Confirm)
			}

			dialog := &fakeFileDialog{downloadErr: os.ErrPermission, uploadErr: os.ErrPermission}
			filter := &TrzszFilter{options: TrzszOptions{Dialog: dialog}, trigger: &trzszTrigger{}}
			require.ErrorIs(t, tc.run(filter, newTransfer(io.Discard, nil)), os.ErrPermission)
		})
	}
}

func TestTmuxHelpersUseInjectedRunner(t *testing.T) {
	t.Setenv("TMUX", "/tmp/fake-tmux-socket,1234,0")

	// Control mode: tmux prints "client_tty:control_mode:pane_width" and the
	// function must not open any tty or invoke the status-interval commands.
	runner := &fakeCommandRunner{out: []byte(":1:80")}
	mode, stdout, columns, err := checkTmuxWith(runner)
	require.NoError(t, err)
	assert.Equal(t, tmuxModeType(tmuxControlMode), mode)
	assert.Equal(t, os.Stdout, stdout)
	assert.Equal(t, int32(80), columns)
	require.Len(t, runner.outputCalls(), 1)
	assert.Equal(t, commandCall{
		name: "tmux",
		args: []string{"display-message", "-p", "#{client_tty}:#{client_control_mode}:#{pane_width}"},
	}, runner.outputCalls()[0])
	assert.Empty(t, runner.runCalls())

	// Empty client tty (detached session) maps to noTmuxMode.
	runner = &fakeCommandRunner{out: []byte(":0:80")}
	mode, _, columns, err = checkTmuxWith(runner)
	require.NoError(t, err)
	assert.Equal(t, tmuxModeType(noTmuxMode), mode)
	assert.Equal(t, int32(-1), columns)

	// A failing tmux probe surfaces an error.
	runner = &fakeCommandRunner{outErr: assert.AnError}
	_, _, _, err = checkTmuxWith(runner)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "get tmux output failed")
}

func TestTmuxStatusIntervalAndRefresh(t *testing.T) {
	runner := &fakeCommandRunner{out: []byte("30\n")}
	assert.Equal(t, "30", getTmuxStatusInterval(runner))
	assert.Equal(t, commandCall{
		name: "tmux",
		args: []string{"display-message", "-p", "#{status-interval}"},
	}, runner.outputCalls()[0])

	// Empty output falls back to the 15 second default.
	runner = &fakeCommandRunner{out: []byte("")}
	assert.Equal(t, "15", getTmuxStatusInterval(runner))

	// setw passes the interval through; empty becomes "15".
	runner = &fakeCommandRunner{}
	setTmuxStatusInterval(runner, "0")
	setTmuxStatusInterval(runner, "")
	calls := runner.runCalls()
	require.Len(t, calls, 2)
	assert.Equal(t, commandCall{name: "tmux", args: []string{"setw", "status-interval", "0"}}, calls[0])
	assert.Equal(t, commandCall{name: "tmux", args: []string{"setw", "status-interval", "15"}}, calls[1])

	// refresh-client is a Run call with no arguments.
	runner = &fakeCommandRunner{}
	tmuxRefreshClient(runner)
	assert.Equal(t, []commandCall{{name: "tmux", args: []string{"refresh-client"}}}, runner.runCalls())
}

func TestGetTerminalColumnsWithRunner(t *testing.T) {
	runner := &fakeCommandRunner{out: []byte("24 80\n")}
	assert.Equal(t, 80, getTerminalColumnsWith(runner))
	assert.Equal(t, commandCall{name: "stty", args: []string{"size"}}, runner.outputCalls()[0])

	// Malformed output and command errors both degrade to 0.
	assert.Equal(t, 0, getTerminalColumnsWith(&fakeCommandRunner{out: []byte("bad")}))
	assert.Equal(t, 0, getTerminalColumnsWith(&fakeCommandRunner{outErr: assert.AnError}))
}

func TestDetectDragFilesClipboardDedupe(t *testing.T) {
	reset := setupTestRuntime(true, false, false)
	defer reset()
	mockFileMap = map[string]bool{"/tmp/abc": false}

	// Clipboard content identical to the pasted input de-duplicates the drag.
	clip := &fakeClipboard{readText: "/tmp/abc "}
	info := detectDragFiles(osFileSystem{}, clip, defaultCommandRunner, []byte("/tmp/abc "))
	assert.Nil(t, info.files)
	assert.False(t, info.prefix)

	// Different clipboard content keeps the detected files.
	clip = &fakeClipboard{readText: "something else"}
	info = detectDragFiles(osFileSystem{}, clip, defaultCommandRunner, []byte("/tmp/abc "))
	assert.Equal(t, []string{"/tmp/abc"}, info.files)
	assert.True(t, info.prefix)
}

func TestDetectDragFilesWithCygpathUsesRunner(t *testing.T) {
	reset := setupTestRuntime(true, false, false)
	defer reset()
	mockFileMap = map[string]bool{`C:\tmp\abc`: false}

	runner := &fakeCommandRunner{out: []byte("C:\\tmp\\abc\r\n")}
	info := &dragFilesInfo{}
	detectDragFilesWithCygpath(osFileSystem{}, runner, "/fake/bin/cygpath",
		[]byte("/cygdrive/c/tmp/abc"), info)

	assert.Equal(t, []string{`C:\tmp\abc`}, info.files)
	assert.True(t, info.prefix)
	assert.Equal(t, []commandCall{{
		name: "/fake/bin/cygpath",
		args: []string{"-w", "/cygdrive/c/tmp/abc"},
	}}, runner.outputCalls())
}

type nopWriteCloser struct {
	io.Writer
}

func (nopWriteCloser) Close() error { return nil }

func newConfirmTransfer(t *testing.T, decision ConfirmDecision) (*trzszTransfer, *fakeConfirmPrompter) {
	t.Helper()
	prompter := &fakeConfirmPrompter{decision: decision}
	filter := &TrzszFilter{
		clientOut: nopWriteCloser{&testWriter{t: t}},
		options: TrzszOptions{
			Confirm: prompter,
		},
	}
	filter.trigger = &trzszTrigger{version: &trzszVersion{1, 1, 4}}
	transfer := newTransfer(nil, nil)
	transfer.trzszFilter = filter
	return transfer, prompter
}

func TestConfirmPrompterDecisions(t *testing.T) {
	tests := []struct {
		name        string
		decision    ConfirmDecision
		wantStopped bool
		wantDelete  bool
	}{
		{name: "stop and keep", decision: ConfirmStopKeep, wantStopped: true, wantDelete: false},
		{name: "stop and delete", decision: ConfirmStopDelete, wantStopped: true, wantDelete: true},
		{name: "continue", decision: ConfirmContinue, wantStopped: false, wantDelete: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transfer, prompter := newConfirmTransfer(t, tt.decision)
			transfer.confirmStopTransfer()

			require.Eventually(t, func() bool {
				return prompter.callCount() == 1
			}, 2*time.Second, 5*time.Millisecond)
			assert.Eventually(t, func() bool {
				if tt.wantStopped {
					return transfer.stopped.Load()
				}
				return !transfer.pausing.Load()
			}, 2*time.Second, 5*time.Millisecond)

			assert.Equal(t, 1, prompter.callCount())
			assert.Equal(t, tt.wantStopped, transfer.stopped.Load())
			assert.Equal(t, tt.wantDelete, transfer.stopAndDelete.Load())
			if !tt.wantStopped {
				assert.False(t, transfer.pausing.Load())
			}
		})
	}
}

func TestHandleInputCtrlCVersionGate(t *testing.T) {
	if runtime.GOARCH == "wasm" {
		t.Skip("the protocol-version prompt gate is desktop-only; wasm always goes through the prompter")
	}
	// Old protocol versions stop directly without prompting.
	transfer, prompter := newConfirmTransfer(t, ConfirmStopDelete)
	transfer.trzszFilter.trigger.version = &trzszVersion{1, 1, 2}
	transfer.handleInputCtrlC()
	assert.Eventually(t, transfer.stopped.Load, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, 0, prompter.callCount())
	assert.False(t, transfer.stopAndDelete.Load())

	// New versions invoke the injected prompter.
	transfer, prompter = newConfirmTransfer(t, ConfirmStopKeep)
	transfer.handleInputCtrlC()
	require.Eventually(t, func() bool { return prompter.callCount() == 1 }, 2*time.Second, 5*time.Millisecond)
	assert.Eventually(t, transfer.stopped.Load, 2*time.Second, 5*time.Millisecond)
}

type delayedConfirm struct {
	decision chan ConfirmDecision
	calls    int
}

func (p *delayedConfirm) ConfirmStopTransfer(io.ReadCloser, io.WriteCloser) ConfirmDecision {
	p.calls++
	return <-p.decision
}

func TestDelayedConfirmPausesTransfer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transfer, _ := newConfirmTransfer(t, ConfirmContinue)
		transfer.transferConfig.Protocol = kProtocolVersion3
		prompt := &delayedConfirm{decision: make(chan ConfirmDecision, 1)}
		transfer.trzszFilter.options.Confirm = prompt
		transfer.confirmStopTransfer()
		transfer.confirmStopTransfer()
		synctest.Wait()
		assert.True(t, transfer.pausing.Load())
		assert.Equal(t, 1, prompt.calls)
		prompt.decision <- ConfirmContinue
		synctest.Wait()
		assert.False(t, transfer.pausing.Load())
		assert.False(t, transfer.stopped.Load())
	})
}
