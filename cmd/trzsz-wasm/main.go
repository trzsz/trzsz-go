//go:build js && wasm

package main

import (
	"bytes"
	"errors"
	"io"
	"syscall/js"

	"github.com/trzsz/trzsz-go/trzsz"
)

// JS signals completion after the host has accepted the bytes or saved the file.
func hostCall(callback js.Value, args ...any) (js.Value, error) {
	done := make(chan []js.Value, 1)
	complete := js.FuncOf(func(_ js.Value, result []js.Value) any {
		done <- result
		return nil
	})
	defer complete.Release()
	callback.Invoke(append(args, complete)...)
	result := <-done
	if !result[0].IsNull() {
		return js.Undefined(), errors.New(result[0].String())
	}
	if len(result) > 1 {
		return result[1], nil
	}
	return js.Undefined(), nil
}

type hostWriter struct{ send js.Value }

func (w hostWriter) Write(p []byte) (int, error) {
	if _, err := hostCall(w.send, jsBytes(p)); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (hostWriter) Close() error { return nil }

func jsBytes(p []byte) js.Value {
	b := js.Global().Get("Uint8Array").New(len(p))
	js.CopyBytesToJS(b, p)
	return b
}

func goBytes(value js.Value) []byte {
	data := make([]byte, value.Get("byteLength").Int())
	js.CopyBytesToGo(data, value)
	return data
}

type stopPrompt struct {
	confirm js.Value
	filter  *trzsz.TrzszFilter
}

func (p *stopPrompt) ConfirmStopTransfer(io.ReadCloser, io.WriteCloser) trzsz.ConfirmDecision {
	direction := "download"
	if p.filter.IsUploadingFiles() {
		direction = "upload"
	}
	decision, err := hostCall(p.confirm, direction)
	if err == nil {
		switch decision.String() {
		case "keep":
			return trzsz.ConfirmStopKeep
		case "delete":
			return trzsz.ConfirmStopDelete
		}
	}
	return trzsz.ConfirmContinue
}

// Keep a blocked Go pipe write off the synchronous JS event loop.
func pipeInput(writer *io.PipeWriter) js.Func {
	return js.FuncOf(func(_ js.Value, args []js.Value) any {
		data := goBytes(args[0])
		done := args[1]
		go func() {
			if _, err := writer.Write(data); err != nil {
				done.Invoke(err.Error())
				return
			}
			done.Invoke(js.Null())
		}()
		return nil
	})
}

type download struct {
	bytes.Buffer
	name   string
	notify js.Value
}

func (d *download) Close() error {
	_, err := hostCall(d.notify, d.name, jsBytes(d.Bytes()))
	return err
}

func (d *download) Abort() error {
	d.Reset()
	return nil
}

// The JS save hook only accepts verified, complete files.
func (d *download) ClosePartial() error { return d.Abort() }

type sink struct{ notify js.Value }

func (s sink) CreateFile(name string, _ int64) (io.WriteCloser, error) {
	return &download{name: name, notify: s.notify}, nil
}

func uploadFiles(selected js.Value) []trzsz.UploadFile {
	files := make([]trzsz.UploadFile, selected.Length())
	for i := range files {
		file := selected.Index(i)
		data := goBytes(file.Get("bytes"))
		files[i] = trzsz.UploadFile{Name: file.Get("name").String(), Reader: bytes.NewReader(data), Size: int64(len(data))}
	}
	return files
}

func createSession(_ js.Value, callbacks []js.Value) any {
	clientInput, clientWriter := io.Pipe()
	serverOutput, serverWriter := io.Pipe()
	options := trzsz.TrzszOptions{}
	if callbacks[2].Type() == js.TypeFunction {
		choose := callbacks[2]
		options.ChooseUploadFiles = func(directory bool) ([]trzsz.UploadFile, error) {
			selected, err := hostCall(choose, directory)
			if err != nil {
				return nil, err
			}
			return uploadFiles(selected), nil
		}
	}
	hooks := callbacks[3]
	var prompt stopPrompt
	if confirm := hooks.Get("confirmStop"); confirm.Type() == js.TypeFunction {
		prompt.confirm = confirm
		options.Confirm = &prompt
	}
	clientOutput := hostWriter{send: hooks.Get("onTerminalOutput")}
	filter := trzsz.NewTrzszFilter(clientInput, clientOutput, hostWriter{send: callbacks[0]}, serverOutput, options)
	prompt.filter = filter
	if state := hooks.Get("onTransferState"); state.Type() == js.TypeFunction {
		filter.SetTransferStateCallback(func(active bool) { state.Invoke(active) })
	}
	filter.SetDownloadSink(sink{notify: callbacks[1]})
	upload := js.FuncOf(func(_ js.Value, args []js.Value) any {
		result, err := filter.UploadReadersWithResult(uploadFiles(args[0]))
		if err != nil {
			return err.Error()
		}
		done := args[1]
		go func() {
			if err := <-result; err != nil {
				done.Invoke(err.Error())
			} else {
				done.Invoke(js.Null())
			}
		}()
		return nil
	})
	receive := pipeInput(serverWriter)
	input := pipeInput(clientWriter)
	resize := js.FuncOf(func(_ js.Value, args []js.Value) any {
		filter.SetTerminalColumns(int32(args[0].Int()))
		return nil
	})
	var closeSession js.Func
	closeSession = js.FuncOf(func(js.Value, []js.Value) any {
		// Keep partial uploads on the peer; the JS session discards file
		// callbacks that have not started when the session closes.
		filter.StopTransferringFiles(false)
		filter.Close()
		clientWriter.Close()
		serverWriter.Close()
		serverOutput.Close()
		upload.Release()
		receive.Release()
		input.Release()
		resize.Release()
		closeSession.Release()
		return nil
	})
	return map[string]any{
		"uploadFiles": upload, "receive": receive, "input": input, "setTerminalColumns": resize,
		"close": closeSession,
	}
}

func main() {
	factory := js.FuncOf(createSession)
	factory.Set("apiVersion", 1)
	js.Global().Set("trzszCreateSession", factory)
	select {}
}
