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
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/shlex"
)

// TrzszOptions specify the options to create a TrzszFilter.
type TrzszOptions struct {
	// TerminalColumns is the columns of the terminal.
	TerminalColumns int32
	// DetectDragFile is an optional feature.
	// If DetectDragFile is true, will detect the user input to determine whether user is dragging to upload.
	DetectDragFile bool
	// DetectTraceLog is for debugging.
	// If DetectTraceLog is true, will detect the server output to determine whether to enable trace logging.
	DetectTraceLog bool
	// EnableZmodem enable zmodem lrzsz ( rz / sz ) feature.
	EnableZmodem bool
	// EnableOSC52 enable OSC52 clipboard feature.
	EnableOSC52 bool
	// FS is the filesystem used for reading uploaded files, writing received
	// files and resolving paths. When nil, the operating system filesystem is
	// used, preserving the native CLI behavior. WASM / browser hosts can
	// inject a custom implementation (see FileSystem).
	FS FileSystem
	// Dialog provides the file choosers used by the download/upload flows.
	// When nil, the native zenity dialog is used on desktop targets and the
	// dialog is reported as cancelled on wasm targets.
	Dialog FileDialog
	// ChooseUploadFiles supplies in-memory files for a peer-requested upload.
	// An empty selection cancels. Queued uploads take precedence.
	ChooseUploadFiles func(directory bool) ([]UploadFile, error)
	// Clipboard provides clipboard access (OSC52 write-back and drag detection
	// de-duplication). When nil, the native clipboard is used on desktop
	// targets and access is a no-op on wasm targets.
	Clipboard Clipboard
	// Runner executes external commands (tmux / stty / cygpath). When nil,
	// os/exec is used on desktop targets; wasm targets return an unsupported
	// error. CLI entry points (trz / tsz / relay) keep using the package
	// default runner.
	Runner CommandRunner
	// Confirm handles the Ctrl-C stop-transfer prompt (protocol >= 1.1.3).
	// When nil, the native promptui selector is used on desktop targets; wasm
	// targets stop the transfer directly.
	Confirm ConfirmPrompter
}

// UploadFile describes a host-supplied in-memory file or directory to upload.
//
// For a regular file, Reader must provide exactly Size bytes; when Reader is
// also an io.Seeker (e.g. *bytes.Reader), the v3 prefix-hash resume protocol
// works against an existing remote file. IsDir creates an empty directory
// entry on the server (Reader and Size are ignored for directories).
type UploadFile struct {
	Name   string
	Reader io.Reader
	Size   int64
	IsDir  bool
}

// DownloadSink receives downloaded file bytes instead of the local filesystem.
//
// CreateFile is called for every file the server sends, before its bytes
// arrive. name is the validated relative path (it may contain "/" for files
// inside uploaded directories), and size is the size advertised in the file
// metadata (zero when unknown). The returned io.WriteCloser receives the file
// bytes in protocol order; Close releases the writer (also on error). Hosts
// that publish data on Close can implement Abort() error on the writer to
// discard an unfinished file instead. Stop-and-keep calls ClosePartial() error
// on individual writers that implement it, falling back to Close. Archive
// member writers stay open until the archive is verified and are aborted on
// failure when they support Abort.
// A new writer is created for each file; the host chooses the storage for
// that file. Directory entries are not passed to the sink; hosts can infer
// directories from the names of nested files.
type DownloadSink interface {
	CreateFile(name string, size int64) (io.WriteCloser, error)
}

// DownloadSinkDeleter lets a sink remove outputs created by this transfer,
// including partial files. RemoveFile uses the same name passed to CreateFile
// and should succeed if the output was already discarded.
// Without this capability, stop-and-delete reports that outputs were retained.
type DownloadSinkDeleter interface {
	DownloadSink
	RemoveFile(name string) error
}

// TrzszFilter is a filter that supports trzsz ( trz / tsz ).
type TrzszFilter struct {
	clientIn              io.Reader
	clientOut             io.WriteCloser
	serverIn              io.WriteCloser
	serverOut             io.Reader
	options               TrzszOptions
	transfer              atomic.Pointer[trzszTransfer]
	zmodem                atomic.Pointer[zmodemTransfer]
	progress              atomic.Pointer[textProgressBar]
	trigger               *trzszTrigger
	pendingUpload         atomic.Pointer[uploadRequest]
	uploadCommandMu       sync.Mutex
	dragInputBuffer       *bytes.Buffer
	dragBufferMutex       sync.Mutex
	interrupting          atomic.Bool
	skipUploadCommand     atomic.Bool
	uploadCommandIsNotTrz atomic.Bool
	logger                *traceLogger
	allowedAutoUploadDirs atomic.Pointer[[]string]
	defaultUploadPath     atomic.Pointer[string]
	defaultDownloadPath   atomic.Pointer[string]
	dragFileUploadCommand atomic.Pointer[string]
	currentUploadCommand  atomic.Pointer[string]
	tunnelConnector       atomic.Pointer[func(int) net.Conn]
	redrawScreenFunc      atomic.Pointer[func()]
	transferStateCallback atomic.Pointer[func(bool)]
	osc52Sequence         *bytes.Buffer
	progressColorPair     atomic.Pointer[string]
	oneTimeUploadFiles    []string
	oneTimeUploadResult   chan error
	hidingCursor          bool
	closed                atomic.Bool
	zmodemAutoRename      atomic.Pointer[bool]
	downloadSink          atomic.Pointer[downloadSinkHolder]
}

