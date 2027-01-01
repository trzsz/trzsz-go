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
	"bytes"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/term"
)

const (
	kProtocolVersion2 = 2
	kProtocolVersion3 = 3
	kProtocolVersion4 = 4
	kProtocolVersion  = kProtocolVersion4

	kLastChunkTimeCount = 10
)

type transferAction struct {
	Lang             string `json:"lang"`
	Version          string `json:"version"`
	Confirm          bool   `json:"confirm"`
	Newline          string `json:"newline"`
	Protocol         int    `json:"protocol"`
	SupportBinary    bool   `json:"binary"`
	SupportDirectory bool   `json:"support_dir"`
	TunnelConnected  bool   `json:"tunnel"`
	SupportFork      bool   `json:"fork"`
	TmuxIntegration  bool   `json:"tmuxcc"`
}

type transferConfig struct {
	Quiet           bool         `json:"quiet"`
	Binary          bool         `json:"binary"`
	Directory       bool         `json:"directory"`
	Overwrite       bool         `json:"overwrite"`
	Timeout         int          `json:"timeout"`
	Newline         string       `json:"newline"`
	Protocol        int          `json:"protocol"`
	MaxBufSize      int64        `json:"bufsize"`
	EscapeTable     *escapeTable `json:"escape_chars"`
	TmuxPaneColumns int32        `json:"tmux_pane_width"`
	TmuxOutputJunk  bool         `json:"tmux_output_junk"`
	CompressType    compressType `json:"compress"`
	Fork            bool         `json:"fork"`
	ClientFiles     []string     `json:"client_files"`
}

type trzszTransfer struct {
	buffer           *trzszBuffer
	writer           io.Writer
	stopped          atomic.Bool
	stopAndDelete    atomic.Bool
	pausing          atomic.Bool
	pauseIdx         atomic.Uint32
	pauseBeginTime   atomic.Int64
	resumeBeginTime  atomic.Pointer[time.Time]
	lastInputTime    atomic.Int64
	cleanTimeout     time.Duration
	lastChunkTimeArr [kLastChunkTimeCount]time.Duration
	lastChunkTimeIdx int
	stdinState       *term.State
	fileNameMap      map[int]string
	sinkNames        map[string]bool
	windowsProtocol  bool
	flushInTime      bool
	bufInitWG        sync.WaitGroup
	bufInitPhase     atomic.Bool
	bufferSize       atomic.Int64
	savedSteps       atomic.Int64
	transferConfig   transferConfig
	trzszFilter      *TrzszFilter
	fs               FileSystem
	downloadSink     DownloadSink
	uploading        bool
	uploadRequest    *uploadRequest
	createdFiles     []string
	sinkFiles        []string
	rootPath         string
	tunnelConnected  bool
	tunnelConn       atomic.Pointer[net.Conn]
	tunnelInitWG     sync.WaitGroup
	bgChan           chan struct{}
	termReseted      atomic.Bool
	tmuxPaneID       []byte
	tmuxInputBuf     []byte
	tmuxOutputBuf    []byte
	tmuxInputMutex   sync.Mutex
	tmuxInputAckChan chan bool
	tmuxBeginBuffer  []byte
	tmuxAckWaitGroup sync.WaitGroup
	promptPipeWriter atomic.Pointer[io.PipeWriter]
	confirmPending   atomic.Bool
}

func newTransfer(writer io.Writer, stdinState *term.State) *trzszTransfer {
	t := &trzszTransfer{
		buffer:       newTrzszBuffer(),
		writer:       writer,
		cleanTimeout: 100 * time.Millisecond,
		stdinState:   stdinState,
		fileNameMap:  make(map[int]string),
		transferConfig: transferConfig{
			Timeout:    20,
			Newline:    "\n",
			MaxBufSize: 10 * 1024 * 1024,
		},
		fs:     osFileSystem{},
		bgChan: make(chan struct{}, 1),
	}
	t.bufInitPhase.Store(true)
	t.bufferSize.Store(10240)
	return t
}

func getHelloConstant(uniqueID string, port int) (string, string) {
	uid := uniqueID
	if len(uid) > 2 {
		uid = uid[:len(uid)-2]
	}
	clientHello := fmt.Sprintf("::TRZSZ::CLIENT::HELLO::%s:%d", uid, port)
	serverHello := fmt.Sprintf("::TRZSZ::SERVER::HELLO::%s:%d", uid, port)
	return clientHello, serverHello
}

func (t *trzszTransfer) acceptOnTunnel(listener net.Listener, uniqueID string, port int) {
	go func() {
		defer func() { _ = listener.Close() }()
		clientHello, serverHello := getHelloConstant(uniqueID, port)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			if t.tunnelConn.Load() != nil {
				_ = conn.Close()
				return
			}
			go func(conn net.Conn) {
				buf := make([]byte, 100)
				n, err := conn.Read(buf)
				if err != nil || string(buf[:n]) != clientHello {
					_ = conn.Close()
					return
				}
				if _, err := conn.Write([]byte(serverHello)); err != nil {
					_ = conn.Close()
					return
				}
				if t.tunnelConn.CompareAndSwap(nil, &conn) {
					wrapTransferInput(t, conn, true)
					_ = listener.Close()
				}
			}(conn)
		}
	}()
}

