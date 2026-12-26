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
	"crypto/md5"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

type appendHashTestStep struct {
	step  int64
	wrong bool
}

type appendHashTestCase struct {
	name         string
	srcSize      int64
	tgtSize      int64
	fileSize     int64
	steps        []appendHashTestStep
	wantMatches  []bool
	wantFileSize int64
}

func makeAppendHashTestData(size int64) []byte {
	data := make([]byte, int(size))
	for i := range data {
		data[i] = byte((i*31 + i/251 + 17) % 251)
	}
	return data
}

func newAppendHashTestFile(t *testing.T, data []byte) *os.File {
	t.Helper()

	file, err := os.CreateTemp(t.TempDir(), "prefix-hash-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = file.Close()
	})

	if _, err := file.Write(data); err != nil {
		t.Fatal(err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	return file
}

func newAppendHashTestTransfer(writer io.Writer) *trzszTransfer {
	transfer := newTransfer(writer, nil)
	transfer.transferConfig.Protocol = kProtocolVersion4
	transfer.transferConfig.Newline = "\n"
	transfer.transferConfig.Timeout = 5

	// Use newline-based in-memory framing on every platform.
	transfer.tunnelConnected = true

	return transfer
}

func appendHashTestFeed(t *testing.T, transfer *trzszTransfer, hash *prefixHash) {
	t.Helper()

	data, err := json.Marshal(hash)
	if err != nil {
		t.Fatal(err)
	}

	line := fmt.Sprintf("#HASH:%s\n", encodeString(string(data)))
	transfer.buffer.addBuffer([]byte(line))
}

func appendHashTestFeedSize(transfer *trzszTransfer, size int64) {
	line := fmt.Sprintf("#SIZE:%d\n", size)
	transfer.buffer.addBuffer([]byte(line))
}

func appendHashTestReadAcks(t *testing.T, output *bytes.Buffer) []prefixHashAck {
	t.Helper()

	var acks []prefixHashAck
	scanner := bufio.NewScanner(bytes.NewReader(output.Bytes()))

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "#SUCC:") {
			t.Fatalf("unexpected response: %q", line)
		}

		data, err := decodeString(strings.TrimPrefix(line, "#SUCC:"))
		if err != nil {
			t.Fatal(err)
		}

		var ack prefixHashAck
		if err := json.Unmarshal(data, &ack); err != nil {
			t.Fatal(err)
		}
		acks = append(acks, ack)
	}

	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return acks
}

func appendHashTestHash(data []byte, step appendHashTestStep) *prefixHash {
	hash := &prefixHash{Step: step.step}

	if step.step < 0 || step.step > int64(len(data)) {
		hash.Hash = "invalid"
	} else {
		sum := md5.Sum(data[:int(step.step)])
		hash.Hash = fmt.Sprintf("%x", sum)
	}

	if step.wrong {
		hash.Hash = "invalid"
	}
	return hash
}

