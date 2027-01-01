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
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// discardWriteCloser lets filter API tests run the asynchronous upload
// trigger without a real server pipe.
type discardWriteCloser struct{}

func (discardWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (discardWriteCloser) Close() error                { return nil }

type recordingSinkFile struct {
	name       string
	size       int64
	data       bytes.Buffer
	closeCount int
	closeErr   error
}

type recordingSink struct {
	mu       sync.Mutex
	files    []*recordingSinkFile
	closeErr error
}

func newRecordingSink() *recordingSink {
	return &recordingSink{}
}

func (s *recordingSink) CreateFile(name string, size int64) (io.WriteCloser, error) {
	f := &recordingSinkFile{name: name, size: size, closeErr: s.closeErr}
	s.mu.Lock()
	s.files = append(s.files, f)
	s.mu.Unlock()
	return f, nil
}

func (s *recordingSink) snapshot() []*recordingSinkFile {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*recordingSinkFile, len(s.files))
	copy(out, s.files)
	return out
}

func (f *recordingSinkFile) Write(p []byte) (int, error) {
	return f.data.Write(p)
}

func (f *recordingSinkFile) Close() error {
	f.closeCount++
	return f.closeErr
}

func newStreamTestTransfer(writer io.Writer, protocol int) *trzszTransfer {
	t := newTransfer(writer, nil)
	t.transferConfig.Protocol = protocol
	t.transferConfig.Newline = "\n"
	t.transferConfig.Timeout = 5
	t.transferConfig.MaxBufSize = 10 * 1024 * 1024
	t.transferConfig.Overwrite = true
	t.tunnelConnected = true
	return t
}

// streamPair connects two transfers through each other's in-memory buffers,
// the same in-process harness used by the prefix-hash tests.
type streamPair struct {
	sender   *trzszTransfer
	receiver *trzszTransfer
}

func newStreamPair(t *testing.T, protocol int) *streamPair {
	t.Helper()
	sender := newStreamTestTransfer(nil, protocol)
	receiver := newStreamTestTransfer(nil, protocol)
	sender.writer = appendHashTestBufferWriter{buffer: receiver.buffer}
	receiver.writer = appendHashTestBufferWriter{buffer: sender.buffer}
	return &streamPair{sender: sender, receiver: receiver}
}

func streamEncodedLine(prefix string, value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return []byte("#" + prefix + ":" + encodeString(string(data)) + "\n")
}

func streamSrcFile(name string, data []byte) *sourceFile {
	return &sourceFile{
		PathID:  0,
		RelPath: []string{name},
		Size:    int64(len(data)),
		stream:  bytes.NewReader(data),
	}
}

func TestUploadReadersValidation(t *testing.T) {
	filter := &TrzszFilter{serverIn: discardWriteCloser{}}

	err := filter.UploadReaders(nil)
	require.Error(t, err)

	err = filter.UploadReader("", bytes.NewReader(nil), 0)
	require.Error(t, err)
	err = filter.UploadReader("../evil", bytes.NewReader(nil), 0)
	require.Error(t, err)
	err = filter.UploadReader("dir/a.txt", bytes.NewReader(nil), 0)
	require.Error(t, err)
	err = filter.UploadReader("missing-reader", nil, 0)
	require.Error(t, err)
	err = filter.UploadReader("bad-size", bytes.NewReader(nil), -1)
	require.Error(t, err)

	err = filter.UploadReaders([]UploadFile{
		{Name: "a.txt", Reader: bytes.NewReader([]byte("1")), Size: 1},
		{Name: "a.txt", Reader: bytes.NewReader([]byte("2")), Size: 1},
	})
	require.Error(t, err)

	// A transfer already in progress rejects new queues.
	filter.transfer.Store(&trzszTransfer{})
	err = filter.UploadReader("a.txt", bytes.NewReader([]byte("x")), 1)
	require.Error(t, err)
	filter.transfer.Store(nil)

	// A queued path upload occupies the same slot as a reader upload.
	filter.pendingUpload.Store(&uploadRequest{files: []string{"x"}})
	err = filter.UploadReader("a.txt", bytes.NewReader([]byte("x")), 1)
	require.Error(t, err)
	filter.pendingUpload.Store(nil)
}

