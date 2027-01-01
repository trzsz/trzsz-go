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
	"errors"
	"io"
	"os"
)

var errStreamNotSupported = simpleTrzszError("operation not supported on in-memory stream")

type fileReader interface {
	io.ReadCloser
	getFile() File
	getSize() int64
}

type fileWriter interface {
	io.WriteCloser
	getFile() File
}

type simpleFileReader struct {
	file File
	size int64
}

func (f *simpleFileReader) Read(p []byte) (int, error) {
	return f.file.Read(p)
}

func (f *simpleFileReader) Close() error {
	return f.file.Close()
}

func (f *simpleFileReader) getFile() File {
	return f.file
}

func (f *simpleFileReader) getSize() int64 {
	return f.size
}

type simpleFileWriter struct {
	file File
}

func (f *simpleFileWriter) Write(p []byte) (int, error) {
	return f.file.Write(p)
}

func (f *simpleFileWriter) Close() error {
	return f.file.Close()
}

func (f *simpleFileWriter) getFile() File {
	return f.file
}

// streamFileReader reads an uploaded file from a host-provided io.Reader
// instead of an open file on the filesystem. getFile returns nil so the
// compression probe treats it as a non-file stream, and the receiver-side
// prefix-hash resume logic is never involved on the upload path.
//
// When the underlying reader is an io.Seeker (for example *bytes.Reader),
// Seek is available for the v3 prefix-hash exchange against an existing
// remote file; the returned size after a partial match is the remaining
// number of bytes to send.
type streamFileReader struct {
	reader io.Reader
	size   int64
	closer io.Closer
}

func newStreamFileReader(srcFile *sourceFile) *streamFileReader {
	f := &streamFileReader{reader: srcFile.stream, size: srcFile.Size}
	if closer, ok := srcFile.stream.(io.Closer); ok {
		f.closer = closer
	}
	return f
}

func (f *streamFileReader) Read(p []byte) (int, error) {
	return f.reader.Read(p)
}

func (f *streamFileReader) Close() error {
	if f.closer != nil {
		return f.closer.Close()
	}
	return nil
}

func (f *streamFileReader) getFile() File {
	return nil
}

func (f *streamFileReader) getSize() int64 {
	return f.size
}

func (f *streamFileReader) Seek(offset int64, whence int) (int64, error) {
	seeker, ok := f.reader.(io.Seeker)
	if !ok {
		return 0, simpleTrzszError("stream reader is not seekable")
	}
	return seeker.Seek(offset, whence)
}

func (f *streamFileReader) Write([]byte) (int, error) {
	return 0, errStreamNotSupported
}

func (f *streamFileReader) Truncate(int64) error {
	return errStreamNotSupported
}

func (f *streamFileReader) Stat() (os.FileInfo, error) {
	return nil, errStreamNotSupported
}

func (f *streamFileReader) Readdir(int) ([]os.FileInfo, error) {
	return nil, errStreamNotSupported
}

func (f *streamFileReader) Name() string {
	return ""
}

func (f *streamFileReader) Sync() error {
	return errStreamNotSupported
}

// sinkFileWriter writes downloaded bytes to a host-provided DownloadSink
// writer instead of the local filesystem. getFile returns nil so the v3
// prefix-hash resume logic short-circuits (the sink owns any existing data).
type sinkFileWriter struct {
	writer io.WriteCloser
}

func (f *sinkFileWriter) Write(p []byte) (int, error) {
	return f.writer.Write(p)
}

func (f *sinkFileWriter) Close() error {
	return f.writer.Close()
}

func (f *sinkFileWriter) Abort() error {
	if writer, ok := f.writer.(interface{ Abort() error }); ok {
		return writer.Abort()
	}
	return f.writer.Close()
}

func (f *sinkFileWriter) ClosePartial() error {
	if writer, ok := f.writer.(interface{ ClosePartial() error }); ok {
		return writer.ClosePartial()
	}
	return f.writer.Close()
}

func (f *sinkFileWriter) getFile() File {
	return nil
}

func (t *trzszTransfer) archiveSourceFiles(sourceFiles []*sourceFile) []*sourceFile {
	if t.transferConfig.Overwrite || t.transferConfig.Protocol < kProtocolVersion4 || len(sourceFiles) == 0 {
		return sourceFiles
	}
	newSrcFiles := make([]*sourceFile, sourceFiles[len(sourceFiles)-1].PathID+1)
	for _, srcFile := range sourceFiles {
		if newSrcFiles[srcFile.PathID] == nil {
			newSrcFiles[srcFile.PathID] = srcFile
		} else {
			newSrcFiles[srcFile.PathID].SubFiles = append(newSrcFiles[srcFile.PathID].SubFiles, srcFile)
		}
	}
	return newSrcFiles
}

type archiveFileReader struct {
	files []*sourceFile
	fs    FileSystem
	src   *sourceFile
	idx   int
	buf   []byte
	file  File
	left  int64
	size  int64
}