func (t *trzszTransfer) connectToTunnel(connector func(int) net.Conn, uniqueID string, port int) {
	t.tunnelInitWG.Go(func() {
		timeout := false
		connChan := make(chan net.Conn, 1)
		go func() {
			defer close(connChan)
			conn := connector(port)
			if conn == nil {
				connChan <- nil
				return
			}
			if timeout {
				_ = conn.Close()
				connChan <- nil
				return
			}
			clientHello, serverHello := getHelloConstant(uniqueID, port)
			if _, err := conn.Write([]byte(clientHello)); err != nil || timeout {
				_ = conn.Close()
				connChan <- nil
				return
			}
			buf := make([]byte, 100)
			n, err := conn.Read(buf)
			if err != nil || string(buf[:n]) != serverHello || timeout {
				_ = conn.Close()
				connChan <- nil
				return
			}
			connChan <- conn
		}()

		select {
		case conn := <-connChan:
			if conn != nil {
				t.tunnelConn.Store(&conn)
				wrapTransferInput(t, conn, true)
				t.writer = conn
				t.tunnelConnected = true
			}
		case <-time.After(time.Second):
			timeout = true
		}
	})
}

func (t *trzszTransfer) cleanup() {
	if conn := t.tunnelConn.Load(); conn != nil {
		// In tssh UDP mode, closing the tunnel immediately may cause the final data packets to be lost.
		// Delay closing by 1 second as a best effort to deliver the final data.
		time.AfterFunc(time.Second, func() { _ = (*conn).Close() })
	}
}

func (t *trzszTransfer) background() <-chan struct{} {
	return t.bgChan
}

func (t *trzszTransfer) switchToBackground() {
	_ = os.Stdin.Close()
	go func() {
		time.Sleep(500 * time.Millisecond) // wait for client switch to background
		t.resetTerm("Switch to transfer in background.", true)
		_ = os.Stderr.Close()
	}()
}

func (t *trzszTransfer) writeTraceLog(buf []byte, typ string) {
	if t.trzszFilter == nil || t.trzszFilter.logger == nil {
		return
	}
	t.trzszFilter.logger.writeTraceLog(buf, typ)
}

func (t *trzszTransfer) addReceivedData(buf []byte, tunnel bool) {
	if !tunnel {
		// Pending terminal redraws must not enter a successfully negotiated tunnel.
		t.tunnelInitWG.Wait()
	}
	if len(t.tmuxPaneID) > 0 && !tunnel {
		t.handleTmuxOutput(buf)
		return
	}

	if t.tunnelConnected && !tunnel {
		t.writeTraceLog(buf, "ignout")
		return
	}

	t.writeTraceLog(buf, "rcvbuf")
	if !t.stopped.Load() {
		t.buffer.addBuffer(buf)
	}
	t.lastInputTime.Store(time.Now().UnixMilli())
}

func (t *trzszTransfer) stopTransferringFiles(stopAndDelete bool) {
	if !t.stopped.CompareAndSwap(false, true) {
		return
	}
	t.stopAndDelete.Store(stopAndDelete)
	t.buffer.stopBuffer()

	if !t.tunnelConnected {
		maxChunkTime := time.Duration(0)
		for _, chunkTime := range t.lastChunkTimeArr {
			if chunkTime > maxChunkTime {
				maxChunkTime = chunkTime
			}
		}
		waitTime := maxChunkTime * 2
		beginTime := t.pauseBeginTime.Load()
		if beginTime > 0 {
			waitTime -= time.Since(time.UnixMilli(beginTime))
		}
		t.cleanTimeout = max(waitTime, 500*time.Millisecond)
	}
}

func (t *trzszTransfer) pauseTransferringFiles() {
	t.pausing.Store(true)
	if t.pauseBeginTime.Load() == 0 {
		t.pauseIdx.Add(1)
		t.pauseBeginTime.CompareAndSwap(0, time.Now().UnixMilli())
	}
}

func (t *trzszTransfer) resumeTransferringFiles() {
	now := timeNowFunc()
	t.resumeBeginTime.Store(&now)
	t.pauseBeginTime.Store(0)
	t.buffer.setNewTimeout(t.getNewTimeout())
	t.pausing.Store(false)
}

func (t *trzszTransfer) checkStop() error {
	if t.stopAndDelete.Load() {
		return errStoppedAndDeleted
	}
	if t.stopped.Load() {
		return errStopped
	}
	return nil
}

func (t *trzszTransfer) setLastChunkTime(chunkTime time.Duration) {
	t.lastChunkTimeArr[t.lastChunkTimeIdx] = chunkTime
	t.lastChunkTimeIdx++
	if t.lastChunkTimeIdx >= kLastChunkTimeCount {
		t.lastChunkTimeIdx = 0
	}
}

func (t *trzszTransfer) cleanInput(timeoutDuration time.Duration) {
	t.stopped.Store(true)
	t.buffer.drainBuffer()
	t.lastInputTime.Store(time.Now().UnixMilli())
	for {
		sleepDuration := timeoutDuration - time.Since(time.UnixMilli(t.lastInputTime.Load()))
		if sleepDuration <= 0 {
			return
		}
		time.Sleep(sleepDuration)
	}
}

func (t *trzszTransfer) writeAll(buf []byte) error {
	if !t.tunnelConnected && len(t.tmuxPaneID) > 0 {
		return t.tmuxccWriteAll(buf)
	}
	t.writeTraceLog(buf, "tosvr")
	return writeAll(t.writer, buf)
}

func (t *trzszTransfer) sendLine(typ string, buf string) error {
	return t.writeAll(fmt.Appendf(nil, "#%s:%s%s", typ, buf, t.transferConfig.Newline))
}

func (t *trzszTransfer) stripTmuxStatusLine(buf []byte) []byte {
	for {
		beginIdx := bytes.Index(buf, []byte("\x1bP="))
		if beginIdx < 0 {
			return buf
		}
		bufIdx := beginIdx + 3
		midIdx := bytes.Index(buf[bufIdx:], []byte("\x1bP="))
		if midIdx < 0 {
			return buf[:beginIdx]
		}
		bufIdx += midIdx + 3
		endIdx := bytes.Index(buf[bufIdx:], []byte("\x1b\\"))
		if endIdx < 0 {
			return buf[:beginIdx]
		}
		bufIdx += endIdx + 2
		b := bytes.NewBuffer(make([]byte, 0, len(buf)-(bufIdx-beginIdx)))
		b.Write(buf[:beginIdx])
		b.Write(buf[bufIdx:])
		buf = b.Bytes()
	}
}