// downloadSinkHolder wraps the DownloadSink interface because atomic.Pointer
// cannot be instantiated with an interface type parameter.
type downloadSinkHolder struct {
	sink DownloadSink
}

// NewTrzszFilter create a TrzszFilter to support trzsz ( trz / tsz ).
//
// ┌────────┐   ClientIn   ┌─────────────┐   ServerIn   ┌────────┐
// │        ├─────────────►│             ├─────────────►│        │
// │ Client │              │ TrzszFilter │              │ Server │
// │        │◄─────────────┤             │◄─────────────┤        │
// └────────┘   ClientOut  └─────────────┘   ServerOut  └────────┘
//
// Please specify the columns of the terminal in options.TerminalColumns.
//
// Note that if you pass os.Stdout directly as clientOut,
// os.Stdout will be closed when serverOut is closed,
// and you will no longer be able to use os.Stdout to output anything else.
func NewTrzszFilter(clientIn io.Reader, clientOut io.WriteCloser,
	serverIn io.WriteCloser, serverOut io.Reader, options TrzszOptions) *TrzszFilter {
	filter := &TrzszFilter{
		clientIn:  clientIn,
		clientOut: clientOut,
		serverIn:  serverIn,
		serverOut: serverOut,
		options:   options,
	}
	if options.DetectTraceLog {
		filter.logger = newTraceLogger(filter.fileSystem())
	}
	go filter.wrapInput()
	go filter.wrapOutput()
	return filter
}

// SetTerminalColumns sets the latest columns of the terminal.
func (filter *TrzszFilter) SetTerminalColumns(columns int32) {
	filter.options.TerminalColumns = columns
	if progress := filter.progress.Load(); progress != nil {
		progress.setTerminalColumns(columns)
	}
}

// IsTransferringFiles returns whether trzsz is transferring files.
func (filter *TrzszFilter) IsTransferringFiles() bool {
	return filter.transfer.Load() != nil
}

// IsUploadingFiles reports whether the active transfer sends files to the peer.
func (filter *TrzszFilter) IsUploadingFiles() bool {
	transfer := filter.transfer.Load()
	return transfer != nil && transfer.uploading
}

// StopTransferringFiles cancels a pending upload and stops an active transfer.
func (filter *TrzszFilter) StopTransferringFiles(stopAndDelete bool) {
	filter.pendingUpload.Swap(nil).finish(errStopped)
	if transfer := filter.transfer.Load(); transfer != nil {
		transfer.stopTransferringFiles(stopAndDelete)
	}
}

// UploadFiles try to upload the files and directories asynchronously.
//
// Returns nil means added to the upload queue, not mean that the upload is successful.
// Returns error if an error occurs before adding to the upload queue.
func (filter *TrzszFilter) UploadFiles(filePaths []string) error {
	fsys := filter.fileSystem()
	hasDir := false
	for _, path := range filePaths {
		info, err := fsys.Stat(path)
		if err != nil {
			return err
		}
		if _, err := checkPathsReadable(fsys, []string{path}, info.IsDir()); err != nil {
			return err
		}
		if info.IsDir() {
			hasDir = true
		}
	}
	return filter.queueUpload(&uploadRequest{files: filePaths, hasDir: hasDir})
}

// OneTimeUpload upload one time while the server is already running trz / rz.
func (filter *TrzszFilter) OneTimeUpload(filePaths []string) (<-chan error, error) {
	if len(filePaths) == 0 {
		return nil, fmt.Errorf("nothing to upload")
	}
	fsys := filter.fileSystem()
	for _, path := range filePaths {
		info, err := fsys.Stat(path)
		if err != nil {
			return nil, err
		}
		if _, err := checkPathsReadable(fsys, []string{path}, info.IsDir()); err != nil {
			return nil, err
		}
	}
	filter.oneTimeUploadFiles = filePaths
	filter.oneTimeUploadResult = make(chan error, 1)
	go func() {
		time.Sleep(10 * time.Second)
		if filter.oneTimeUploadFiles != nil {
			filter.oneTimeUploadResult <- fmt.Errorf(
				"the upload did not start, possibly because trzsz is not installed or trz is not found on the server")
		}
	}()
	return filter.oneTimeUploadResult, nil
}

