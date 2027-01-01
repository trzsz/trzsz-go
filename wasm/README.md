# trzsz-wasm

Create one filter per SSH terminal with `await createTrzszFilterSession(options)`. Browser
and Node.js sessions share the same file hooks. Concurrent calls reuse the WASM
runtime and keep separate transfer state.

## Install and load

Install an archive built from this revision. Import the named ESM entry point:

```js
import { createTrzszFilterSession } from "trzsz-wasm";
```

The package includes the Go runtime and WASM module. The first call to
`createTrzszFilterSession` loads the bundled `assets/trzsz-filter.wasm` from disk in Node.js or via its asset URL in a browser. Web bundlers must preserve or rewrite `new URL("../assets/trzsz-filter.wasm", import.meta.url)`. Serve the binary with the `application/wasm` MIME type for streaming compilation.

For Vite development, exclude the package from dependency pre-bundling so the
asset URL stays relative to the installed package. Production builds emit
the binary with a generated asset URL.

```js
// vite.config.mjs
export default { optimizeDeps: { exclude: ["trzsz-wasm"] } };
```

## Session

### Connect an interactive SSH terminal

The options-object API follows the terminal wiring conventions of
[trzsz.js](https://github.com/trzsz/trzsz.js). Both Node.js and browsers call your
explicit `onSendFile` handler when the peer requests files.

Both hosts use the same exported types:

```ts
import type { CreateFilterOptions, TransferFile } from "trzsz-wasm";

// onSendFile(allowDirectories, { signal }): readonly TransferFile[] | Promise<readonly TransferFile[]>
// onReceiveFile(fileName, fileBytes, { signal }): void | false | Promise<void | false>
// TransferFile = { name: string; bytes: Uint8Array }
```

Use a base name for each selected file. Resolve the picker with `[]` to cancel.
Resolve `onReceiveFile` after the write completes. Reject either promise
to report a selection or storage failure. Pass handlers directly as top-level options.

```js
const lifetime = new AbortController();
// Prepare the filter before opening the WebSocket so the first SSH bytes are received.
let socket;
const fail = error => { console.error(error); socket?.close(); };
const session = await createTrzszFilterSession({
  signal: lifetime.signal,
  sendToRemote: outboundBytes => socket.send(outboundBytes),
  writeToTerminal: terminalOutput => term.write(terminalOutput),
  terminalColumns: term.cols,
  onSendFile,
  onReceiveFile,
  onError: fail,
  onTransferStateChange(isTransferring) { term.element?.toggleAttribute("data-transferring", isTransferring); },
});
lifetime.signal.throwIfAborted();
socket = new WebSocket(sshEndpoint);
socket.binaryType = "arraybuffer";
socket.addEventListener("message", ({ data }) => session.processRemoteOutput(data).catch(fail),
  { signal: lifetime.signal });
socket.addEventListener("open", () => {
  const keys = term.onData(text => session.processTerminalInput(text).catch(fail));
  const binary = term.onBinary(data => session.processTerminalBinaryInput(data).catch(fail));
  const resize = term.onResize(({ cols }) => session.setTerminalColumns(cols));
  session.setTerminalColumns(term.cols);
  lifetime.signal.addEventListener("abort", () => {
    keys.dispose(); binary.dispose(); resize.dispose();
  }, { once: true });
}, { signal: lifetime.signal });
socket.addEventListener("close", () => lifetime.abort(), { once: true });
lifetime.signal.addEventListener("abort", () => socket.close(), { once: true });
// Component unmount: lifetime.abort()
```

In Node.js, write outbound bytes to the SSH channel in `sendToRemote` and feed
its readable chunks to `processRemoteOutput`. The host requests the remote PTY
and forwards window changes to SSH.

`processRemoteOutput` accepts UTF-8 text, ArrayBuffer, Uint8Array (including
Node.js Buffer), and Blob. WebSocket binary frames preserve arbitrary transfer
bytes. `processTerminalInput` accepts raw bytes or encodes text as UTF-8.
For xterm's `onBinary`, call `processTerminalBinaryInput(data)` to preserve
each byte of the binary string. Both session input methods return promises.

| Hook | When it runs | Return |
| --- | --- | --- |
| `sendToRemote(outboundBytes, { signal })` | Filter sends terminal input or protocol bytes to the SSH peer | May return a promise for transport backpressure |
| `writeToTerminal(terminalOutput, { signal })` | Filter writes to the terminal | May return a promise for rendering backpressure |
| `onError(error)` | A transport or terminal write throws or rejects | Notification; the host can close the session |
| `onSendFile(allowDirectories, { signal })` | Peer requests an upload | Return a list (or a promise for a list) of `{ name, bytes }` records, or `[]` to cancel |
| `onReceiveFile(fileName, fileBytes, { signal })` | A verified, complete downloaded file is ready to save | Resolve after saving, return `false` to decline, or reject on a storage error |
| `onStop({ signal, direction })` | Ctrl-C requests a stop during an active transfer | Return a decision or a promise: `"continue"`, `"keep"` (default), or `"delete"` (request deletion at the receiver) |
| `onTransferStateChange(isTransferring)` | Transfer starts or ends | Notification; ending can mean success, cancellation, or failure |

For uploads, the peer handles retention or deletion. For downloads, the
in-memory sink discards incomplete files and cannot remove files the host has
already saved. Offer “keep” to stop a download and retain verified files.
The transfer pauses while `onStop` waits for the user's choice. For example,
use your UI's asynchronous confirmation dialog:

```js
async function onStop({ signal, direction }) {
  const stop = await showStopDialog({ signal, direction }); // true if the user confirms
  return stop ? "keep" : "continue";
}
```

Ctrl-C while an upload picker is open dismisses that request;
closing the session aborts pending upload and stop prompts. Have the UI dismiss its dialog on
`signal.abort`. Interactive hooks and keyboard input require a matching WASM build.

### File transfer methods

- `await session.upload([{ name, bytes }, ...])` starts one batch and resolves when its transfer finishes. Keep feeding remote output while awaiting it. An empty batch, busy session, cancellation, transfer failure or session close rejects the promise. A queued batch waits for the peer to start; Ctrl-C or closing the session cancels that wait.
- The three `process*` methods resolve once the filter accepts the input. Keep input bytes intact until then. Later transport and terminal write failures go to `onError`.
- Uploads copy the entire selected batch into Go memory. Downloads buffer file contents in Go and copy each verified file into JS for saving; archive members can be buffered together until verification. Allow for both copies when choosing file sizes.
- `close()` aborts hook signals and releases the filter's pending waits, including saves and writes. Hosts can use the signal to dismiss UI or cancel I/O. Late results are ignored. Repeated calls are safe. The host owns the socket or stream and closes it separately.

### Choose a save location when the SSH peer runs `tsz`

The filter accepts the peer's transfer request and buffers each file in memory.
It then calls `onReceiveFile(fileName, fileBytes)` once for that file. Choose a
destination and await the write. Return `false` if the user cancels, or throw
if saving fails. Either outcome ends the transfer without acknowledging that
file as saved.

**Browser:** Open the native Save As dialog from a click on a visible button.
This example requires a secure context and browser support for
`showSaveFilePicker`. The peer filename supplies the suggested base name.

```js
async function onReceiveFile(fileName, fileBytes, { signal }) {
  const suggestedName = fileName.split(/[\\/]/).pop();
  const button = document.createElement("button");
  button.textContent = `Save ${suggestedName} as…`;
  let cancel;
  try {
    const handle = await new Promise((resolve, reject) => {
      signal.throwIfAborted();
      cancel = () => reject(signal.reason);
      signal.addEventListener("abort", cancel, { once: true });
      button.onclick = () => {
        button.disabled = true;
        window.showSaveFilePicker({ suggestedName }).then(resolve, reject);
      };
      document.body.append(button);
    });
    signal.throwIfAborted();
    await new Blob([fileBytes]).stream().pipeTo(await handle.createWritable(), { signal });
  } catch (error) {
    if (error.name === "AbortError") return false;
    throw error;
  } finally {
    if (cancel) signal.removeEventListener("abort", cancel);
    button.remove();
  }
}
```

**Node.js:** In an Electron main process, implement the same hook directly:

```js
import { dialog } from "electron";
import { writeFile } from "node:fs/promises";
import { basename } from "node:path";

async function onReceiveFile(fileName, fileBytes, { signal }) {
  const { canceled, filePath } = await dialog.showSaveDialog({ defaultPath: basename(fileName) });
  if (canceled || !filePath) return false;
  signal.throwIfAborted();
  await writeFile(filePath, fileBytes, { signal });
}
```

### Choose files when the SSH peer runs `trz`

Supply `onSendFile` in the options object to select files for this session.
When the filter detects an upload request, it waits for the callback and sends
the selected files in that transfer. A queued `session.upload()` takes precedence.

Return individual files; `allowDirectories` indicates that the peer also accepts directories.
Directory traversal is not implemented by these selectors. For in-memory files,
return `{ name, bytes: Uint8Array }` records with base names. Return `[]`
to cancel; throw to report a read error. The signal aborts
when the picker is cancelled or the session closes.

For a browser terminal, show a file input so the user's click opens the system picker:

```js
async function onSendFile(allowDirectories, { signal }) {
  const selected = await new Promise(resolve => {
    const input = document.createElement("input");
    input.type = "file";
    input.multiple = true;
    function finish(files) {
      signal.removeEventListener("abort", cancel);
      input.remove();
      resolve(files);
    }
    const cancel = () => finish([]);
    input.oncancel = cancel;
    input.onchange = () => finish(Array.from(input.files));
    signal.addEventListener("abort", cancel, { once: true });
    document.body.append(input);
  });
  return Promise.all(selected.map(async file => ({
    name: file.name,
    bytes: new Uint8Array(await file.arrayBuffer()),
  })));
}
```

In Node.js, convert the paths selected by the application's dialog to the same records:

```js
import { readFile } from "node:fs/promises";
import { basename } from "node:path";

async function onSendFile(allowDirectories, { signal }) {
  const paths = await openUploadDialog({ allowDirectories, signal });
  return Promise.all((paths ?? []).map(async path => ({
    name: basename(path),
    bytes: await readFile(path, { signal }),
  })));
}
```

Use the JS adapter and WASM from the same source revision.

## Pack from source

Run `pnpm install --frozen-lockfile` in `wasm/` to install development dependencies. Run `pnpm run typecheck` for strict type checking without emitting files, or `pnpm test` to test the TypeScript source directly (Node.js 22.6+).

Run `npm pack` with Go and Make installed. The prepack step builds the WASM assets and emits JavaScript and type declarations from `src/` into `dist/`. The archive includes these files and the matching WASM assets. The [Node.js round-trip example](https://github.com/trzsz/trzsz-go/tree/main/examples/node-wasm) exercises the installed package with native peers.