func TestUploadReadersQueuesSources(t *testing.T) {
	filter := &TrzszFilter{serverIn: discardWriteCloser{}}
	content := []byte("hello")

	require.NoError(t, filter.UploadReaders([]UploadFile{
		{Name: "a.txt", Reader: bytes.NewReader(content), Size: int64(len(content))},
		{Name: "adir", IsDir: true},
	}))

	pending := filter.pendingUpload.Load()
	require.NotNil(t, pending)
	sources := pending.sources
	require.Len(t, sources, 2)
	assert.Equal(t, []string{"a.txt"}, sources[0].RelPath)
	assert.Equal(t, int64(5), sources[0].Size)
	assert.False(t, sources[0].IsDir)
	require.NotNil(t, sources[0].stream)
	assert.Equal(t, []string{"adir"}, sources[1].RelPath)
	assert.True(t, sources[1].IsDir)

}

func TestSetDownloadSink(t *testing.T) {
	filter := &TrzszFilter{}
	assert.Nil(t, filter.getDownloadSink())

	sink := newRecordingSink()
	filter.SetDownloadSink(sink)
	assert.Same(t, sink, filter.getDownloadSink())

	filter.SetDownloadSink(nil)
	assert.Nil(t, filter.getDownloadSink())
}

func TestStreamFileReader(t *testing.T) {
	data := []byte("0123456789")
	src := streamSrcFile("a.txt", data)
	reader := newStreamFileReader(src)

	assert.Equal(t, int64(10), reader.getSize())
	assert.Nil(t, reader.getFile())

	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, data, got)
	require.NoError(t, reader.Close())

	// Seek is delegated to an underlying io.Seeker (*bytes.Reader).
	off, err := reader.Seek(2, io.SeekStart)
	require.NoError(t, err)
	assert.Equal(t, int64(2), off)

	// A forward-only reader (*bytes.Buffer) is not seekable.
	nonSeekable := &sourceFile{
		RelPath: []string{"b.txt"}, Size: int64(len(data[:5])),
		stream: bytes.NewBuffer(data[:5]),
	}
	plain := newStreamFileReader(nonSeekable)
	_, err = plain.Seek(0, io.SeekStart)
	require.Error(t, err)
}