// UploadReader queues a single in-memory file for upload, analogous to
// UploadFiles but without requiring a filesystem path. Returns nil means the
// file was added to the upload queue, not that the upload succeeded.
func (filter *TrzszFilter) UploadReader(name string, r io.Reader, size int64) error {
	return filter.UploadReaders([]UploadFile{{Name: name, Reader: r, Size: size}})
}

// UploadReaders queues one or more host-supplied files/directories for
// upload, analogous to UploadFiles but reading bytes from memory instead of
// the filesystem. The same trigger flow is used: the trz upload command is
// sent to the server, and the queued sources are consumed when the server
// starts the transfer. UploadFiles and UploadReaders must not run at the
// same time; calling while a transfer is active or an upload is queued returns
// an error.
func (filter *TrzszFilter) UploadReaders(files []UploadFile) error {
	info, err := prepareUploadReaders(files)
	if err != nil {
		return err
	}
	return filter.queueUpload(info)
}

// UploadReadersWithResult queues one transfer and reports its final error,
// including cancellation before the peer starts the transfer.
func (filter *TrzszFilter) UploadReadersWithResult(files []UploadFile) (<-chan error, error) {
	info, err := prepareUploadReaders(files)
	if err != nil {
		return nil, err
	}
	info.result = make(chan error, 1)
	if err := filter.queueUpload(info); err != nil {
		return nil, err
	}
	return info.result, nil
}

func prepareUploadReaders(files []UploadFile) (*uploadRequest, error) {
	if len(files) == 0 {
		return nil, fmt.Errorf("nothing to upload")
	}

	sources := make([]*sourceFile, 0, len(files))
	hasDir := false
	for i, file := range files {
		if err := validatePathComponent(file.Name); err != nil {
			return nil, err
		}
		if file.IsDir {
			hasDir = true
		} else {
			if file.Reader == nil {
				return nil, simpleTrzszError("Upload file [%s] has no reader", file.Name)
			}
			if file.Size < 0 {
				return nil, simpleTrzszError("Upload file [%s] has invalid size %d", file.Name, file.Size)
			}
		}
		sources = append(sources, &sourceFile{
			PathID:  i,
			RelPath: []string{file.Name},
			IsDir:   file.IsDir,
			Size:    file.Size,
			stream:  file.Reader,
		})
	}

	if err := checkDuplicateNames(sources); err != nil {
		return nil, err
	}

	return &uploadRequest{hasDir: hasDir, sources: sources}, nil
}

// SetDownloadSink routes downloaded file bytes to sink instead of writing
// them to the filesystem. Pass nil to restore the default filesystem
// behavior. The sink is snapshotted when a download transfer starts, so it
// must be set before the server triggers tsz.
func (filter *TrzszFilter) SetDownloadSink(sink DownloadSink) {
	if sink == nil {
		filter.downloadSink.Store(nil)
		return
	}
	filter.downloadSink.Store(&downloadSinkHolder{sink: sink})
}

func (filter *TrzszFilter) getDownloadSink() DownloadSink {
	if holder := filter.downloadSink.Load(); holder != nil {
		return holder.sink
	}
	return nil
}

// ResetTerminal reset the terminal settings.
func (filter *TrzszFilter) ResetTerminal() {
	if filter.hidingCursor {
		showCursor(filter.clientOut)
		filter.hidingCursor = false
	}
}

// SetAllowedAutoUploadDirs sets the directories allowed for auto upload.
func (filter *TrzszFilter) SetAllowedAutoUploadDirs(dirs string) error {
	var candidateDirs []string
	fsys := filter.fileSystem()
	if dirs != "" {
		if info, err := fsys.Stat(dirs); err == nil && info.IsDir() {
			candidateDirs = []string{dirs}
		} else {
			paths, err := shlex.Split(dirs)
			if err != nil {
				return fmt.Errorf("parse allowed upload directories failed: %v", err)
			}
			candidateDirs = paths
		}
	}

	var allowedDirs []string
	for _, path := range candidateDirs {
		dir, err := resolveAbsoluteDir(fsys, path)
		if err != nil {
			return err
		}
		allowedDirs = append(allowedDirs, dir)
	}

	filter.allowedAutoUploadDirs.Store(&allowedDirs)
	return nil
}

// SetDefaultUploadPath sets the default open path while choosing upload files.
func (filter *TrzszFilter) SetDefaultUploadPath(path string) error {
	if path == "" {
		filter.defaultUploadPath.Store(&path)
		return nil
	}
	dir, err := resolveAbsoluteDir(filter.fileSystem(), path)
	if err != nil {
		return err
	}
	if !strings.HasSuffix(dir, string(os.PathSeparator)) {
		dir += string(os.PathSeparator)
	}
	filter.defaultUploadPath.Store(&dir)
	return nil
}

// SetDefaultDownloadPath sets the path to automatically save while downloading files.
func (filter *TrzszFilter) SetDefaultDownloadPath(path string) error {
	if path == "" {
		filter.defaultDownloadPath.Store(&path)
		return nil
	}
	dir, err := resolveAbsoluteDir(filter.fileSystem(), path)
	if err != nil {
		return err
	}
	filter.defaultDownloadPath.Store(&dir)
	return nil
}