func (t *trzszTransfer) recvLine(expectType string, mayHasJunk bool, timeout <-chan time.Time) ([]byte, error) {
	if err := t.checkStop(); err != nil {
		return nil, err
	}

	if !t.tunnelConnected && (isWindowsEnvironment() || t.windowsProtocol) {
		line, err := t.buffer.readLineOnWindows(timeout)
		if err != nil {
			if e := t.checkStop(); e != nil {
				return nil, e
			}
			return nil, err
		}
		idx := bytes.LastIndex(line, []byte("#"+expectType+":"))
		if idx >= 0 {
			line = line[idx:]
		} else {
			idx = bytes.LastIndexByte(line, '#')
			if idx > 0 {
				line = line[idx:]
			}
		}
		return line, nil
	}

	if t.tunnelConnected {
		mayHasJunk = false
	} else if t.transferConfig.TmuxOutputJunk {
		mayHasJunk = true
	}

	line, err := t.buffer.readLine(mayHasJunk, timeout)
	if err != nil {
		if e := t.checkStop(); e != nil {
			return nil, e
		}
		return nil, err
	}

	if mayHasJunk {
		idx := bytes.LastIndex(line, []byte("#"+expectType+":"))
		if idx >= 0 {
			line = line[idx:]
		} else {
			idx = bytes.LastIndexByte(line, '#')
			if idx > 0 {
				line = line[idx:]
			}
		}
		line = t.stripTmuxStatusLine(line)
	}

	return line, nil
}

func (t *trzszTransfer) recvCheck(expectType string, mayHasJunk bool, timeout <-chan time.Time) (string, error) {
	line, err := t.recvLine(expectType, mayHasJunk, timeout)
	if err != nil {
		return "", err
	}

	idx := bytes.IndexByte(line, ':')
	if idx < 1 {
		return "", newTrzszError(encodeBytes(line), "colon", true)
	}

	typ := string(line[1:idx])
	buf := string(line[idx+1:])
	if typ != expectType {
		return "", newTrzszError(buf, typ, true)
	}

	return buf, nil
}

func (t *trzszTransfer) sendInteger(typ string, val int64) error {
	return t.sendLine(typ, strconv.FormatInt(val, 10))
}

func (t *trzszTransfer) recvInteger(typ string, mayHasJunk bool, timeout <-chan time.Time) (int64, error) {
	buf, err := t.recvCheck(typ, mayHasJunk, timeout)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(buf, 10, 64)
}

func (t *trzszTransfer) checkInteger(expect int64, timeout <-chan time.Time) error {
	result, err := t.recvInteger("SUCC", false, timeout)
	if err != nil {
		return err
	}
	if result != expect {
		return newTrzszError(fmt.Sprintf("Integer check [%d] <> [%d]", result, expect), "", true)
	}
	return nil
}

func (t *trzszTransfer) sendString(typ string, str string) error {
	return t.sendLine(typ, encodeString(str))
}