func TestSendFileNameV3Stream(t *testing.T) {
	data := bytes.Repeat([]byte("abc"), 100)

	t.Run("new remote target skips prefix hash", func(t *testing.T) {
		var out bytes.Buffer
		transfer := newStreamTestTransfer(&out, kProtocolVersion)
		transfer.buffer.addBuffer(streamEncodedLine("SUCC", &targetFile{Name: "a.txt", Size: 0}))

		src := streamSrcFile("a.txt", data)
		reader, name, err := transfer.sendFileNameV3(src, nil)
		require.NoError(t, err)
		assert.Equal(t, "a.txt", name)
		assert.Equal(t, int64(len(data)), reader.getSize())

		got, err := io.ReadAll(reader)
		require.NoError(t, err)
		assert.Equal(t, data, got)
		require.NoError(t, reader.Close())

		// Only the NAME line was written; no HASH exchange is attempted.
		assert.Contains(t, out.String(), "#NAME:")
		assert.NotContains(t, out.String(), "#HASH:")
	})

	t.Run("seekable reader resumes partial target", func(t *testing.T) {
		var out bytes.Buffer
		transfer := newStreamTestTransfer(&out, kProtocolVersion)
		transfer.buffer.addBuffer(streamEncodedLine("SUCC",
			&targetFile{Name: "a.txt", Size: 100}))
		transfer.buffer.addBuffer(streamEncodedLine("SUCC",
			&prefixHashAck{Step: 100, Match: true}))

		src := &sourceFile{
			PathID: 0, RelPath: []string{"a.txt"},
			Size: int64(len(data)), stream: bytes.NewReader(data),
		}
		reader, _, err := transfer.sendFileNameV3(src, nil)
		require.NoError(t, err)
		assert.Equal(t, int64(len(data)-100), reader.getSize())

		got, err := io.ReadAll(reader)
		require.NoError(t, err)
		assert.Equal(t, data[100:], got)
		require.NoError(t, reader.Close())
	})

	t.Run("non-seekable reader cannot resume", func(t *testing.T) {
		var out bytes.Buffer
		transfer := newStreamTestTransfer(&out, kProtocolVersion)
		transfer.buffer.addBuffer(streamEncodedLine("SUCC",
			&targetFile{Name: "a.txt", Size: 100}))

		src := &sourceFile{
			PathID: 0, RelPath: []string{"a.txt"},
			Size: int64(len(data)), stream: bytes.NewBuffer(data),
		}
		_, _, err := transfer.sendFileNameV3(src, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not seekable")
	})
}

func TestSendFileNameLegacyStream(t *testing.T) {
	var out bytes.Buffer
	transfer := newStreamTestTransfer(&out, kProtocolVersion2-1)
	// The legacy protocol sends the raw remote name in SUCC, not JSON.
	transfer.buffer.addBuffer([]byte("#SUCC:" + encodeString("a.txt") + "\n"))

	data := []byte("legacy stream")
	src := streamSrcFile("a.txt", data)
	reader, name, err := transfer.sendFileName(src, nil)
	require.NoError(t, err)
	assert.Equal(t, "a.txt", name)

	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, data, got)
	require.NoError(t, reader.Close())
}

func TestRecvFileNameV3Sink(t *testing.T) {
	t.Run("file routed to sink with advertised size", func(t *testing.T) {
		var out bytes.Buffer
		transfer := newStreamTestTransfer(&out, kProtocolVersion)
		sink := newRecordingSink()
		transfer.downloadSink = sink

		src := &sourceFile{PathID: 0, RelPath: []string{"dir", "a.txt"}, Size: 3}
		line, err := src.marshalSourceFile()
		require.NoError(t, err)
		transfer.buffer.addBuffer([]byte("#NAME:" + encodeString(line) + "\n"))

		writer, name, err := transfer.recvFileNameV3(nil)
		require.NoError(t, err)
		assert.Equal(t, "dir/a.txt", name)
		require.NotNil(t, writer)
		assert.Nil(t, writer.getFile())

		_, err = writer.Write([]byte("abc"))
		require.NoError(t, err)
		require.NoError(t, writer.Close())

		files := sink.snapshot()
		require.Len(t, files, 1)
		assert.Equal(t, "dir/a.txt", files[0].name)
		assert.Equal(t, int64(3), files[0].size)
		assert.Equal(t, "abc", files[0].data.String())
		assert.Equal(t, 1, files[0].closeCount)

		// The SUCC target reports zero size because the sink has no file.
		assert.Contains(t, out.String(), "#SUCC:")
	})

	t.Run("directory entry creates nothing", func(t *testing.T) {
		var out bytes.Buffer
		transfer := newStreamTestTransfer(&out, kProtocolVersion)
		sink := newRecordingSink()
		transfer.downloadSink = sink

		src := &sourceFile{PathID: 0, RelPath: []string{"adir"}, IsDir: true}
		line, err := src.marshalSourceFile()
		require.NoError(t, err)
		transfer.buffer.addBuffer([]byte("#NAME:" + encodeString(line) + "\n"))

		writer, name, err := transfer.recvFileNameV3(nil)
		require.NoError(t, err)
		assert.Nil(t, writer)
		assert.Equal(t, "adir", name)
		assert.Empty(t, sink.snapshot())
	})

	t.Run("archive members routed to sink", func(t *testing.T) {
		var out bytes.Buffer
		transfer := newStreamTestTransfer(&out, kProtocolVersion)
		sink := newRecordingSink()
		transfer.downloadSink = sink

		member := &sourceFile{RelPath: []string{"adir", "a.txt"}, Size: 3}
		// SubFiles makes marshalSourceFile advertise archive:true.
		archive := &sourceFile{
			PathID: 0, RelPath: []string{"adir"}, IsDir: true,
			SubFiles: []*sourceFile{member},
		}
		line, err := archive.marshalSourceFile()
		require.NoError(t, err)
		transfer.buffer.addBuffer([]byte("#NAME:" + encodeString(line) + "\n"))

		writer, name, err := transfer.recvFileNameV3(nil)
		require.NoError(t, err)
		assert.Equal(t, "adir", name)
		require.NotNil(t, writer)

		memberLine, err := member.marshalSourceFile()
		require.NoError(t, err)
		_, err = writer.Write([]byte(encodeString(memberLine) + "\n"))
		require.NoError(t, err)
		_, err = writer.Write([]byte("abc"))
		require.NoError(t, err)
		require.NoError(t, writer.Close())

		files := sink.snapshot()
		require.Len(t, files, 1)
		assert.Equal(t, "adir/a.txt", files[0].name)
		assert.Equal(t, "abc", files[0].data.String())
	})
}