func TestRecvPrefixHashStepLimits(t *testing.T) {
	minStep := int64(kMinHashStep)
	maxStep := int64(kMaxHashStep)

	tests := []appendHashTestCase{
		{
			name:         "first step below minimum",
			srcSize:      minStep - 1,
			tgtSize:      minStep - 1,
			fileSize:     minStep - 1,
			steps:        []appendHashTestStep{{step: minStep - 1}},
			wantMatches:  []bool{false},
			wantFileSize: 0,
		},
		{
			name:         "first step at minimum",
			srcSize:      minStep,
			tgtSize:      minStep,
			fileSize:     minStep,
			steps:        []appendHashTestStep{{step: minStep}},
			wantMatches:  []bool{true},
			wantFileSize: minStep,
		},
		{
			name:     "one byte increment after matched prefix",
			srcSize:  minStep + 1,
			tgtSize:  minStep + 1,
			fileSize: minStep + 1,
			steps: []appendHashTestStep{
				{step: minStep},
				{step: minStep + 1},
			},
			wantMatches:  []bool{true, false},
			wantFileSize: minStep,
		},
		{
			name:     "increment below minimum",
			srcSize:  2 * minStep,
			tgtSize:  2 * minStep,
			fileSize: 2 * minStep,
			steps: []appendHashTestStep{
				{step: minStep},
				{step: 2*minStep - 1},
			},
			wantMatches:  []bool{true, false},
			wantFileSize: minStep,
		},
		{
			name:     "increment at minimum",
			srcSize:  2 * minStep,
			tgtSize:  2 * minStep,
			fileSize: 2 * minStep,
			steps: []appendHashTestStep{
				{step: minStep},
				{step: 2 * minStep},
			},
			wantMatches:  []bool{true, true},
			wantFileSize: 2 * minStep,
		},
		{
			name:         "maximum first increment accepted",
			srcSize:      maxStep,
			tgtSize:      maxStep,
			fileSize:     maxStep,
			steps:        []appendHashTestStep{{step: maxStep}},
			wantMatches:  []bool{true},
			wantFileSize: maxStep,
		},
		{
			name:         "first increment above maximum",
			srcSize:      maxStep + 1,
			tgtSize:      maxStep + 1,
			fileSize:     maxStep + 1,
			steps:        []appendHashTestStep{{step: maxStep + 1}},
			wantMatches:  []bool{false},
			wantFileSize: 0,
		},
		{
			name:     "maximum increment accepted after matched prefix",
			srcSize:  minStep + maxStep,
			tgtSize:  minStep + maxStep,
			fileSize: minStep + maxStep,
			steps: []appendHashTestStep{
				{step: minStep},
				{step: minStep + maxStep},
			},
			wantMatches:  []bool{true, true},
			wantFileSize: minStep + maxStep,
		},
		{
			name:     "increment above maximum after matched prefix",
			srcSize:  minStep + maxStep + 1,
			tgtSize:  minStep + maxStep + 1,
			fileSize: minStep + maxStep + 1,
			steps: []appendHashTestStep{
				{step: minStep},
				{step: minStep + maxStep + 1},
			},
			wantMatches:  []bool{true, false},
			wantFileSize: minStep,
		},
		{
			name:         "step exceeds source size",
			srcSize:      minStep,
			tgtSize:      2 * minStep,
			fileSize:     2 * minStep,
			steps:        []appendHashTestStep{{step: 2 * minStep}},
			wantMatches:  []bool{false},
			wantFileSize: 0,
		},
		{
			name:         "step exceeds target size",
			srcSize:      2 * minStep,
			tgtSize:      minStep,
			fileSize:     2 * minStep,
			steps:        []appendHashTestStep{{step: 2 * minStep}},
			wantMatches:  []bool{false},
			wantFileSize: 0,
		},
		{
			name:     "repeated step",
			srcSize:  2 * minStep,
			tgtSize:  2 * minStep,
			fileSize: 2 * minStep,
			steps: []appendHashTestStep{
				{step: minStep},
				{step: minStep},
			},
			wantMatches:  []bool{true, false},
			wantFileSize: minStep,
		},
		{
			name:     "decreasing step",
			srcSize:  2 * minStep,
			tgtSize:  2 * minStep,
			fileSize: 2 * minStep,
			steps: []appendHashTestStep{
				{step: 2 * minStep},
				{step: minStep},
			},
			wantMatches:  []bool{true, false},
			wantFileSize: 2 * minStep,
		},
		{
			name:     "incorrect hash",
			srcSize:  2 * minStep,
			tgtSize:  2 * minStep,
			fileSize: 2 * minStep,
			steps: []appendHashTestStep{
				{step: minStep},
				{step: 2 * minStep, wrong: true},
			},
			wantMatches:  []bool{true, false},
			wantFileSize: minStep,
		},
		{
			name:         "negative step",
			srcSize:      minStep,
			tgtSize:      minStep,
			fileSize:     minStep,
			steps:        []appendHashTestStep{{step: -1}},
			wantMatches:  []bool{false},
			wantFileSize: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := makeAppendHashTestData(tt.fileSize)
			file := newAppendHashTestFile(t, data)

			var output bytes.Buffer
			transfer := newAppendHashTestTransfer(&output)

			for _, step := range tt.steps {
				appendHashTestFeed(t, transfer, appendHashTestHash(data, step))
			}
			appendHashTestFeed(t, transfer, &prefixHash{Over: true})

			srcFile := &sourceFile{Size: tt.srcSize}
			tgtFile := &targetFile{Size: tt.tgtSize}

			err := transfer.recvPrefixHash(
				&simpleFileWriter{file: file},
				srcFile,
				tgtFile,
				nil,
			)
			if err != nil {
				t.Fatalf("recvPrefixHash() failed: %v", err)
			}

			acks := appendHashTestReadAcks(t, &output)
			if len(acks) != len(tt.wantMatches) {
				t.Fatalf("got %d ACKs, want %d: %+v",
					len(acks), len(tt.wantMatches), acks)
			}

			for i, want := range tt.wantMatches {
				if acks[i].Match != want {
					t.Errorf("ACK %d Match = %v, want %v",
						i, acks[i].Match, want)
				}
				if acks[i].Step != tt.steps[i].step {
					t.Errorf("ACK %d Step = %d, want %d",
						i, acks[i].Step, tt.steps[i].step)
				}
			}

			stat, err := file.Stat()
			if err != nil {
				t.Fatal(err)
			}
			if stat.Size() != tt.wantFileSize {
				t.Fatalf("file size = %d, want %d",
					stat.Size(), tt.wantFileSize)
			}

			if _, err := file.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(file)
			if err != nil {
				t.Fatal(err)
			}

			want := data[:int(tt.wantFileSize)]
			if !bytes.Equal(got, want) {
				t.Fatalf("file content after resume mismatch")
			}
		})
	}
}