// SetDragFileUploadCommand sets the command to execute while dragging files to upload.
func (filter *TrzszFilter) SetDragFileUploadCommand(command string) {
	filter.uploadCommandIsNotTrz.Store(false)
	if command != "" {
		tokens, err := shlex.Split(command)
		if err == nil && len(tokens) > 0 {
			name := filepath.Base(tokens[0])
			if name != "trz" && name != "trz.exe" {
				filter.uploadCommandIsNotTrz.Store(true)
			}
		}
	}
	filter.dragFileUploadCommand.Store(&command)
}

// SetProgressColorPair sets the color pair for the progress bar.
func (filter *TrzszFilter) SetProgressColorPair(colorPair string) {
	filter.progressColorPair.Store(&colorPair)
}

// SetTunnelConnector sets the connector for tunnel transferring.
func (filter *TrzszFilter) SetTunnelConnector(connector func(int) net.Conn) {
	if connector == nil {
		filter.tunnelConnector.Store(nil)
		return
	}
	filter.tunnelConnector.Store(&connector)
}

// SetRedrawScreenFunc sets the RedrawScreen function for transfer completed.
func (filter *TrzszFilter) SetRedrawScreenFunc(redrawScreenFunc func()) {
	if redrawScreenFunc == nil {
		filter.redrawScreenFunc.Store(nil)
		return
	}
	filter.redrawScreenFunc.Store(&redrawScreenFunc)
}

// SetTransferStateCallback sets the callback for starting and ending the transfer.
func (filter *TrzszFilter) SetTransferStateCallback(transferStateCallback func(transferring bool)) {
	if transferStateCallback == nil {
		filter.transferStateCallback.Store(nil)
		return
	}
	filter.transferStateCallback.Store(&transferStateCallback)
}

// SetZmodemAutoRename sets whether to automatically rename files when conflicts occur during Zmodem transfers.
func (filter *TrzszFilter) SetZmodemAutoRename(autoRename bool) {
	filter.zmodemAutoRename.Store(&autoRename)
}

// Close to let the filter gracefully exit.
func (filter *TrzszFilter) Close() {
	filter.closed.Store(true)
	filter.pendingUpload.Swap(nil).finish(io.ErrClosedPipe)
}

func (filter *TrzszFilter) readTrzszConfig() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	path := filepath.Join(home, ".trzsz.conf")
	file, err := filter.fileSystem().Open(path)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		idx := strings.Index(line, "#")
		if idx >= 0 {
			line = line[:idx]
		}
		idx = strings.Index(line, "=")
		if idx < 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(line[:idx]))
		value := strings.TrimSpace(line[idx+1:])
		if name == "" || value == "" {
			continue
		}
		switch {
		case name == "allowedautouploaddirs" && filter.allowedAutoUploadDirs.Load() == nil:
			if err := filter.SetAllowedAutoUploadDirs(value); err != nil {
				warning("AllowedAutoUploadDirs %q is invalid: %v", value, err)
			}
		case name == "defaultuploadpath" && filter.defaultUploadPath.Load() == nil:
			if err := filter.SetDefaultUploadPath(value); err != nil {
				warning("DefaultUploadPath %q is invalid: %v", value, err)
			}
		case name == "defaultdownloadpath" && filter.defaultDownloadPath.Load() == nil:
			if err := filter.SetDefaultDownloadPath(value); err != nil {
				warning("DefaultDownloadPath %q is invalid: %v", value, err)
			}
		case name == "dragfileuploadcommand" && filter.dragFileUploadCommand.Load() == nil:
			filter.SetDragFileUploadCommand(value)
		case name == "progresscolorpair" && filter.progressColorPair.Load() == nil:
			filter.SetProgressColorPair(value)
		case name == "zmodemautorename" && filter.zmodemAutoRename.Load() == nil:
			switch strings.ToLower(value) {
			case "on", "true", "yes", "1":
				filter.SetZmodemAutoRename(true)
			case "off", "false", "no", "0":
				filter.SetZmodemAutoRename(false)
			default:
				warning("ZmodemAutoRename %q is invalid", value)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		warning("read config %q failed: %v", path, err)
	}
}

func (filter *TrzszFilter) chooseDownloadPath() (string, error) {
	savePath := ""
	if path := filter.defaultDownloadPath.Load(); path != nil {
		savePath = *path
	}
	if savePath != "" {
		time.Sleep(50 * time.Millisecond) // wait for all output to show
		return savePath, nil
	}
	return filter.fileDialog().ChooseDownloadPath()
}