func TestDownloadSinkEndToEndProtocols(t *testing.T) {
	protocols := []int{kProtocolVersion, kProtocolVersion3, kProtocolVersion2, kProtocolVersion2 - 1}
	for _, protocol := range protocols {
		t.Run("protocol", func(t *testing.T) {
			pair := newStreamPair(t, protocol)
			// The batch contains a directory entry, which is only encoded
			// (and recognized) in directory mode on both sides.
			pair.sender.transferConfig.Directory = true
			pair.receiver.transferConfig.Directory = true
			sink := newRecordingSink()
			pair.receiver.downloadSink = sink
			recFS := newRecordingFS(osFileSystem{})
			pair.receiver.fs = recFS

			content1 := bytes.Repeat([]byte("stream-"), 100)
			content2 := []byte("second file")
			files := []*sourceFile{
				streamSrcFile("a.txt", content1),
				streamSrcFile("b.txt", content2),
				{PathID: 2, RelPath: []string{"adir"}, IsDir: true},
			}

			recvErr := make(chan error, 1)
			go func() {
				_, err := pair.receiver.recvFiles("", nil)
				recvErr <- err
			}()

			_, err := pair.sender.sendFiles(files, nil)
			require.NoError(t, err)
			require.NoError(t, <-recvErr)

			got := sink.snapshot()
			require.Len(t, got, 2)
			assert.Equal(t, "a.txt", got[0].name)
			assert.Equal(t, int64(len(content1)), got[0].size)
			assert.True(t, bytes.Equal(got[0].data.Bytes(), content1))
			assert.Equal(t, 1, got[0].closeCount)
			assert.Equal(t, 1, got[1].closeCount)
			assert.Equal(t, "b.txt", got[1].name)
			assert.Equal(t, content2, got[1].data.Bytes())

			// Sink mode must never touch the local filesystem.
			assert.Empty(t, recFS.Calls())
		})
	}
}

func TestFilterDownloadFilesToSink(t *testing.T) {
	pair := newStreamPair(t, kProtocolVersion)
	pair.sender.tunnelConnected = false
	pair.receiver.tunnelConnected = false
	sink := newRecordingSink()
	pair.receiver.downloadSink = sink

	filter := &TrzszFilter{trigger: &trzszTrigger{winServer: isWindowsEnvironment()}}

	recvErr := make(chan error, 1)
	go func() {
		recvErr <- filter.downloadFiles(pair.receiver)
	}()

	// The server side first consumes the client's ACT, then sends CFG.
	action, err := pair.sender.recvAction()
	require.NoError(t, err)
	require.NoError(t, pair.sender.sendConfig(&baseArgs{
		Quiet:     true,
		Directory: true,
		Bufsize:   bufferSize{10 * 1024 * 1024},
		Timeout:   5,
	}, action, getEscapeChars(false),
		tmuxNormalMode, 0, nil))

	content := []byte("filter sink bytes")
	_, err = pair.sender.sendFiles([]*sourceFile{
		streamSrcFile("filter.txt", content),
	}, nil)
	require.NoError(t, err)
	require.NoError(t, <-recvErr)

	files := sink.snapshot()
	require.Len(t, files, 1)
	assert.Equal(t, "filter.txt", files[0].name)
	assert.Equal(t, content, files[0].data.Bytes())
}