func (t *trzszTransfer) recvString(typ string, mayHasJunk bool, timeout <-chan time.Time) (string, error) {
	buf, err := t.recvCheck(typ, mayHasJunk, timeout)
	if err != nil {
		return "", err
	}
	b, err := decodeString(buf)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (t *trzszTransfer) sendBinary(typ string, buf []byte) error {
	return t.sendLine(typ, encodeBytes(buf))
}

func (t *trzszTransfer) recvBinary(typ string, mayHasJunk bool, timeout <-chan time.Time) ([]byte, error) {
	buf, err := t.recvCheck(typ, mayHasJunk, timeout)
	if err != nil {
		return nil, err
	}
	return decodeString(buf)
}

func (t *trzszTransfer) checkBinary(expect []byte, timeout <-chan time.Time) error {
	result, err := t.recvBinary("SUCC", false, timeout)
	if err != nil {
		return err
	}
	if !bytes.Equal(result, expect) {
		return newTrzszError(fmt.Sprintf("Binary check [%v] <> [%v]", result, expect), "", true)
	}
	return nil
}

func (t *trzszTransfer) sendData(data []byte) error {
	if err := t.checkStop(); err != nil {
		return err
	}
	if !t.transferConfig.Binary {
		return t.sendBinary("DATA", data)
	}
	buf := escapeData(data, t.transferConfig.EscapeTable)
	if err := t.writeAll(fmt.Appendf(nil, "#DATA:%d\n", len(buf))); err != nil {
		return err
	}
	return t.writeAll(buf)
}

func (t *trzszTransfer) getNewTimeout() <-chan time.Time {
	if t.transferConfig.Timeout > 0 {
		return time.NewTimer(time.Duration(t.transferConfig.Timeout) * time.Second).C
	}
	return nil
}

func (t *trzszTransfer) recvData() ([]byte, error) {
	timeout := t.getNewTimeout()
	if !t.transferConfig.Binary {
		return t.recvBinary("DATA", false, timeout)
	}
	size, err := t.recvInteger("DATA", false, timeout)
	if err != nil {
		return nil, err
	}
	data, err := t.buffer.readBinary(int(size), timeout)
	if err != nil {
		if e := t.checkStop(); e != nil {
			return nil, e
		}
		return nil, err
	}
	buf, remaining, err := unescapeData(data, t.transferConfig.EscapeTable, nil)
	if err != nil {
		return nil, err
	}
	if len(remaining) != 0 {
		return nil, simpleTrzszError("Unescape has bytes remaining: %v", remaining)
	}
	return buf, nil
}

func (t *trzszTransfer) sendAction(confirm bool, serverVersion *trzszVersion, remoteIsWindows bool) error {
	protocol := kProtocolVersion
	if serverVersion != nil &&
		serverVersion.compare(&trzszVersion{1, 1, 3}) <= 0 && serverVersion.compare(&trzszVersion{1, 1, 0}) >= 0 {
		protocol = 2 // compatible with older versions
	}
	action := &transferAction{
		Lang:             "go",
		Version:          kTrzszVersion,
		Confirm:          confirm,
		Newline:          "\n",
		Protocol:         protocol,
		SupportBinary:    true,
		SupportDirectory: true,
	}

	t.tunnelInitWG.Wait()
	if t.tunnelConnected {
		action.TunnelConnected = true
		action.SupportFork = true
	}

	if len(t.tmuxPaneID) > 0 {
		action.TmuxIntegration = true
	}
	if !t.tunnelConnected && len(t.tmuxPaneID) > 0 {
		action.SupportBinary = false
	}
	if !t.tunnelConnected && (isWindowsEnvironment() || remoteIsWindows) {
		action.Newline = "!\n"
		action.SupportBinary = false
	}
	actStr, err := json.Marshal(action)
	if err != nil {
		return err
	}
	if remoteIsWindows {
		t.windowsProtocol = true
		t.transferConfig.Newline = "!\n"
	}
	if err := t.sendString("ACT", string(actStr)); err != nil {
		return err
	}
	if t.tunnelConnected {
		t.transferConfig.Newline = "\n"
	}
	return nil
}

func (t *trzszTransfer) recvAction() (*transferAction, error) {
	actStr, err := t.recvString("ACT", true, nil)
	if err != nil {
		return nil, err
	}
	action := &transferAction{
		Newline:       "\n",
		SupportBinary: true,
	}
	if err := json.Unmarshal([]byte(actStr), action); err != nil {
		return nil, err
	}
	if action.TunnelConnected {
		t.tunnelConnected = true
		if conn := t.tunnelConn.Load(); conn != nil {
			t.writer = *conn
		} else {
			return nil, simpleTrzszError("The tunnel connection is nil")
		}
	}
	t.transferConfig.Newline = action.Newline
	return action, nil
}

func (t *trzszTransfer) sendConfig(args *baseArgs, action *transferAction, escapeChars [][]unicode,
	tmuxMode tmuxModeType, tmuxPaneWidth int32, clientFiles []string) error {
	cfgMap := map[string]any{
		"lang": "go",
	}
	if args.Quiet {
		cfgMap["quiet"] = true
	}
	if action.TunnelConnected {
		cfgMap["binary"] = true
		if args.Fork {
			t.switchToBackground()
			cfgMap["fork"] = true
			cfgMap["quiet"] = true
		}
	} else if args.Binary {
		cfgMap["binary"] = true
		cfgMap["escape_chars"] = escapeChars
	}
	if args.Directory {
		cfgMap["directory"] = true
	}
	cfgMap["bufsize"] = args.Bufsize.Size
	cfgMap["timeout"] = args.Timeout
	if args.Overwrite {
		cfgMap["overwrite"] = true
	}
	if tmuxMode == tmuxNormalMode {
		cfgMap["tmux_output_junk"] = true
	}
	if tmuxPaneWidth > 0 {
		cfgMap["tmux_pane_width"] = tmuxPaneWidth
	} else if action.TmuxIntegration {
		if width, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && width > 0 {
			cfgMap["tmux_pane_width"] = width
		}
	}
	if action.Protocol > 0 {
		cfgMap["protocol"] = min(action.Protocol, kProtocolVersion)
	}
	if args.Compress != kCompressAuto {
		cfgMap["compress"] = args.Compress
	}
	if len(clientFiles) > 0 {
		cfgMap["client_files"] = clientFiles
	}
	cfgStr, err := json.Marshal(cfgMap)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(cfgStr), &t.transferConfig); err != nil {
		return err
	}
	return t.sendString("CFG", string(cfgStr))
}

func (t *trzszTransfer) recvConfig() (*transferConfig, error) {
	cfgStr, err := t.recvString("CFG", true, t.getNewTimeout())
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(cfgStr), &t.transferConfig); err != nil {
		return nil, err
	}
	if t.transferConfig.Fork {
		t.bgChan <- struct{}{}
	}
	return &t.transferConfig, nil
}

func (t *trzszTransfer) clientExit(msg string) error {
	err := t.sendString("EXIT", msg)
	return err
}

func (t *trzszTransfer) recvExit() (string, error) {
	return t.recvString("EXIT", false, t.getNewTimeout())
}

func (t *trzszTransfer) serverExit(msg string) {
	t.cleanInput(500 * time.Millisecond)
	t.resetTerm(msg, false)
}

func (t *trzszTransfer) resetTerm(msg string, ignorable bool) {
	if !t.termReseted.CompareAndSwap(false, true) {
		if !ignorable {
			_, _ = fmt.Fprintf(os.Stdout, "\x1b[s\x1b[H\x1b[42;30m%s\x1b[K\x1b[0m\x1b[u",
				strings.ReplaceAll(strings.ReplaceAll(msg, "\r\n", "\n"), "\n", "\x1b[K\r\n"))
		}
		return
	}
	if t.stdinState != nil {
		_ = term.Restore(int(os.Stdin.Fd()), t.stdinState)
	}
	if isRunningOnWindows() {
		msg = strings.ReplaceAll(msg, "\n", "\r\n")
		_, _ = os.Stdout.WriteString("\x1b[H\x1b[2J\x1b[?1049l")
	} else {
		_, _ = os.Stdout.WriteString("\x1b[u\x1b[0J")
	}
	_, _ = os.Stdout.WriteString(msg)
	_, _ = os.Stdout.WriteString("\r\n")
	showCursor(os.Stdout)
	if t.transferConfig.TmuxOutputJunk {
		runner := defaultCommandRunner
		if t.trzszFilter != nil {
			runner = t.trzszFilter.commandRunner()
		}
		tmuxRefreshClient(runner)
	}
}