func (f *archiveFileReader) Read(p []byte) (int, error) {
	for {
		if f.src == nil {
			if f.idx >= len(f.files) {
				return 0, io.EOF
			}
			f.src = f.files[f.idx]
			f.idx++
			f.buf = append([]byte(f.src.Header), '\n')
			if f.file != nil {
				_ = f.file.Close()
			}
			if f.src.IsDir {
				f.file = nil
			} else {
				var err error
				f.file, err = f.fs.Open(f.src.AbsPath)
				if err != nil {
					return 0, simpleTrzszError("Open [%s] error: %v", f.src.AbsPath, err)
				}
			}
			f.left = f.src.Size
		}
		if len(f.buf) > 0 {
			n := copy(p, f.buf)
			f.buf = f.buf[n:]
			return n, nil
		}
		if f.file != nil {
			m := min(int64(len(p)), f.left)
			n, err := f.file.Read(p[:int(m)])
			f.left -= int64(n)
			if err == io.EOF {
				if f.left != 0 {
					return 0, simpleTrzszError("EOF but left [%d] <> 0", f.left)
				}
			} else if err != nil {
				return 0, simpleTrzszError("Read [%s] error: %v", f.src.AbsPath, err)
			}
			if f.left == 0 {
				f.src = nil
			}
			if n > 0 {
				return n, nil
			}
			continue
		}
		f.src = nil
	}
}

func (f *archiveFileReader) Close() error {
	if f.file != nil {
		return f.file.Close()
	}
	return nil
}

func (f *archiveFileReader) getFile() File {
	return nil
}

func (f *archiveFileReader) getSize() int64 {
	return f.size
}

func (t *trzszTransfer) newArchiveReader(srcFile *sourceFile) (fileReader, error) {
	size := int64(0)
	for _, file := range srcFile.SubFiles {
		source, err := file.marshalSourceFile()
		if err != nil {
			return nil, err
		}
		file.Header = encodeString(source)
		size += int64(len(file.Header)) + 1
		if !file.IsDir {
			size += file.Size
		}
	}
	return &archiveFileReader{files: srcFile.SubFiles, fs: t.fileSystem(), size: size}, nil
}

type archiveFileWriter struct {
	transfer *trzszTransfer
	buf      []byte
	file     fileWriter
	left     int64
	name     string
	staged   []archiveMember
}

type archiveMember struct {
	file fileWriter
	name string
}

func (f *archiveFileWriter) Write(p []byte) (int, error) {
	if f.left > 0 && f.file != nil {
		m := min(f.left, int64(len(p)))
		n, err := f.file.Write(p[:int(m)])
		f.left -= int64(n)
		return n, err
	}

	idx := bytes.IndexByte(p, '\n')
	if idx < 0 {
		f.buf = append(f.buf, p...)
		return len(p), nil
	}

	hdr := p[:idx]
	if f.buf != nil {
		hdr = append(f.buf, hdr...)
		f.buf = nil
	}

	jsonName, err := decodeString(string(hdr))
	if err != nil {
		return 0, simpleTrzszError("Decode archive header error: %v", err)
	}
	srcFile, err := unmarshalSourceFile(string(jsonName))
	if err != nil {
		return 0, err
	}

	if f.file != nil {
		if f.transfer.downloadSink != nil {
			f.staged = append(f.staged, f.takeMember())
		} else {
			if err := f.takeMember().finish(false); err != nil {
				return 0, err
			}
		}
	}

	file, _, err := f.transfer.createDirOrFile(srcFile, true)
	if err != nil {
		return 0, err
	}

	f.file = file
	f.left = srcFile.Size
	f.name = srcFile.getFileName()
	return idx + 1, nil
}

func (f *archiveFileWriter) takeMember() archiveMember {
	member := archiveMember{f.file, f.name}
	f.file = nil
	f.left = 0
	f.name = ""
	return member
}

func (m archiveMember) finish(abort bool) error {
	if m.file == nil {
		return nil
	}

	if abort {
		if writer, ok := m.file.(interface{ Abort() error }); ok {
			return writer.Abort()
		}
	}
	if err := m.file.Close(); err != nil {
		return simpleTrzszError("Close file [%s] error: %v", m.name, err)
	}
	return nil
}

func (f *archiveFileWriter) finish(abort bool) error {
	staged := f.staged
	f.staged = nil
	var err error
	for _, member := range staged {
		if memberErr := member.finish(abort || err != nil); memberErr != nil {
			err = errors.Join(err, memberErr)
		}
	}
	return errors.Join(err, f.takeMember().finish(abort || err != nil))
}

func (f *archiveFileWriter) Close() error {
	if f.transfer != nil && f.transfer.downloadSink != nil && (f.left != 0 || len(f.buf) != 0) {
		return errors.Join(simpleTrzszError("Incomplete archive member"), f.Abort())
	}
	return f.finish(false)
}

func (f *archiveFileWriter) Abort() error { return f.finish(true) }

func (f *archiveFileWriter) getFile() File {
	return nil
}

func (t *trzszTransfer) newArchiveWriter(localName string, srcFile *sourceFile, fullPath string) (fileWriter, error) {
	if !srcFile.IsDir {
		return nil, simpleTrzszError("Archive is not a directory: %s", srcFile.getFileName())
	}
	if err := t.doCreateDirectory(fullPath, localName, srcFile.Perm); err != nil {
		return nil, err
	}
	return &archiveFileWriter{transfer: t}, nil
}