func TestFilterUploadReadersEndToEnd(t *testing.T) {
	t.Run("queued", func(t *testing.T) { testFilterUploadReadersEndToEnd(t, 0, false) })
	t.Run("peer requested", func(t *testing.T) { testFilterUploadReadersEndToEnd(t, 0, true) })
	t.Run("cancel queued batch", func(t *testing.T) {
		filter := &TrzszFilter{serverIn: discardWriteCloser{}}
		files := []UploadFile{{Name: "empty", Reader: bytes.NewReader(nil)}}
		result, err := filter.UploadReadersWithResult(files)
		require.NoError(t, err)
		filter.StopTransferringFiles(false)
		require.ErrorIs(t, <-result, errStopped)
		result, err = filter.UploadReadersWithResult(files)
		require.NoError(t, err)
		filter.Close()
		require.ErrorIs(t, <-result, io.ErrClosedPipe)
	})
}

func TestSlowUploadHandshake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		testFilterUploadReadersEndToEnd(t, 5*time.Second, false)
	})
}

func testFilterUploadReadersEndToEnd(t *testing.T, handshakeDelay time.Duration, peerRequested bool) {
	pair := newStreamPair(t, kProtocolVersion)
	// The in-memory pair has no tunnel connection; keep the ACT exchange
	// in plain newline framing.
	pair.sender.tunnelConnected = false
	pair.receiver.tunnelConnected = false
	sink := newRecordingSink()
	pair.receiver.downloadSink = sink

	filter := &TrzszFilter{serverIn: discardWriteCloser{}, trigger: &trzszTrigger{}}
	content := []byte("filter upload bytes")
	filter.options.ChooseUploadFiles = func(directory bool) ([]UploadFile, error) {
		if !peerRequested || directory {
			return nil, errors.New("unexpected chooser request")
		}
		return []UploadFile{{Name: "up.txt", Reader: bytes.NewReader(content), Size: int64(len(content))}}, nil
	}
	if !peerRequested {
		require.NoError(t, filter.UploadReaders([]UploadFile{
			{Name: "up.txt", Reader: bytes.NewReader(content), Size: int64(len(content))},
			{Name: "empty", Reader: bytes.NewReader(nil)},
		}))
	}

	time.Sleep(handshakeDelay)
	uploadErr := make(chan error, 1)
	go func() {
		uploadErr <- filter.uploadFiles(pair.sender, false, false)
	}()

	// The server side first consumes the client's ACT, then sends CFG.
	_, err := pair.receiver.recvAction()
	require.NoError(t, err)
	require.NoError(t, pair.receiver.sendConfig(&baseArgs{
		Quiet:   true,
		Bufsize: bufferSize{10 * 1024 * 1024},
		Timeout: 5,
	}, &transferAction{Protocol: kProtocolVersion}, getEscapeChars(false),
		tmuxNormalMode, 0, nil))

	_, err = pair.receiver.recvFiles("", nil)
	require.NoError(t, err)
	require.NoError(t, <-uploadErr)

	// The queue is consumed by uploadFiles.
	assert.Nil(t, filter.pendingUpload.Load())

	files := sink.snapshot()
	if peerRequested {
		require.Len(t, files, 1)
	} else {
		require.Len(t, files, 2)
		assert.Equal(t, "empty", files[1].name)
		assert.Empty(t, files[1].data.Bytes())
	}
	assert.Equal(t, "up.txt", files[0].name)
	assert.Equal(t, content, files[0].data.Bytes())
}