func (t *trzszTransfer) deleteCreatedFiles() []string {
	var deletedFiles []string
	fs := t.fileSystem()
	for _, path := range t.createdFiles {
		if _, err := fs.Stat(path); os.IsNotExist(err) {
			continue
		}
		if err := fs.RemoveAll(path); err == nil {
			deletedFiles = append(deletedFiles, path)
		}
	}
	return deletedFiles
}

func (t *trzszTransfer) clientError(err error) {
	t.cleanInput(t.cleanTimeout)
	t.tunnelInitWG.Wait()

	trace := true
	if e, ok := err.(*trzszError); ok {
		trace = e.isTraceBack()
		if e.isRemoteExit() || e.isRemoteFail() {
			return
		}
	}

	if t.stopAndDelete.Load() {
		deletedFiles := t.deleteCreatedFiles()
		if len(deletedFiles) > 0 {
			_ = t.sendString("fail", joinFileNames(err.Error()+":", deletedFiles))
			return
		}
	}

	typ := "fail"
	if trace {
		typ = "FAIL"
	}
	_ = t.sendString(typ, err.Error())
}

func (t *trzszTransfer) serverError(err error) {
	t.cleanInput(t.cleanTimeout)

	trace := true
	if e, ok := err.(*trzszError); ok {
		if e.isStopAndDelete() {
			deletedFiles := t.deleteCreatedFiles()
			if len(deletedFiles) > 0 {
				t.serverExit(joinFileNames(err.Error()+":", deletedFiles))
				return
			}
		}
		trace = e.isTraceBack()
		if e.isRemoteExit() || e.isRemoteFail() {
			t.serverExit(e.Error())
			return
		}
	}

	typ := "fail"
	if trace {
		typ = "FAIL"
	}
	_ = t.sendString(typ, err.Error())

	t.serverExit(err.Error())
}

func (t *trzszTransfer) sendFileNum(num int64, progress progressCallback) error {
	if err := t.sendInteger("NUM", num); err != nil {
		return err
	}
	if err := t.checkInteger(num, t.getNewTimeout()); err != nil {
		return err
	}
	if progress != nil {
		progress.onNum(num)
	}
	return nil
}

func (t *trzszTransfer) sendFileName(srcFile *sourceFile, progress progressCallback) (fileReader, string, error) {
	var fileName string
	if t.transferConfig.Directory {
		jsonName, err := srcFile.marshalSourceFile()
		if err != nil {
			return nil, "", err
		}
		fileName = jsonName
	} else {
		fileName = srcFile.getFileName()
	}
	if err := t.sendString("NAME", fileName); err != nil {
		return nil, "", err
	}

	remoteName, err := t.recvString("SUCC", false, t.getNewTimeout())
	if err != nil {
		return nil, "", err
	}

	if progress != nil {
		progress.onName(srcFile.getFileName())
	}

	if srcFile.IsDir {
		return nil, remoteName, nil
	}

	if srcFile.stream != nil {
		return newStreamFileReader(srcFile), remoteName, nil
	}

	file, err := t.fileSystem().Open(srcFile.AbsPath)
	if err != nil {
		return nil, "", err
	}

	return &simpleFileReader{file, srcFile.Size}, remoteName, nil
}

func (t *trzszTransfer) sendFileSize(size int64, progress progressCallback) error {
	if err := t.sendInteger("SIZE", size); err != nil {
		return err
	}
	if err := t.checkInteger(size, t.getNewTimeout()); err != nil {
		return err
	}
	if progress != nil {
		progress.onSize(size)
	}
	return nil
}

func (t *trzszTransfer) sendFileData(file fileReader, progress progressCallback) ([]byte, error) {
	step := int64(0)
	if progress != nil {
		progress.onStep(step)
	}
	bufSize := int64(1024)
	buffer := make([]byte, bufSize)
	hasher := md5.New()
	size := file.getSize()
	for step < size {
		beginTime := time.Now()
		m := size - step
		if m < bufSize {
			buffer = buffer[:m]
		}
		n, err := file.Read(buffer)
		length := int64(n)
		if err == io.EOF {
			if length+step != size {
				return nil, simpleTrzszError("EOF but length [%d] + step [%d] <> size [%d]", length, step, size)
			}
		} else if err != nil {
			return nil, err
		}
		data := buffer[:n]
		if err := t.sendData(data); err != nil {
			return nil, err
		}
		if _, err := hasher.Write(data); err != nil {
			return nil, err
		}
		if err := t.checkInteger(length, t.getNewTimeout()); err != nil {
			return nil, err
		}
		step += length
		if progress != nil {
			progress.onStep(step)
		}
		chunkTime := time.Since(beginTime)
		if length == bufSize && chunkTime < 500*time.Millisecond && bufSize < t.transferConfig.MaxBufSize {
			bufSize = min(bufSize*2, t.transferConfig.MaxBufSize)
			buffer = make([]byte, bufSize)
		} else if chunkTime >= 2*time.Second && bufSize > 1024 {
			bufSize = 1024
			buffer = make([]byte, bufSize)
		}
		t.setLastChunkTime(chunkTime)
	}
	return hasher.Sum(nil), nil
}

func (t *trzszTransfer) sendFileMD5(digest []byte, progress progressCallback) error {
	if err := t.sendBinary("MD5", digest); err != nil {
		return err
	}
	if err := t.checkBinary(digest, t.getNewTimeout()); err != nil {
		return err
	}
	if progress != nil {
		progress.onDone()
	}
	return nil
}

