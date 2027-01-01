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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDetectOSC52(t *testing.T) {
	// The injected clipboard records the base64-decoded text written by the
	// OSC52 detector, replacing the former package-level writeToClipboard seam.
	clip := &fakeClipboard{}
	filter := &TrzszFilter{options: TrzszOptions{Clipboard: clip}}

	filter.detectOSC52([]byte("ABC"))
	assert.Empty(t, clip.snapshotWrites())

	filter.detectOSC52([]byte("\x1b]52;"))
	assert.Empty(t, clip.snapshotWrites())

	filter.detectOSC52([]byte("\x1b]52;a;"))
	assert.Empty(t, clip.snapshotWrites())

	filter.detectOSC52([]byte("\x1b]52;a;A\a"))
	assert.Empty(t, clip.snapshotWrites())

	filter.detectOSC52([]byte("\x1b]52;a;A\a\x1b]52;c;WA==\aZ"))
	assert.Equal(t, []string{"X"}, clip.snapshotWrites())

	clip = &fakeClipboard{}
	filter.options.Clipboard = clip
	filter.detectOSC52([]byte("\x1b]52;a;A\a\x1b]52;b;B\a\x1b]52;c;WA==\aZ"))
	assert.Equal(t, []string{"X"}, clip.snapshotWrites())

	clip = &fakeClipboard{}
	filter.options.Clipboard = clip
	filter.detectOSC52([]byte("\x1b]52;c;SGVsbG8"))
	assert.Empty(t, clip.snapshotWrites())
	filter.detectOSC52([]byte("gd29ybGQh\a"))
	assert.Equal(t, []string{"Hello world!"}, clip.snapshotWrites())

	clip = &fakeClipboard{}
	filter.options.Clipboard = clip
	filter.detectOSC52([]byte("\x1b]52;c;QQ=="))
	assert.Empty(t, clip.snapshotWrites())
	filter.detectOSC52([]byte("\x1bxyz\a"))
	assert.Equal(t, []string{"A"}, clip.snapshotWrites())

	clip = &fakeClipboard{}
	filter.options.Clipboard = clip
	filter.detectOSC52([]byte("11\x1b]52;c;QQ==\a\x1b]52;p;eHl6\x1b00"))
	assert.Equal(t, []string{"A", "xyz"}, clip.snapshotWrites())

	clip = &fakeClipboard{}
	filter.options.Clipboard = clip
	filter.detectOSC52([]byte("\x1b]52;c;QUJD"))
	assert.Empty(t, clip.snapshotWrites())
	filter.detectOSC52([]byte("REVGR0hJ"))
	assert.Empty(t, clip.snapshotWrites())
	filter.detectOSC52([]byte("Sg==\a111\x1b]52;p;eHl6\x1b00\x1b]52;c;MTIz"))
	assert.Equal(t, []string{"ABCDEFGHIJ", "xyz"}, clip.snapshotWrites())
	filter.detectOSC52([]byte("\a"))
	assert.Equal(t, []string{"ABCDEFGHIJ", "xyz", "123"}, clip.snapshotWrites())

	clip = &fakeClipboard{}
	filter.options.Clipboard = clip
	filter.detectOSC52([]byte("\x1b]52;c;QQ"))
	const longChunk = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	for range 2000 {
		filter.detectOSC52([]byte(longChunk))
	}
	filter.detectOSC52([]byte("==\x1b"))
	writes := clip.snapshotWrites()
	require.Len(t, writes, 1)
	// (2 + 2000*64 + 2) base64 characters decode to 96001 bytes.
	assert.Len(t, writes[0], 96001)

	clip = &fakeClipboard{}
	filter.options.Clipboard = clip
	filter.detectOSC52([]byte("\x1b]52;c;QQ"))
	for range 2000 {
		filter.detectOSC52([]byte(longChunk))
	}
	filter.detectOSC52([]byte("==$=="))
	assert.Empty(t, clip.snapshotWrites())
	filter.detectOSC52([]byte("\x1b]52;c;QQ==\a"))
	assert.Equal(t, []string{"A"}, clip.snapshotWrites())
}

func TestSetAllowedAutoUploadDirsInvalidSyntax(t *testing.T) {
	filter := &TrzszFilter{}

	err := filter.SetAllowedAutoUploadDirs(`"/tmp/test`)
	if err == nil {
		t.Fatal("expected an error for invalid directory list")
	}
	if !strings.Contains(err.Error(), "parse allowed upload directories failed") {
		t.Fatalf("unexpected error: %v", err)
	}
}