func TestConcurrentUploadReadersReserveOneSlot(t *testing.T) {
	filter := &TrzszFilter{serverIn: discardWriteCloser{}}
	const count = 16
	start := make(chan struct{})
	type result struct {
		name string
		err  error
	}
	results := make(chan result, count)
	for i := range count {
		go func() {
			<-start
			name := fmt.Sprintf("file-%d", i)
			results <- result{name, filter.UploadReader(name, bytes.NewReader(nil), 0)}
		}()
	}
	close(start)
	var accepted []string
	for range count {
		result := <-results
		if result.err == nil {
			accepted = append(accepted, result.name)
		} else {
			assert.Contains(t, result.err.Error(), "an upload is already queued")
		}
	}
	require.Len(t, accepted, 1)
	pending := filter.pendingUpload.Load()
	require.NotNil(t, pending)
	require.Len(t, pending.sources, 1)
	assert.Equal(t, accepted, pending.sources[0].RelPath)
}

// The peer supplies a complete empty file via protocol 1. Inspect the last
// wire acknowledgement independently of the local return value.
func TestDownloadSinkCloseFailure(t *testing.T) {
	var out bytes.Buffer
	transfer := newStreamTestTransfer(&out, 1)
	sink := &recordingSink{closeErr: errors.New("flush failed")}
	transfer.downloadSink = sink
	digest := md5.Sum(nil)
	transfer.buffer.addBuffer([]byte("#NUM:1\n#NAME:" + encodeString("a") +
		"\n#SIZE:0\n#MD5:" + encodeBytes(digest[:]) + "\n"))
	_, err := transfer.recvFiles("", nil)
	require.ErrorIs(t, err, sink.closeErr)
	assert.NotContains(t, out.String(), "#SUCC:"+encodeBytes(digest[:]))
	files := sink.snapshot()
	require.Len(t, files, 1)
	assert.Equal(t, 1, files[0].closeCount)
}

type removableSink struct {
	recordingSink
	removed   []string
	removeErr error
}

func (s *removableSink) RemoveFile(name string) error {
	s.removed = append(s.removed, name)
	return s.removeErr
}

func TestDownloadSinkStopAndDelete(t *testing.T) {
	for _, tc := range []struct {
		name      string
		sink      DownloadSink
		wantError string
	}{
		{"delete supported", &removableSink{}, "Stopped and deleted"},
		{"delete failed", &removableSink{removeErr: errors.New("storage busy")}, "storage busy"},
		{"legacy sink", newRecordingSink(), "does not support deletion"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transfer := newStreamTestTransfer(io.Discard, 1)
			transfer.downloadSink = tc.sink
			digest := md5.Sum(nil)
			transfer.buffer.addBuffer([]byte("#NUM:2\n#NAME:" + encodeString("done") +
				"\n#SIZE:0\n#MD5:" + encodeBytes(digest[:]) + "\n#NAME:" + encodeString("partial") +
				"\n#SIZE:2\n#fail:" + encodeString(errStoppedAndDeleted.message) + "\n"))
			_, err := transfer.recvFiles("", nil)
			require.ErrorContains(t, err, tc.wantError)
			if sink, ok := tc.sink.(*removableSink); ok {
				assert.Equal(t, []string{"done", "partial"}, sink.removed)
				for _, f := range sink.snapshot() {
					assert.Equal(t, 1, f.closeCount)
				}
			}
		})
	}
}

// A host can stage writes and publish them only when Close succeeds.
type stagedDownload struct {
	recordingSinkFile
	aborts   int
	onCreate func()
}

func (s *stagedDownload) CreateFile(string, int64) (io.WriteCloser, error) {
	if s.onCreate != nil {
		s.onCreate()
	}
	return s, nil
}

func (s *stagedDownload) Abort() error {
	s.aborts++
	return nil
}