func (filter *TrzszFilter) chooseUploadPaths(directory bool) ([]string, error) {
	if len(filter.oneTimeUploadFiles) > 0 {
		files := filter.oneTimeUploadFiles
		filter.oneTimeUploadFiles = nil
		return files, nil
	}
	if pending := filter.pendingUpload.Load(); pending != nil && len(pending.sources) == 0 && filter.pendingUpload.CompareAndSwap(pending, nil) {
		return pending.files, nil
	}
	return filter.fileDialog().ChooseUploadPaths(directory)
}

func (filter *TrzszFilter) createProgressBar(quiet bool, tmuxPaneColumns int32) {
	if quiet {
		filter.progress.Store(nil)
		return
	}
	colorPair := ""
	if color := filter.progressColorPair.Load(); color != nil {
		colorPair = *color
	}
	filter.progress.Store(newTextProgressBar(filter.clientOut, filter.options.TerminalColumns,
		tmuxPaneColumns, filter.trigger.tmuxPrefix, colorPair))
}

func (filter *TrzszFilter) resetProgressBar() {
	if progress := filter.progress.Load(); progress != nil {
		progress.showCursor()
	}
	filter.progress.Store(nil)
}

func (filter *TrzszFilter) downloadFiles(transfer *trzszTransfer) error {
	var path string
	if transfer.downloadSink == nil {
		var err error
		path, err = filter.chooseDownloadPath()
		if errors.Is(err, context.Canceled) {
			return transfer.sendAction(false, filter.trigger.version, filter.trigger.winServer)
		}
		if err != nil {
			return err
		}
		if err := checkPathWritable(filter.fileSystem(), path); err != nil {
			return err
		}
	}

	if err := transfer.sendAction(true, filter.trigger.version, filter.trigger.winServer); err != nil {
		return err
	}
	config, err := transfer.recvConfig()
	if err != nil {
		return err
	}

	filter.createProgressBar(config.Quiet, config.TmuxPaneColumns)
	defer filter.resetProgressBar()

	localNames, err := transfer.recvFiles(path, filter.progress.Load())
	if err != nil {
		return err
	}

	return transfer.clientExit(formatSavedFiles(localNames, path))
}

func (filter *TrzszFilter) uploadFiles(transfer *trzszTransfer, directory bool, filesSpecified bool) error {
	var files []*sourceFile
	if !filesSpecified {
		if pending := filter.pendingUpload.Load(); pending != nil && len(pending.sources) > 0 && filter.pendingUpload.CompareAndSwap(pending, nil) {
			// Host-supplied byte-stream uploads bypass the path dialog and
			// filesystem checks; names were validated in UploadReaders.
			files = pending.sources
			transfer.uploadRequest = pending
		} else if choose := filter.options.ChooseUploadFiles; choose != nil && pending == nil && len(filter.oneTimeUploadFiles) == 0 {
			selected, err := choose(directory)
			if err != nil {
				return err
			}
			if len(selected) == 0 {
				return transfer.sendAction(false, filter.trigger.version, filter.trigger.winServer)
			}
			info, err := prepareUploadReaders(selected)
			if err != nil {
				return err
			}
			files = info.sources
		} else {
			paths, err := filter.chooseUploadPaths(directory)
			if errors.Is(err, context.Canceled) {
				return transfer.sendAction(false, filter.trigger.version, filter.trigger.winServer)
			}
			if err != nil {
				return err
			}
			files, err = checkPathsReadable(filter.fileSystem(), paths, directory)
			if err != nil {
				return err
			}
		}
	}

	if err := transfer.sendAction(true, filter.trigger.version, filter.trigger.winServer); err != nil {
		return err
	}
	config, err := transfer.recvConfig()
	if err != nil {
		return err
	}

	if filesSpecified {
		if len(config.ClientFiles) == 0 {
			return simpleTrzszError("No files specified to upload")
		}
		if err := filter.checkAutoUploadAllowed(config.ClientFiles); err != nil {
			return err
		}
		files, err = checkPathsReadable(filter.fileSystem(), config.ClientFiles, directory)
		if err != nil {
			return err
		}
	}

	if config.Overwrite {
		if err := checkDuplicateNames(files); err != nil {
			return err
		}
	}

	filter.createProgressBar(config.Quiet, config.TmuxPaneColumns)
	defer filter.resetProgressBar()

	remoteNames, err := transfer.sendFiles(files, filter.progress.Load())
	if err != nil {
		return err
	}
	return transfer.clientExit(formatSavedFiles(remoteNames, ""))
}

func (filter *TrzszFilter) checkAutoUploadAllowed(files []string) error {
	allowedDirs := filter.allowedAutoUploadDirs.Load()
	if allowedDirs == nil || len(*allowedDirs) == 0 {
		return simpleTrzszError("Auto upload is disabled: no allowed upload directories configured")
	}

	for _, file := range files {
		if !filepath.IsAbs(file) {
			return simpleTrzszError("File path must be absolute: %s", file)
		}

		allowed := false
		for _, absDir := range *allowedDirs {
			if isPathWithinDir(file, absDir, true) {
				allowed = true
				break
			}
		}

		if !allowed {
			return simpleTrzszError("File is outside the allowed auto upload directories: %s", file)
		}
	}

	return nil
}

