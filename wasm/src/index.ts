import { defineCreateFilter, startFilter } from "./core.ts";

export type StopDecision = "continue" | "keep" | "delete";

export interface TransferFile {
  name: string;
  bytes: Uint8Array;
}

export interface CreateFilterOptions {
  signal?: AbortSignal;
  terminalColumns?: number;
  sendToRemote(outboundBytes: Uint8Array, context: { signal: AbortSignal }): void | Promise<void>;
  writeToTerminal(terminalOutput: Uint8Array, context: { signal: AbortSignal }): void | Promise<void>;
  /** A transport or terminal write failed. The host decides whether to close the session. */
  onError?(error: Error): void;
  /** Return individual files, or an empty array to cancel. allowDirectories describes the peer. */
  onSendFile?(allowDirectories: boolean, context: { signal: AbortSignal }): readonly TransferFile[] | Promise<readonly TransferFile[]>;
  /** Resolve after saving the complete file, return false to decline, or reject on failure. */
  onReceiveFile(fileName: string, fileBytes: Uint8Array, context: { signal: AbortSignal }): void | false | Promise<void | false>;
  /** Called on a stop request. The transfer pauses until the decision resolves. */
  onStop?(context: { signal: AbortSignal; direction: "upload" | "download" }): StopDecision | Promise<StopDecision>;
  onTransferStateChange?(isTransferring: boolean): void;
}

export interface FilterSession {
  /** Upload one batch. Resolves on transfer completion; rejects on failure, cancellation or close. */
  upload(files: readonly TransferFile[]): Promise<void>;
  /** Resolves once the filter has accepted the input bytes. */
  processRemoteOutput(remoteOutput: string | Uint8Array | ArrayBuffer | Blob): Promise<void>;
  /** Resolves once the filter has accepted the input bytes. */
  processTerminalInput(terminalInput: string | Uint8Array): Promise<void>;
  /** Same acceptance semantics as processTerminalInput; preserves xterm binary strings. */
  processTerminalBinaryInput(binaryString: string): Promise<void>;
  setTerminalColumns(columns: number): void;
  close(): void;
}

async function loadModule() {
  const url = new URL("../assets/trzsz-filter.wasm", import.meta.url);
  if (url.protocol === "file:" && globalThis.process?.versions?.node) {
    const { readFile } = await import(/* webpackIgnore: true */ "node:fs/promises");
    return WebAssembly.compile(await readFile(url));
  }
  const response = await fetch(url);
  if (!response.ok) throw new Error(`Failed to load trzsz-filter.wasm: HTTP ${response.status}`);
  if (response.headers.get("content-type") === "application/wasm") {
    return WebAssembly.compileStreaming(response);
  }
  return WebAssembly.compile(await response.arrayBuffer());
}

export const createTrzszFilterSession: (options: CreateFilterOptions) => Promise<FilterSession> = defineCreateFilter(async () => {
  const [, module] = await Promise.all([import("../assets/wasm_exec.js"), loadModule()]);
  return startFilter(module);
});