func (t *trzszTransfer) sendFiles(sourceFiles []*sourceFile, progress progressCallback) ([]string, error) {
	sourceFiles = t.archiveSourceFiles(sourceFiles)
	if err := t.sendFileNum(int64(len(sourceFiles)), progress); err != nil {
		return nil, err
	}

	var remoteNames []string
	for _, srcFile := range sourceFiles {
		var err error
		var file fileReader
		var remoteName string
		if t.transferConfig.Protocol >= kProtocolVersion3 {
			file, remoteName, err = t.sendFileNameV3(srcFile, progress)
		} else {
			file, remoteName, err = t.sendFileName(srcFile, progress)
		}
		if err != nil {
			return nil, err
		}

		if !slices.Contains(remoteNames, remoteName) {
			remoteNames = append(remoteNames, remoteName)
		}

		if file == nil {
			continue
		}

		defer func() { _ = file.Close() }()

		if err := t.sendFileSize(file.getSize(), progress); err != nil {
			return nil, err
		}

		var digest []byte
		if t.transferConfig.Protocol >= kProtocolVersion2 {
			digest, err = t.sendFileDataV2(file, progress)
		} else {
			digest, err = t.sendFileData(file, progress)
		}
		if err != nil {
			return nil, err
		}

		if err := t.sendFileMD5(digest, progress); err != nil {
			return nil, err
		}
	}

	return remoteNames, nil
}

func (t *trzszTransfer) recvFileNum(progress progressCallback) (int64, error) {
	num, err := t.recvInteger("NUM", false, t.getNewTimeout())
	if err != nil {
		return 0, err
	}
	if err := t.sendInteger("SUCC", num); err != nil {
		return 0, err
	}
	if progress != nil {
		progress.onNum(num)
	}
	return num, nil
}

func (t *trzszTransfer) addCreatedFiles(path string) {
	t.createdFiles = append(t.createdFiles, path)
}

func (t *trzszTransfer) doCreateFile(path string, localName string, truncate bool, perm *uint32) (fileWriter, error) {
	localPath := filepath.Join(t.rootPath, localName)
	if !isPathWithinDir(localPath, t.rootPath, false) || !isPathWithinDir(path, localPath, true) {
		return nil, simpleTrzszError("Invalid destination path: %s", path)
	}

	fsys := t.fileSystem()
	info, err := fsys.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, simpleTrzszError("Lstat path [%s] failed: %v", path, err)
	}
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			if err := fsys.Remove(path); err != nil {
				return nil, simpleTrzszError("Remove symlink [%s] failed: %v", path, err)
			}
		} else {
			if !info.Mode().IsRegular() {
				return nil, simpleTrzszError("Not a regular file: %s", path)
			}
			if truncate && perm != nil {
				fileMode := fs.FileMode(*perm&0777) | 0600
				if !sameFileMode(info, fileMode) {
					if err := fsys.Chmod(path, fileMode); err != nil {
						return nil, simpleTrzszError("Chmod path [%s] failed: %v", path, err)
					}
				}
			}
		}
	}

	flag := os.O_RDWR | os.O_CREATE
	if truncate {
		flag |= os.O_TRUNC
	}
	fileMode := fs.FileMode(0644)
	if perm != nil {
		fileMode = fs.FileMode(*perm&0777) | 0600
	}

	file, err := fsys.OpenFile(path, flag, fileMode)
	if err != nil {
		if e, ok := err.(*fs.PathError); ok {
			if errno, ok := e.Unwrap().(syscall.Errno); ok {
				if (!isRunningOnWindows() && errno == 13) || (isRunningOnWindows() && errno == 5) {
					return nil, simpleTrzszError("No permission to write: %s", path)
				} else if (!isRunningOnWindows() && errno == 21) || (isRunningOnWindows() && errno == 0x2000002a) {
					return nil, simpleTrzszError("Is a directory: %s", path)
				}
			}
		}
		return nil, simpleTrzszError("Create file [%s] failed: %v", path, err)
	}

	t.addCreatedFiles(path)
	return &simpleFileWriter{file}, nil
}

func (t *trzszTransfer) doCreateDirectory(path string, localName string, perm *uint32) error {
	localPath := filepath.Join(t.rootPath, localName)
	if !isPathWithinDir(localPath, t.rootPath, false) || !isPathWithinDir(path, localPath, true) {
		return simpleTrzszError("Invalid destination path: %s", path)
	}

	fsys := t.fileSystem()
	info, err := fsys.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return simpleTrzszError("Lstat path [%s] failed: %v", path, err)
	}
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			if err := fsys.Remove(path); err != nil {
				return simpleTrzszError("Remove symlink [%s] failed: %v", path, err)
			}
		} else {
			if !info.IsDir() {
				return simpleTrzszError("Not a directory: %s", path)
			}
			if perm != nil {
				fileMode := fs.FileMode(*perm&0777) | 0700
				if !sameFileMode(info, fileMode) {
					if err := fsys.Chmod(path, fileMode); err != nil {
						return simpleTrzszError("Chmod path [%s] failed: %v", path, err)
					}
				}
			}
			return nil
		}
	}

	fileMode := fs.FileMode(0755)
	if perm != nil {
		fileMode = fs.FileMode(*perm&0777) | 0700
	}
	if err := fsys.Mkdir(path, fileMode); err != nil {
		return err
	}

	t.addCreatedFiles(path)
	return nil
}

func (t *trzszTransfer) createFile(fileName string, truncate bool, perm *uint32) (fileWriter, string, error) {
	if err := validatePathComponent(fileName); err != nil {
		return nil, "", err
	}

	var localName string
	if t.transferConfig.Overwrite {
		localName = fileName
	} else {
		var err error
		localName, err = getNewName(t.fileSystem(), t.rootPath, fileName)
		if err != nil {
			return nil, "", err
		}
	}

	file, err := t.doCreateFile(filepath.Join(t.rootPath, localName), localName, truncate, perm)
	if err != nil {
		return nil, "", err
	}
	return file, localName, nil
}