func (filter *TrzszFilter) handleTrzsz() {
	transfer := newTransfer(filter.serverIn, nil)
	transfer.fs = filter.fileSystem()
	transfer.uploading = filter.trigger.mode != 'S'
	if !transfer.uploading {
		transfer.downloadSink = filter.getDownloadSink()
	}
	transfer.trzszFilter = filter
	transfer.flushInTime = isWindowsEnvironment() || filter.trigger.winServer
	if filter.trigger.tmuxPaneID != "" {
		transfer.tmuxPaneID = []byte(filter.trigger.tmuxPaneID)
		transfer.tmuxInputAckChan = make(chan bool, 100)
	}

	// Register initialization before publishing the transfer to terminal readers.
	transfer.tunnelInitWG.Add(1)
	if !filter.transfer.CompareAndSwap(nil, transfer) {
		transfer.tunnelInitWG.Done()
		return
	}
	if callback := filter.transferStateCallback.Load(); callback != nil {
		go (*callback)(true)
	}
	released := make(chan struct{})
	defer close(released)
	defer func() {
		if filter.transfer.CompareAndSwap(transfer, nil) {
			if callback := filter.transferStateCallback.Load(); callback != nil {
				go (*callback)(false)
			}
		}
	}()

	if connector := filter.tunnelConnector.Load(); connector != nil {
		transfer.connectToTunnel(*connector, filter.trigger.uniqueID, filter.trigger.tunnelPort)
	}
	transfer.tunnelInitWG.Done()

	// A caller awaiting an upload may immediately queue another one. Publish
	// its result after both the worker and foreground session have finished.
	done := make(chan struct{})
	go func() {
		var err error
		defer func() {
			if p := recover(); p != nil {
				err = newTrzszError(fmt.Sprintf("%v", p), "panic", true)
				transfer.clientError(err)
			}
			close(done)
			if transfer.uploadRequest != nil {
				<-released
				transfer.uploadRequest.finish(err)
			}
		}()
		switch filter.trigger.mode {
		case 'S':
			err = filter.downloadFiles(transfer)
		case 'R':
			err = filter.uploadFiles(transfer, false, false)
			filter.setOneTimeUploadResult(err)
		case 'D':
			err = filter.uploadFiles(transfer, true, false)
			filter.setOneTimeUploadResult(err)
		case 'F':
			err = filter.uploadFiles(transfer, true, true)
		}
		if err != nil {
			transfer.clientError(err)
		}
		transfer.cleanup()
	}()

	select {
	case <-done:
	case <-transfer.background():
	}
	transfer.tmuxAckWaitGroup.Wait()
}

func (filter *TrzszFilter) setOneTimeUploadResult(err error) {
	if filter.oneTimeUploadResult == nil {
		return
	}
	filter.oneTimeUploadResult <- err
	close(filter.oneTimeUploadResult)
	filter.oneTimeUploadResult = nil
}

type uploadRequest struct {
	files      []string
	sources    []*sourceFile
	hasDir     bool
	tmuxPaneID string
	tmuxBlocks int
	result     chan error
}

func (request *uploadRequest) finish(err error) {
	if request != nil && request.result != nil {
		request.result <- err
		close(request.result)
	}
}

func (filter *TrzszFilter) queueUpload(request *uploadRequest) error {
	if filter.IsTransferringFiles() {
		return simpleTrzszError("Is transferring files now")
	}
	if !filter.pendingUpload.CompareAndSwap(nil, request) {
		return simpleTrzszError("an upload is already queued")
	}
	if filter.closed.Load() {
		filter.pendingUpload.CompareAndSwap(request, nil)
		return simpleTrzszError("Filter is closed")
	}
	go filter.sendUploadCommand(request)
	return nil
}

