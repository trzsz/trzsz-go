import type { CreateFilterOptions, FilterSession, StopDecision, TransferFile } from "./index.ts";

type Done = (error: string | null) => void;
type Writer = (bytes: Uint8Array, done: Done) => void;
type Decision<A extends unknown[], T> = (...args: [...A, (error: string | null, value?: T) => void]) => void;
type StopContext = Parameters<NonNullable<CreateFilterOptions["onStop"]>>[0];

interface Hooks {
  onTerminalOutput: Writer;
  onTransferState?(active: boolean): void;
  confirmStop?: Decision<[StopContext["direction"]], StopDecision>;
}

interface RawSession {
  receive: Writer;
  input: Writer;
  uploadFiles(files: readonly TransferFile[], done: Done): string | null;
  setTerminalColumns(columns: number): void;
  close(): void;
}

type RawFactory = (
  send: Writer,
  save: (name: string, bytes: Uint8Array, done: Done) => void,
  choose: Decision<[boolean], readonly TransferFile[]> | undefined,
  hooks: Hooks,
) => RawSession;
type SessionFactory = (options: CreateFilterOptions) => FilterSession;

// The host callbacks may complete synchronously or return a Promise.
// Go acknowledges a download only after onFile has completed.
function hostCallback<A extends unknown[]>(
  fn: (...args: [...A, { signal: AbortSignal }]) => void | Promise<void>,
  signal: AbortSignal,
  onError?: (error: Error) => void,
): (...args: [...A, Done]) => void {
  return (...values) => {
    const args = values.slice(0, -1) as A;
    let done: Done | undefined = values.at(-1) as Done;
    function finish(error: string | null) {
      if (!done) return;
      signal.removeEventListener("abort", cancel);
      const callback = done;
      done = undefined;
      callback(error);
    }
    const cancel = () => finish("Session closed");
    if (signal.aborted) return cancel();
    signal.addEventListener("abort", cancel, { once: true });
    Promise.resolve().then(() => {
      if (!signal.aborted) return fn(...args, { signal });
    }).then(() => finish(null), error => {
      if (!done) return;
      finish(String(error?.message ?? error));
      onError?.(error instanceof Error ? error : new Error(String(error)));
    });
  };
}

async function uploadSelection(
  onSendFile: NonNullable<CreateFilterOptions["onSendFile"]>, directory: boolean, signal: AbortSignal,
) {
  if (signal.aborted) return [];
  const selected = await onSendFile(directory, { signal });
  if (signal.aborted) return [];
  validateFiles(selected);
  return selected;
}

function validateFiles(files: readonly TransferFile[]) {
  if (!Array.isArray(files)) throw new TypeError("Expected an array of files");
  for (const file of files) {
    if (typeof file?.name !== "string" || !(file.bytes instanceof Uint8Array)) {
      throw new TypeError("Expected { name, bytes: Uint8Array }");
    }
  }
}