func (t *trzszTransfer) createDirOrFile(srcFile *sourceFile, truncate bool) (fileWriter, string, error) {
	if srcFile == nil || len(srcFile.RelPath) == 0 || srcFile.PathID < 0 {
		return nil, "", simpleTrzszError("Invalid file metadata")
	}
	for _, component := range srcFile.RelPath {
		if err := validatePathComponent(component); err != nil {
			return nil, "", err
		}
	}

	if t.downloadSink != nil {
		return t.createSinkDirOrFile(srcFile)
	}

	var localName string
	if t.transferConfig.Overwrite {
		localName = srcFile.RelPath[0]
	} else {
		if v, ok := t.fileNameMap[srcFile.PathID]; ok {
			localName = v
		} else {
			var err error
			localName, err = getNewName(t.fileSystem(), t.rootPath, srcFile.RelPath[0])
			if err != nil {
				return nil, "", err
			}
			t.fileNameMap[srcFile.PathID] = localName
		}
	}

	var fullPath string
	if len(srcFile.RelPath) > 1 {
		path := filepath.Join(t.rootPath, localName)
		if err := t.doCreateDirectory(path, localName, nil); err != nil {
			return nil, "", err
		}
		for _, component := range srcFile.RelPath[1 : len(srcFile.RelPath)-1] {
			path = filepath.Join(path, component)
			if err := t.doCreateDirectory(path, localName, nil); err != nil {
				return nil, "", err
			}
		}
		fullPath = filepath.Join(path, srcFile.getFileName())
	} else {
		fullPath = filepath.Join(t.rootPath, localName)
	}

	if srcFile.Archive {
		file, err := t.newArchiveWriter(localName, srcFile, fullPath)
		if err != nil {
			return nil, "", err
		}
		return file, localName, nil
	}

	if srcFile.IsDir {
		if err := t.doCreateDirectory(fullPath, localName, srcFile.Perm); err != nil {
			return nil, "", err
		}
		return nil, localName, nil
	}

	file, err := t.doCreateFile(fullPath, localName, truncate, srcFile.Perm)
	if err != nil {
		return nil, "", err
	}
	return file, localName, nil
}

// sinkEntryName reserves a unique root for each top-level file or directory
// in a non-overwriting batch. Directory and archive members share their
// root's PathID; older file-only protocols do not transmit a PathID.
func (t *trzszTransfer) sinkEntryName(src *sourceFile) (string, error) {
	if t.transferConfig.Overwrite {
		return strings.Join(src.RelPath, "/"), nil
	}
	if t.sinkNames == nil {
		t.sinkNames = make(map[string]bool)
	}
	root, known := t.fileNameMap[src.PathID]
	inTree := src.IsDir || len(src.RelPath) > 1
	if !inTree || !known {
		base := src.RelPath[0]
		root = base
		for i := 0; t.sinkNames[root]; i++ {
			root = fmt.Sprintf("%s.%d", base, i)
		}
		t.sinkNames[root] = true
		if inTree {
			t.fileNameMap[src.PathID] = root
		}
	}
	if len(src.RelPath) == 1 {
		return root, nil
	}
	name := root + "/" + strings.Join(src.RelPath[1:], "/")
	if t.sinkNames[name] && !src.IsDir {
		return "", simpleTrzszError("Duplicate sink file: %s", name)
	}
	t.sinkNames[name] = true
	return name, nil
}

// createSinkDirOrFile routes a file or the individual members of an archive
// to the sink under their reserved names.
func (t *trzszTransfer) createSinkDirOrFile(srcFile *sourceFile) (fileWriter, string, error) {
	name, err := t.sinkEntryName(srcFile)
	if err != nil {
		return nil, "", err
	}

	if srcFile.Archive {
		return &archiveFileWriter{transfer: t}, name, nil
	}

	if srcFile.IsDir {
		return nil, name, nil
	}

	writer, err := t.downloadSink.CreateFile(name, srcFile.Size)
	if err != nil {
		return nil, "", simpleTrzszError("Create sink file [%s] failed: %v", name, err)
	}
	t.sinkFiles = append(t.sinkFiles, name)
	return &sinkFileWriter{writer: writer}, name, nil
}

func (t *trzszTransfer) recvFileName(progress progressCallback) (fileWriter, string, error) {
	fileName, err := t.recvString("NAME", false, t.getNewTimeout())
	if err != nil {
		return nil, "", err
	}

	var file fileWriter
	var localName string
	if t.downloadSink != nil {
		if t.transferConfig.Directory {
			var srcFile *sourceFile
			srcFile, err = unmarshalSourceFile(fileName)
			if err != nil {
				return nil, "", err
			}
			fileName = srcFile.getFileName()
			file, localName, err = t.createDirOrFile(srcFile, true)
		} else {
			file, localName, err = t.createDirOrFile(&sourceFile{
				RelPath: []string{fileName},
			}, true)
		}
	} else if t.transferConfig.Directory {
		var srcFile *sourceFile
		srcFile, err = unmarshalSourceFile(fileName)
		if err != nil {
			return nil, "", err
		}
		fileName = srcFile.getFileName()
		file, localName, err = t.createDirOrFile(srcFile, true)
	} else {
		file, localName, err = t.createFile(fileName, true, nil)
	}
	if err != nil {
		return nil, "", err
	}

	if err := t.sendString("SUCC", localName); err != nil {
		return nil, "", t.finishFile(file, err)
	}
	if progress != nil {
		progress.onName(fileName)
	}

	return file, localName, nil
}

func (t *trzszTransfer) recvFileSize(progress progressCallback) (int64, error) {
	size, err := t.recvInteger("SIZE", false, t.getNewTimeout())
	if err != nil {
		return 0, err
	}
	if err := t.sendInteger("SUCC", size); err != nil {
		return 0, err
	}
	if progress != nil {
		progress.onSize(size)
	}
	return size, nil
}