func (filter *TrzszFilter) sendUploadCommand(request *uploadRequest) {
	filter.uploadCommandMu.Lock()
	defer filter.uploadCommandMu.Unlock()
	if filter.pendingUpload.Load() != request {
		return
	}
	writeCommand := func(data []byte) bool {
		if err := writeAll(filter.serverIn, data); err != nil {
			if filter.pendingUpload.CompareAndSwap(request, nil) {
				request.finish(err)
				_, _ = fmt.Fprintf(filter.clientOut, "Upload command failed: %v\r\n", err)
			}
			return false
		}
		return true
	}
	filter.interrupting.Store(true)
	defer filter.interrupting.Store(false)
	if request.tmuxPaneID != "" {
		if count := request.tmuxBlocks - 1; count > 0 {
			now := time.Now().Unix()
			ack := fmt.Appendf(nil, "%%begin %d 1 1\r\n%%end %d 1 1\r\n", now, now)
			for range count {
				_, _ = os.Stderr.Write(ack)
			}
		}
		if !writeCommand(fmt.Appendf(nil, "send -t %%%s 0x3\r", request.tmuxPaneID)) {
			return
		}
		time.Sleep(300 * time.Millisecond) // sleep a bit longer to avoid iTerm2 receiving %begin/%end
	} else {
		if !writeCommand([]byte{0x03}) {
			return
		}
	}
	time.Sleep(200 * time.Millisecond)
	filter.interrupting.Store(false)
	if filter.pendingUpload.Load() != request {
		return
	}

	filter.skipUploadCommand.Store(true)
	command := ""
	if cmd := filter.dragFileUploadCommand.Load(); cmd != nil {
		command = *cmd
	}
	if command == "" {
		command = "trz"
	}
	if request.hasDir && !filter.uploadCommandIsNotTrz.Load() {
		command += " -d"
	}
	filter.currentUploadCommand.Store(&command)

	command += "\r"
	buffer := []byte(command)
	if request.tmuxPaneID != "" {
		var buf bytes.Buffer
		buf.WriteString("send -t %")
		buf.WriteString(request.tmuxPaneID)
		buf.WriteByte(' ')
		buf.Write(convertToHexStrings(buffer))
		buf.WriteByte('\r')
		buffer = buf.Bytes()
	}

	if filter.logger != nil {
		filter.logger.writeTraceLog(buffer, "upload")
	}
	writeCommand(buffer) // The request stays queued until consumed or cancelled.
}

func (filter *TrzszFilter) sendInput(buf []byte, detectDragFile *atomic.Bool) {
	if filter.logger != nil {
		filter.logger.writeTraceLog(buf, "stdin")
	}

	if transfer := filter.transfer.Load(); transfer != nil {
		transfer.handleClientInput(buf)
		return
	}

	if len(buf) == 1 && buf[0] == 0x03 {
		filter.pendingUpload.Swap(nil).finish(errStopped)
	}

	if filter.options.EnableZmodem {
		if zmodem := filter.zmodem.Load(); zmodem != nil {
			if len(buf) == 1 && buf[0] == '\x03' {
				zmodem.stopTransferringFiles() // `ctrl + c` to stop transferring files
			}
			if zmodem.isTransferringFiles() {
				return
			}
		}
	}

	if detectDragFile.Load() {
		filter.dragBufferMutex.Lock()
		defer filter.dragBufferMutex.Unlock()
		if filter.dragInputBuffer != nil {
			filter.dragInputBuffer.Write(buf)
			return
		}
		if dragInfo := detectDragFiles(filter.fileSystem(), filter.clipboard(), filter.commandRunner(), buf); dragInfo.files != nil || dragInfo.prefix {
			filter.dragInputBuffer = bytes.NewBuffer(nil)
			filter.dragInputBuffer.Write(buf)
			go func() {
				time.Sleep(300 * time.Millisecond)
				filter.dragBufferMutex.Lock()
				defer filter.dragBufferMutex.Unlock()
				buffer := filter.dragInputBuffer.Bytes()
				filter.dragInputBuffer = nil
				if dragInfo := detectDragFiles(filter.fileSystem(), filter.clipboard(), filter.commandRunner(), buffer); dragInfo.files != nil {
					_ = filter.queueUpload(&uploadRequest{
						files: dragInfo.files, hasDir: dragInfo.hasDir,
						tmuxPaneID: dragInfo.tmuxPaneID, tmuxBlocks: dragInfo.tmuxBlocks,
					})
					return // don't sent the file paths to server
				}
				_ = writeAll(filter.serverIn, buffer)
			}()
			return
		}
	}

	_ = writeAll(filter.serverIn, buf)
}

func (filter *TrzszFilter) wrapInput() {
	defer func() { _ = filter.serverIn.Close() }()
	buffer := make([]byte, 32*1024)
	var detectDragFile atomic.Bool
	if filter.options.DetectDragFile {
		go func() {
			if isWarpTerminal() {
				// for old warp terminal, if detect drag file too early may cause block feature to not work.
				time.Sleep(time.Second)
			}
			detectDragFile.Store(true)
		}()
	}
	for {
		n, err := filter.clientIn.Read(buffer)
		if n > 0 {
			filter.sendInput(buffer[0:n], &detectDragFile)
		}
		if err == io.EOF {
			if isRunningOnWindows() && !filter.closed.Load() {
				filter.sendInput([]byte{0x1A}, &detectDragFile) // ctrl + z
				time.Sleep(100 * time.Millisecond)              // give it a break just in case of real EOF
				continue
			}
			break
		} else if err != nil {
			break
		}
	}
}