func TestDownloadSinkInvalidChecksumAbortsWriter(t *testing.T) {
	var out bytes.Buffer
	transfer := newStreamTestTransfer(&out, 1)
	sink := &stagedDownload{}
	transfer.downloadSink = sink
	transfer.buffer.addBuffer([]byte("#NUM:1\n#NAME:" + encodeString("a") +
		"\n#SIZE:0\n#MD5:" + encodeBytes([]byte("wrong")) + "\n"))
	_, err := transfer.recvFiles("", nil)
	require.ErrorContains(t, err, "Check MD5 failed")
	assert.Equal(t, 1, sink.aborts)
	assert.Zero(t, sink.closeCount)
}

type completeFilesOnly struct{ stagedDownload }

func (s *completeFilesOnly) ClosePartial() error { return s.Abort() }

func TestDownloadSinkKeepSkipsCompleteFileCallback(t *testing.T) {
	transfer := newStreamTestTransfer(io.Discard, 1)
	sink := &completeFilesOnly{}
	file := &sinkFileWriter{writer: sink}
	_, err := file.Write([]byte("partial"))
	require.NoError(t, err)
	require.ErrorIs(t, transfer.finishFile(file, errStopped), errStopped)
	assert.Equal(t, 1, sink.aborts)
	assert.Zero(t, sink.closeCount)
}

type stagedArchiveSink struct {
	members []*stagedDownload
}

func (s *stagedArchiveSink) CreateFile(name string, _ int64) (io.WriteCloser, error) {
	member := &stagedDownload{recordingSinkFile: recordingSinkFile{name: name}}
	s.members = append(s.members, member)
	return member, nil
}

func TestDownloadSinkArchiveVerifiesBeforePublishingMembers(t *testing.T) {
	var payload []byte
	for _, name := range []string{"one", "two"} {
		payload = append(payload, makeArchiveTestHeader(t, &sourceFile{
			RelPath: []string{"dir", name}, Size: int64(len(name)),
		})...)
		payload = append(payload, name...)
	}
	digest := md5.Sum(payload)
	for _, tc := range []struct {
		name    string
		last    string
		wantErr string
	}{
		{"valid", "#MD5:" + encodeBytes(digest[:]), ""},
		{"bad checksum", "#MD5:" + encodeBytes([]byte("wrong")), "Check MD5 failed"},
		{"stopped", "#fail:" + encodeString(errStopped.message), errStopped.message},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transfer := newStreamTestTransfer(io.Discard, 1)
			sink := &stagedArchiveSink{}
			transfer.downloadSink = sink
			archive := &archiveFileWriter{transfer: transfer}
			transfer.buffer.addBuffer([]byte(fmt.Sprintf("#SIZE:%d\n#DATA:%s\n%s\n",
				len(payload), encodeBytes(payload), tc.last)))
			got, err := transfer.recvVerifiedFile(archive, nil)
			require.Len(t, sink.members, 2)
			for _, member := range sink.members {
				if tc.wantErr == "" {
					require.NoError(t, err)
					assert.Equal(t, digest[:], got)
					assert.Equal(t, 1, member.closeCount)
					assert.Zero(t, member.aborts)
				} else {
					require.ErrorContains(t, err, tc.wantErr)
					assert.Zero(t, member.closeCount)
					assert.Equal(t, 1, member.aborts)
				}
			}
		})
	}
}