func (t *trzszTransfer) recvFileData(file fileWriter, size int64, progress progressCallback) ([]byte, error) {
	step := int64(0)
	if progress != nil {
		progress.onStep(step)
	}
	hasher := md5.New()
	for step < size {
		beginTime := time.Now()
		data, err := t.recvData()
		if err != nil {
			return nil, err
		}
		if err := writeAll(file, data); err != nil {
			return nil, err
		}
		length := int64(len(data))
		step += length
		if progress != nil {
			progress.onStep(step)
		}
		if err := t.sendInteger("SUCC", length); err != nil {
			return nil, err
		}
		if _, err := hasher.Write(data); err != nil {
			return nil, err
		}
		t.setLastChunkTime(time.Since(beginTime))
	}
	return hasher.Sum(nil), nil
}

// finishFile releases the writer exactly once, even when name negotiation or
// checksum verification fails. Stop-and-keep finalizes the partial output.
func (t *trzszTransfer) finishFile(file fileWriter, err error) error {
	if file == nil {
		return err
	}
	finish := file.Close
	_, archive := file.(*archiveFileWriter)
	// A sink archive has one checksum for all members. None can be
	// finalized after an interrupted receive, even for stop-and-keep.
	if err != nil && (!t.keepPartialFile(err) || (archive && t.downloadSink != nil)) {
		if writer, ok := file.(interface{ Abort() error }); ok {
			finish = writer.Abort
		}
	} else if err != nil {
		if writer, ok := file.(interface{ ClosePartial() error }); ok {
			finish = writer.ClosePartial
		}
	}
	if finishErr := finish(); finishErr != nil {
		return errors.Join(err, fmt.Errorf("finish received file: %w", finishErr))
	}
	return err
}

func (t *trzszTransfer) keepPartialFile(err error) bool {
	var remote *trzszError
	return (t.stopped.Load() && !t.stopAndDelete.Load()) ||
		(errors.As(err, &remote) && remote.message == errStopped.message)
}

// recvVerifiedFile owns the writer. The caller acknowledges the checksum
// only after all bytes have been verified and Close has succeeded.
func (t *trzszTransfer) recvVerifiedFile(file fileWriter, progress progressCallback) (digest []byte, err error) {
	defer func() { err = t.finishFile(file, err) }()
	size, err := t.recvFileSize(progress)
	if err != nil {
		return nil, err
	}
	if t.transferConfig.Protocol >= kProtocolVersion2 {
		digest, err = t.recvFileDataV2(file, size, progress)
	} else {
		digest, err = t.recvFileData(file, size, progress)
	}
	if err != nil {
		return nil, err
	}
	expected, err := t.recvBinary("MD5", false, t.getNewTimeout())
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(digest, expected) {
		return nil, simpleTrzszError("Check MD5 failed")
	}
	return digest, nil
}

func (t *trzszTransfer) removeSinkFiles(names []string) error {
	if len(names) == 0 {
		return nil
	}
	sink, ok := t.downloadSink.(DownloadSinkDeleter)
	if !ok {
		return simpleTrzszError("download sink does not support deletion; files retained")
	}
	var failures []error
	seen := make(map[string]bool)
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		if err := sink.RemoveFile(name); err != nil {
			failures = append(failures, fmt.Errorf("remove sink file %q: %w", name, err))
		}
	}
	return errors.Join(failures...)
}

// finishSinkDownload also handles archive members created while decoding the
// current file. Earlier verified outputs survive ordinary transfer errors.
func (t *trzszTransfer) finishSinkDownload(err error, fileStart int) error {
	names := t.sinkFiles
	t.sinkFiles = nil
	var remote *trzszError
	errors.As(err, &remote)
	if t.stopAndDelete.Load() || remote.isStopAndDelete() {
		if cleanupErr := t.removeSinkFiles(names); cleanupErr != nil {
			return simpleTrzszError("Transfer stopped: %v", cleanupErr)
		}
		if err == nil {
			return errStoppedAndDeleted
		}
		return err
	}
	if err == nil || t.keepPartialFile(err) {
		return err
	}
	if _, ok := t.downloadSink.(DownloadSinkDeleter); ok {
		if cleanupErr := t.removeSinkFiles(names[fileStart:]); cleanupErr != nil {
			return errors.Join(err, cleanupErr)
		}
	}
	return err
}

func (t *trzszTransfer) recvFiles(path string, progress progressCallback) (localNames []string, err error) {
	fileStart := 0
	if t.downloadSink != nil {
		t.rootPath = ""
		defer func() { err = t.finishSinkDownload(err, fileStart) }()
	} else {
		root, err := filepath.Abs(path)
		if err != nil {
			return nil, simpleTrzszError("Invalid destination directory [%s]: %v", path, err)
		}
		t.rootPath = root
	}

	num, err := t.recvFileNum(progress)
	if err != nil {
		return nil, err
	}

	for range num {
		fileStart = len(t.sinkFiles)
		var err error
		var file fileWriter
		var localName string
		if t.transferConfig.Protocol >= kProtocolVersion3 {
			file, localName, err = t.recvFileNameV3(progress)
		} else {
			file, localName, err = t.recvFileName(progress)
		}
		if err != nil {
			return nil, err
		}

		if !slices.Contains(localNames, localName) {
			localNames = append(localNames, localName)
		}

		if file == nil {
			continue
		}

		digest, err := t.recvVerifiedFile(file, progress)
		if err != nil {
			return nil, err
		}
		fileStart = len(t.sinkFiles)
		if err := t.sendBinary("SUCC", digest); err != nil {
			return nil, err
		}
		if progress != nil {
			progress.onDone()
		}
	}

	return localNames, nil
}