export function createSession(create: RawFactory, {
  sendToRemote, writeToTerminal, onSendFile, onReceiveFile, onStop,
  onTransferStateChange, onError, signal, terminalColumns,
}: CreateFilterOptions): FilterSession {
  signal?.throwIfAborted();
  for (const [name, fn] of Object.entries({ sendToRemote, writeToTerminal, onReceiveFile })) {
    if (typeof fn !== "function") throw new TypeError(`${name} must be a function`);
  }
  for (const [name, fn] of Object.entries({ onSendFile, onStop, onTransferStateChange, onError })) {
    if (fn !== undefined && typeof fn !== "function") throw new TypeError(`${name} must be a function`);
  }
  let closed = false;
  const controller = new AbortController();
  let picker: AbortController | undefined;
  function decision<A extends unknown[], T>(
    invoke: (signal: AbortSignal, ...args: A) => T | Promise<T>, cancelled: T, isPicker = false,
  ): Decision<A, T> {
    return (...values) => {
      const args = values.slice(0, -1) as A;
      const done = values.at(-1) as (error: string | null, value?: T) => void;
      if (closed) return done(null, cancelled);
      const pending = new AbortController();
      if (isPicker) picker = pending;
      const signal = AbortSignal.any([controller.signal, pending.signal]);
      const cancel = () => {
        if (picker === pending) picker = undefined;
        done(null, cancelled);
      };
      signal.addEventListener("abort", cancel, { once: true });
      function finish(error: string | null, value?: T) {
        signal.removeEventListener("abort", cancel);
        if (picker === pending) picker = undefined;
        if (!signal.aborted) done(error, value);
      }
      // Yield out of the Go callback before invoking application code.
      Promise.resolve().then(() => signal.aborted ? cancelled : invoke(signal, ...args)).then(
        value => finish(null, value),
        error => finish(String(error?.message ?? error)),
      );
    };
  }
  const hooks: Hooks = { onTerminalOutput: hostCallback(writeToTerminal, controller.signal, onError) };
  if (onTransferStateChange) hooks.onTransferState = isTransferring => queueMicrotask(() => {
    if (!closed) onTransferStateChange(isTransferring);
  });
  if (onStop) hooks.confirmStop = decision((signal, direction) => onStop({ signal, direction }), "keep");
  const raw = create(hostCallback(sendToRemote, controller.signal, onError), hostCallback(async (fileName, fileBytes, context) => {
    if (await onReceiveFile(fileName, fileBytes, context) === false) {
      throw new DOMException("Save cancelled", "AbortError");
    }
  }, controller.signal), onSendFile && decision((signal, directory) =>
    uploadSelection(onSendFile, directory, signal), [], true), hooks);
  function checkOpen() {
    if (closed) throw new Error("Session closed");
  }
  function checkBytes(bytes: unknown): asserts bytes is Uint8Array {
    if (!(bytes instanceof Uint8Array)) throw new TypeError("Expected Uint8Array");
  }
  async function readBlob(blob: Blob) {
    const signal = controller.signal;
    let cancel!: () => void;
    const closed = new Promise<never>((_, reject) => {
      cancel = () => reject(new Error("Session closed"));
      signal.addEventListener("abort", cancel, { once: true });
    });
    try {
      return new Uint8Array(await Promise.race([closed, blob.arrayBuffer()]));
    } finally {
      signal.removeEventListener("abort", cancel);
    }
  }
  function orderedWrite(method: "input" | "receive") {
    let pending = Promise.resolve();
    return async (data: Uint8Array | Blob, allowBlob = false) => {
      checkOpen();
      if (!(allowBlob && data instanceof Blob)) checkBytes(data);
      const write = pending.then(async () => {
        checkOpen();
        const bytes = data instanceof Uint8Array ? data : await readBlob(data);
        checkOpen();
        if (method === "input" && picker && bytes.length === 1 && bytes[0] === 3) {
          picker.abort();
          return;
        }
        await new Promise<void>((resolve, reject) => {
          raw[method](bytes, error => error === null ? resolve() : reject(new Error(error)));
        });
      });
      pending = write.catch(() => {});
      return write;
    };
  }
  const receive = orderedWrite("receive");
  const input = orderedWrite("input");
  const encoder = new TextEncoder();
  function close() {
    if (closed) return;
    closed = true;
    signal?.removeEventListener("abort", close);
    controller.abort();
    raw.close();
  }
  signal?.addEventListener("abort", close, { once: true });
  const session: FilterSession = {
    async upload(files) {
      checkOpen();
      validateFiles(files);
      if (!files.length) throw new RangeError("Nothing to upload");
      await new Promise<void>((resolve, reject) => {
        const cancel = () => reject(new Error("Session closed"));
        controller.signal.addEventListener("abort", cancel, { once: true });
        function finish(error: string | null) {
          controller.signal.removeEventListener("abort", cancel);
          if (error === null) resolve();
          else reject(new Error(error));
        }
        try {
          const error = raw.uploadFiles(files, finish);
          if (error !== null) finish(error);
        } catch (error) {
          controller.signal.removeEventListener("abort", cancel);
          reject(error);
        }
      });
    },
    processRemoteOutput(remoteOutput) {
      if (typeof remoteOutput === "string") return receive(encoder.encode(remoteOutput));
      if (remoteOutput instanceof ArrayBuffer) return receive(new Uint8Array(remoteOutput));
      return receive(remoteOutput, true);
    },
    processTerminalInput(terminalInput) {
      return input(typeof terminalInput === "string" ? encoder.encode(terminalInput) : terminalInput);
    },
    async processTerminalBinaryInput(binaryString) {
      if (typeof binaryString !== "string") throw new TypeError("Expected a binary string");
      const bytes = new Uint8Array(binaryString.length);
      for (let i = 0; i < bytes.length; i++) bytes[i] = binaryString.charCodeAt(i);
      return input(bytes);
    },
    setTerminalColumns(columns) {
      checkOpen();
      if (!Number.isInteger(columns) || columns < 1 || columns > 2147483647) {
        throw new RangeError("Expected a positive terminal width");
      }
      raw.setTerminalColumns(columns);
    },
    close,
  };
  if (terminalColumns !== undefined) {
    try {
      session.setTerminalColumns(terminalColumns);
    } catch (error) {
      session.close();
      throw error;
    }
  }
  return session;
}

// Share initialization; each terminal still gets its own session.
export function defineCreateFilter(load: () => Promise<SessionFactory>) {
  let loading: Promise<SessionFactory> | undefined;
  return async function createTrzszFilterSession({ signal, ...options }: CreateFilterOptions) {
    signal?.throwIfAborted();
    if (!loading) {
      loading = load().catch(error => {
        loading = undefined;
        throw error;
      });
    }
    if (!signal) {
      const create = await loading;
      return create(options);
    }

    // Unmounting one terminal must not cancel another terminal's shared load.
    let abort!: () => void;
    const cancelled = new Promise<never>((_, reject) => {
      abort = () => reject(signal.reason);
      signal.addEventListener("abort", abort, { once: true });
    });
    try {
      const create = await Promise.race([loading, cancelled]);
      signal.throwIfAborted();
      return create({ ...options, signal });
    } finally {
      signal.removeEventListener("abort", abort);
    }
  };
}

export async function startFilter(module: WebAssembly.Module): Promise<SessionFactory> {
  // wasm_exec.js installs Go; the Go entry point registers the session factory.
  const runtime = globalThis as typeof globalThis & {
    Go: new () => { importObject: WebAssembly.Imports; run(instance: WebAssembly.Instance): Promise<void> };
    trzszCreateSession?: RawFactory & { apiVersion: number };
  };
  const go = new runtime.Go();
  const instance = await WebAssembly.instantiate(module, go.importObject);
  // Go registers its factory before run() yields to the JS event loop.
  const running = go.run(instance);
  running.catch(error => console.error("trzsz WASM:", error));
  const create = runtime.trzszCreateSession;
  if (typeof create !== "function") throw new Error("Missing trzsz WASM session entry point");
  delete runtime.trzszCreateSession;
  if (create.apiVersion !== 1) throw new Error("Session API requires an updated trzsz-filter.wasm");
  return options => createSession(create, options);
}