func TestRecvPrefixHashStopsAfterMismatch(t *testing.T) {
	minStep := int64(kMinHashStep)
	data := makeAppendHashTestData(3 * minStep)

	file := newAppendHashTestFile(t, data)

	var output bytes.Buffer
	transfer := newAppendHashTestTransfer(&output)

	steps := []appendHashTestStep{
		{step: minStep},
		{step: 2 * minStep, wrong: true},
		{step: 3 * minStep},
	}

	for _, step := range steps {
		appendHashTestFeed(t, transfer, appendHashTestHash(data, step))
	}
	appendHashTestFeed(t, transfer, &prefixHash{Over: true})

	srcFile := &sourceFile{Size: int64(len(data))}
	tgtFile := &targetFile{Size: int64(len(data))}

	err := transfer.recvPrefixHash(
		&simpleFileWriter{file: file},
		srcFile,
		tgtFile,
		nil,
	)
	if err != nil {
		t.Fatalf("recvPrefixHash() failed: %v", err)
	}

	acks := appendHashTestReadAcks(t, &output)
	if len(acks) != 2 {
		t.Fatalf("got %d ACKs, want 2: %+v", len(acks), acks)
	}

	if !acks[0].Match || acks[0].Step != minStep {
		t.Errorf("first ACK = %+v, want matching step %d", acks[0], minStep)
	}
	if acks[1].Match || acks[1].Step != 2*minStep {
		t.Errorf("second ACK = %+v, want non-matching step %d",
			acks[1], 2*minStep)
	}

	stat, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if stat.Size() != minStep {
		t.Fatalf("file size = %d, want %d", stat.Size(), minStep)
	}

	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data[:int(minStep)]) {
		t.Fatal("file content after mismatch is incorrect")
	}
}

func TestRecvPrefixHashLegacySizeLimit(t *testing.T) {
	minStep := int64(kMinHashStep)

	tests := []struct {
		name         string
		size         int64
		step         int64
		wantMatch    bool
		wantFileSize int64
	}{
		{
			name:         "step exceeds legacy SIZE",
			size:         minStep,
			step:         2 * minStep,
			wantMatch:    false,
			wantFileSize: 0,
		},
		{
			name:         "step equals legacy SIZE",
			size:         2 * minStep,
			step:         2 * minStep,
			wantMatch:    true,
			wantFileSize: 2 * minStep,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := makeAppendHashTestData(2 * minStep)
			file := newAppendHashTestFile(t, data)

			var output bytes.Buffer
			transfer := newAppendHashTestTransfer(&output)
			transfer.transferConfig.Protocol = kProtocolVersion4 - 1

			appendHashTestFeedSize(transfer, tt.size)
			appendHashTestFeed(t, transfer, appendHashTestHash(
				data,
				appendHashTestStep{step: tt.step},
			))
			appendHashTestFeed(t, transfer, &prefixHash{Over: true})

			srcFile := &sourceFile{Size: 2 * minStep}
			tgtFile := &targetFile{Size: 2 * minStep}

			err := transfer.recvPrefixHash(
				&simpleFileWriter{file: file},
				srcFile,
				tgtFile,
				nil,
			)
			if err != nil {
				t.Fatalf("recvPrefixHash() failed: %v", err)
			}

			acks := appendHashTestReadAcks(t, &output)
			if len(acks) != 1 {
				t.Fatalf("got %d ACKs, want 1: %+v", len(acks), acks)
			}

			if acks[0].Match != tt.wantMatch {
				t.Errorf("ACK Match = %v, want %v",
					acks[0].Match, tt.wantMatch)
			}
			if acks[0].Step != tt.step {
				t.Errorf("ACK Step = %d, want %d",
					acks[0].Step, tt.step)
			}

			stat, err := file.Stat()
			if err != nil {
				t.Fatal(err)
			}
			if stat.Size() != tt.wantFileSize {
				t.Fatalf("file size = %d, want %d",
					stat.Size(), tt.wantFileSize)
			}

			if _, err := file.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(file)
			if err != nil {
				t.Fatal(err)
			}

			want := data[:int(tt.wantFileSize)]
			if !bytes.Equal(got, want) {
				t.Fatal("file content after legacy SIZE check is incorrect")
			}
		})
	}
}