func (filter *TrzszFilter) wrapOutput() {
	defer filter.Close()
	defer func() { _ = filter.clientOut.Close() }()
	const bufSize = 32 * 1024
	buffer := make([]byte, bufSize)
	detector := newTrzszDetector(false, false)
	var triggerBuffer trzszTriggerBuffer
	for {
		n, err := filter.serverOut.Read(buffer)
		buf := buffer[:n]
		transfer := filter.transfer.Load()
		alreadyWritten := 0
		if runtime.GOARCH == "wasm" && transfer == nil && n > 0 {
			buf, alreadyWritten = triggerBuffer.push(buf)
		}
		if len(buf) > alreadyWritten {
			if transfer != nil {
				transfer.addReceivedData(buf, false)
				buffer = make([]byte, bufSize)
				continue
			}
			if filter.logger != nil {
				buf = filter.logger.writeTraceLog(buf, "svrout")
			}
			if filter.options.EnableZmodem {
				if zmodem := filter.zmodem.Load(); zmodem != nil {
					if zmodem.handleServerOutput(buf) {
						continue
					} else {
						showCursor(filter.clientOut)
						filter.hidingCursor = false
						if filter.zmodem.CompareAndSwap(zmodem, nil) {
							if callback := filter.transferStateCallback.Load(); callback != nil {
								go (*callback)(false)
							}
						}
					}
				}
			}
			if filter.options.EnableOSC52 {
				filter.detectOSC52(buf)
			}

			var trigger *trzszTrigger
			buf, trigger = detector.detectTrzsz(buf, true)
			buf = buf[alreadyWritten:]
			if trigger != nil {
				_ = writeAll(filter.clientOut, buf)
				filter.trigger = trigger
				go filter.handleTrzsz()
				continue
			}
			if filter.interrupting.Load() {
				continue
			}
			if filter.skipUploadCommand.Load() {
				filter.skipUploadCommand.Store(false)
				output := strings.TrimRight(string(trimVT100(buf)), "\r\n")
				if command := filter.currentUploadCommand.Load(); command != nil && *command == output {
					_ = writeAll(filter.clientOut, []byte("\r\n"))
					continue
				}
			}

			if filter.options.EnableZmodem {
				autoRename := false
				if v := filter.zmodemAutoRename.Load(); v != nil {
					autoRename = *v
				}
				if zmodem := detectZmodem(buf, autoRename); zmodem != nil {
					_ = writeAll(filter.clientOut, buf)
					zmodem.redrawScreen = filter.redrawScreenFunc.Load()
					if filter.zmodem.CompareAndSwap(nil, zmodem) {
						if callback := filter.transferStateCallback.Load(); callback != nil {
							go (*callback)(true)
						}
						hideCursor(filter.clientOut)
						filter.hidingCursor = true
						go zmodem.handleZmodemEvent(filter.logger, filter.serverIn, filter.clientOut,
							func() ([]string, error) {
								return filter.chooseUploadPaths(false)
							},
							filter.chooseDownloadPath)
						if filter.oneTimeUploadResult != nil {
							go func() {
								for zmodem.isTransferringFiles() {
									time.Sleep(100 * time.Millisecond)
								}
								filter.setOneTimeUploadResult(nil)
							}()
						}
						continue
					}
				}
			}

			_ = writeAll(filter.clientOut, buf)
		}
		if err != nil {
			break
		}
	}
	_ = writeAll(filter.clientOut, triggerBuffer.pending[triggerBuffer.written():])
}

func (filter *TrzszFilter) detectOSC52(buf []byte) {
	for len(buf) > 0 {
		if filter.osc52Sequence == nil {
			for {
				pos := bytes.Index(buf, []byte("\x1b]52;"))
				if pos < 0 {
					return
				}
				buf = buf[pos+5:]
				if len(buf) < 2 {
					return
				}
				if (buf[0] == 'c' || buf[0] == 'p') && buf[1] == ';' {
					buf = buf[2:]
					break
				}
				buf = buf[2:]
			}

			pos := bytes.IndexAny(buf, "\a\x1b")
			if pos < 0 {
				filter.osc52Sequence = bytes.NewBuffer(nil)
				filter.osc52Sequence.Write(buf)
				return
			}

			filter.writeToClipboard(buf[:pos])
			buf = buf[pos+1:]
			continue
		}

		pos := bytes.IndexAny(buf, "\a\x1b")
		if pos < 0 {
			filter.osc52Sequence.Write(buf)
			if filter.osc52Sequence.Len() > 100000 {
				for _, b := range buf {
					if (b < 'A' || b > 'Z') && (b < 'a' || b > 'z') && (b < '0' || b > '9') && b != '+' && b != '/' && b != '=' {
						// something went wrong, just ignore it
						filter.osc52Sequence = nil
						return
					}
				}
			}
			return
		}

		filter.osc52Sequence.Write(buf[:pos])
		filter.writeToClipboard(filter.osc52Sequence.Bytes())
		filter.osc52Sequence = nil
		buf = buf[pos+1:]
	}
}

func (filter *TrzszFilter) writeToClipboard(buf []byte) {
	text, err := base64.StdEncoding.DecodeString(string(buf))
	if err != nil {
		return
	}
	_ = filter.clipboard().Write(string(text))
}