func TestWasmTriggerAcrossReads(t *testing.T) {
	output := "prefix\x1b[s" + trzszTriggerMarker + "S:1.2.2:1234567890000:1234\r\n"
	detect := func(buffer *trzszTriggerBuffer, detector *trzszDetector, chunk string) (string, *trzszTrigger) {
		buf, alreadyWritten := buffer.push([]byte(chunk))
		buf, trigger := detector.detectTrzsz(buf, true)
		return string(buf[alreadyWritten:]), trigger
	}
	for split := 1; split < len(output); split++ {
		var buffer trzszTriggerBuffer
		detector := newTrzszDetector(false, false)
		first, trigger := detect(&buffer, detector, output[:split])
		require.Nil(t, trigger, "split at %d", split)
		second, trigger := detect(&buffer, detector, output[split:])
		require.NotNil(t, trigger, "split at %d", split)
		assert.Equal(t, "1234567890000", trigger.uniqueID)
		assert.Equal(t, 1234, trigger.tunnelPort)
		assert.Equal(t, "prefix\x1b[s::TRZSZGO:TRANSFER:S:1.2.2:1234567890000:1234\r\n", first+second)
		assert.Empty(t, buffer.pending)
	}
	var buffer trzszTriggerBuffer
	detector := newTrzszDetector(false, false)
	for _, chunk := range []string{"Password:", ":", " try again: ", "status::", "\r\n"} {
		out, trigger := detect(&buffer, detector, chunk)
		assert.Nil(t, trigger)
		assert.Equal(t, chunk, out)
	}
}

type stagedRemovableDownload struct {
	stagedDownload
	removed []string
}

func (s *stagedRemovableDownload) RemoveFile(name string) error {
	s.removed = append(s.removed, name)
	return nil
}

func TestDownloadSinkLocalStop(t *testing.T) {
	for _, remove := range []bool{false, true} {
		t.Run(fmt.Sprintf("delete=%t", remove), func(t *testing.T) {
			transfer := newStreamTestTransfer(io.Discard, 1)
			filter := &TrzszFilter{}
			filter.transfer.Store(transfer)
			sink := &stagedRemovableDownload{}
			sink.onCreate = func() { filter.StopTransferringFiles(remove) }
			transfer.downloadSink = sink
			transfer.buffer.addBuffer([]byte("#NUM:1\n#NAME:" + encodeString("partial") + "\n"))
			_, err := transfer.recvFiles("", nil)
			if remove {
				require.ErrorIs(t, err, errStoppedAndDeleted)
				assert.Equal(t, []string{"partial"}, sink.removed)
				assert.Equal(t, 1, sink.aborts)
				assert.Zero(t, sink.closeCount)
			} else {
				require.ErrorIs(t, err, errStopped)
				assert.Empty(t, sink.removed)
				assert.Zero(t, sink.aborts)
				assert.Equal(t, 1, sink.closeCount)
			}
		})
	}
}

type namedSink map[string]*bytes.Buffer

func (s namedSink) CreateFile(name string, _ int64) (io.WriteCloser, error) {
	b := new(bytes.Buffer)
	s[name] = b
	return nopWriteCloser{b}, nil
}

func (s namedSink) RemoveFile(name string) error {
	delete(s, name)
	return nil
}

func TestDownloadSinkDuplicateRollback(t *testing.T) {
	for _, directory := range []bool{false, true} {
		t.Run(fmt.Sprintf("directory=%t", directory), func(t *testing.T) {
			transfer := newStreamTestTransfer(io.Discard, 1)
			transfer.transferConfig.Overwrite = false
			transfer.transferConfig.Directory = directory
			sink := namedSink{}
			transfer.downloadSink = sink
			transfer.buffer.addBuffer([]byte("#NUM:2\n"))
			for id := range 2 {
				name := "report"
				if directory {
					src := &sourceFile{PathID: id, RelPath: []string{"dir", name}, Size: 1}
					var err error
					name, err = src.marshalSourceFile()
					require.NoError(t, err)
				}
				data := []byte{byte('a' + id)}
				digest := md5.Sum([]byte("a")) // second file fails verification
				transfer.buffer.addBuffer([]byte("#NAME:" + encodeString(name) + "\n#SIZE:1\n#DATA:" +
					encodeBytes(data) + "\n#MD5:" + encodeBytes(digest[:]) + "\n"))
			}
			_, err := transfer.recvFiles("", nil)
			require.ErrorContains(t, err, "Check MD5 failed")
			key := "report"
			if directory {
				key = "dir/report"
			}
			require.Len(t, sink, 1)
			require.Contains(t, sink, key)
			assert.Equal(t, "a", sink[key].String())
		})
	}
}