// appendHashTestBufferWriter connects two transfers in memory.
type appendHashTestBufferWriter struct {
	buffer *trzszBuffer
}

func (w appendHashTestBufferWriter) Write(data []byte) (int, error) {
	w.buffer.addBuffer(bytes.Clone(data))
	return len(data), nil
}

func TestPrefixHashResumeTailFallback(t *testing.T) {
	appendSize := int64(1024 * 1024)
	prefixStep := int64(kPrefixHashStep)
	minStep := int64(kMinHashStep)

	tests := []struct {
		name          string
		srcSize       int64
		tgtSize       int64
		wantRemaining int64
	}{
		{
			name:          "file smaller than minimum",
			srcSize:       minStep - 1,
			tgtSize:       minStep - 1,
			wantRemaining: minStep - 1,
		},
		{
			name:          "exactly one prefix hash step",
			srcSize:       prefixStep,
			tgtSize:       prefixStep,
			wantRemaining: 0,
		},
		{
			name:          "tail below minimum",
			srcSize:       prefixStep + minStep - 1,
			tgtSize:       prefixStep + minStep - 1,
			wantRemaining: minStep - 1,
		},
		{
			name:          "tail exactly at minimum",
			srcSize:       prefixStep + minStep,
			tgtSize:       prefixStep + minStep,
			wantRemaining: 0,
		},
		{
			name:          "tail above minimum",
			srcSize:       prefixStep + minStep + 1,
			tgtSize:       prefixStep + minStep + 1,
			wantRemaining: 0,
		},
		{
			name:          "append after tail below minimum",
			srcSize:       prefixStep + minStep - 1 + appendSize,
			tgtSize:       prefixStep + minStep - 1,
			wantRemaining: minStep - 1 + appendSize,
		},
		{
			name:          "append after tail exactly at minimum",
			srcSize:       prefixStep + minStep + appendSize,
			tgtSize:       prefixStep + minStep,
			wantRemaining: appendSize,
		},
		{
			name:          "append after tail above minimum",
			srcSize:       prefixStep + minStep + 1 + appendSize,
			tgtSize:       prefixStep + minStep + 1,
			wantRemaining: appendSize,
		},
		{
			name:          "append after small existing file",
			srcSize:       minStep + appendSize,
			tgtSize:       minStep - 1,
			wantRemaining: minStep + appendSize,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sourceData := makeAppendHashTestData(tt.srcSize)
			targetData := sourceData[:int(tt.tgtSize)]

			src := newAppendHashTestFile(t, sourceData)
			dst := newAppendHashTestFile(t, targetData)

			sender := newAppendHashTestTransfer(nil)
			receiver := newAppendHashTestTransfer(nil)

			sender.writer = appendHashTestBufferWriter{
				buffer: receiver.buffer,
			}
			receiver.writer = appendHashTestBufferWriter{
				buffer: sender.buffer,
			}

			srcFile := &sourceFile{Size: tt.srcSize}
			tgtFile := &targetFile{Size: tt.tgtSize}

			recvDone := make(chan error, 1)
			go func() {
				recvDone <- receiver.recvPrefixHash(
					&simpleFileWriter{file: dst},
					srcFile,
					tgtFile,
					nil,
				)
			}()

			remaining, err := sender.sendPrefixHash(
				src,
				srcFile,
				tgtFile,
				nil,
			)
			if err != nil {
				t.Fatalf("sendPrefixHash() failed: %v", err)
			}

			if err := <-recvDone; err != nil {
				t.Fatalf("recvPrefixHash() failed: %v", err)
			}

			if remaining != tt.wantRemaining {
				t.Fatalf("remaining = %d, want %d",
					remaining, tt.wantRemaining)
			}

			// Simulate transferring the remaining file data.
			if remaining > 0 {
				n, err := io.CopyN(dst, src, remaining)
				if err != nil {
					t.Fatalf("copy remaining data failed: %v", err)
				}
				if n != remaining {
					t.Fatalf("copied %d bytes, want %d", n, remaining)
				}
			}

			if _, err := dst.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(dst)
			if err != nil {
				t.Fatal(err)
			}

			if !bytes.Equal(got, sourceData) {
				t.Fatalf("final file differs from source: got %d bytes, want %d",
					len(got), len(sourceData))
			}
		})
	}
}
