import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { setImmediate as nextTurn } from "node:timers/promises";
import { createSession, defineCreateFilter } from "../src/core.ts";
import type { CreateFilterOptions, StopDecision, TransferFile } from "../src/index.ts";

type RawFactory = Parameters<typeof createSession>[0];
type RawSession = ReturnType<RawFactory>;
type Done = Parameters<RawSession["input"]>[1];
type Choose = NonNullable<Parameters<RawFactory>[2]>;

const host: CreateFilterOptions = {
  sendToRemote() {},
  writeToTerminal() {},
  onReceiveFile() {},
};
const file: TransferFile = { name: "one", bytes: Uint8Array.of(1) };

function openSession(options: Partial<CreateFilterOptions> = {}, methods: Partial<RawSession> = {}) {
  let callbacks!: Parameters<RawFactory>;
  const session = createSession((...args) => {
    callbacks = args;
    return {
      input(_bytes, done) { done(null); },
      receive(_bytes, done) { done(null); },
      uploadFiles(_files, done) { done(null); return null; },
      setTerminalColumns() {},
      close() {},
      ...methods,
    };
  }, { ...host, ...options });
  const [send, save, choose, hooks] = callbacks;
  return { session, send, save, choose, hooks };
}

function chooseFiles(choose: Choose, directory = false) {
  return new Promise<{ error: string | null; files?: readonly TransferFile[] }>(resolve => {
    choose(directory, (error, files) => resolve({ error, files }));
  });
}

describe("session initialization", () => {
  it("shares the runtime while keeping session lifetimes independent", async () => {
    const ready = Promise.withResolvers<void>();
    let loads = 0;
    const create = defineCreateFilter(async () => {
      loads++;
      await ready.promise;
      return options => openSession(options).session;
    });
    const cancelled = new AbortController();
    const active = new AbortController();
    const abandoned = create({ ...host, signal: cancelled.signal });
    const pending = create({ ...host, signal: active.signal });
    cancelled.abort();
    await assert.rejects(abandoned, { name: "AbortError" });
    ready.resolve();
    const session = await pending;
    const other = await create(host);
    assert.equal(loads, 1);
    active.abort();
    await assert.rejects(session.processTerminalInput("a"), /closed/);
    await other.processTerminalInput("b");
    other.close();
  });

  it("skips aborted requests and retries a failed runtime load", async () => {
    let loads = 0;
    const create = defineCreateFilter(async () => {
      if (++loads === 1) throw new Error("load failed");
      return options => openSession(options).session;
    });
    await assert.rejects(create({ ...host, signal: AbortSignal.abort() }), { name: "AbortError" });
    assert.equal(loads, 0);
    await assert.rejects(create(host), /load failed/);
    (await create(host)).close();
    (await create(host)).close();
    assert.equal(loads, 2);
  });

  it("validates options before creating a Go session", () => {
    assert.throws(() => createSession(() => assert.fail("unexpected session"), {
      ...host,
      // @ts-expect-error Exercise invalid input from untyped JavaScript.
      onSendFile: 42,
    }), /onSendFile must be a function/);
  });
});

describe("terminal I/O", () => {
  it("preserves UTF-8, binary input and mixed WebSocket message order", async () => {
    const keys: number[] = [];
    const output: number[] = [];
    const widths: number[] = [];
    const { session } = openSession({ terminalColumns: 90 }, {
      input(bytes, done) { keys.push(...bytes); done(null); },
      receive(bytes, done) { output.push(...bytes); done(null); },
      setTerminalColumns(columns) { widths.push(columns); },
    });
    await Promise.all([
      session.processTerminalInput("传"),
      session.processTerminalInput("ÿ"),
      session.processTerminalBinaryInput("\x00\xff"),
      session.processTerminalInput(Uint8Array.of(128)),
      session.processRemoteOutput(new Blob(["A"])),
      session.processRemoteOutput(Uint8Array.of(66).buffer),
      session.processRemoteOutput("C"),
      session.processRemoteOutput(Uint8Array.of(68)),
    ]);
    assert.deepEqual(keys, [...new TextEncoder().encode("传ÿ"), 0, 255, 128]);
    assert.deepEqual(output, [65, 66, 67, 68]);
    session.setTerminalColumns(80);
    assert.throws(() => session.setTerminalColumns(0), RangeError);
    assert.deepEqual(widths, [90, 80]);
  });

  it("orders keystrokes independently of pending remote output", async () => {
    const calls: (number | string)[] = [];
    const receiving = Promise.withResolvers<Done>();
    const { session } = openSession({}, {
      receive(_bytes, done) { receiving.resolve(done); },
      input(bytes, done) {
        calls.push(bytes[0]);
        setImmediate(() => { calls.push("written"); done(null); });
      },
    });
    const receive = session.processRemoteOutput(file.bytes);
    const finish = await receiving.promise;
    await Promise.all([session.processTerminalInput("a"), session.processTerminalInput("\x03")]);
    assert.deepEqual(calls, [97, "written", 3, "written"]);
    finish(null);
    await receive;
  });

  it("keeps the receive queue usable after validation and Blob read failures", async () => {
    const received: number[] = [];
    const { session } = openSession({}, {
      receive(bytes, done) { received.push(...bytes); done(null); },
    });
    class FailedBlob extends Blob {
      override async arrayBuffer(): Promise<ArrayBuffer> { throw new Error("read failed"); }
    }
    // @ts-expect-error Exercise invalid input from untyped JavaScript.
    const invalid = session.processRemoteOutput(42);
    const failed = session.processRemoteOutput(new FailedBlob());
    const valid = session.processRemoteOutput(Uint8Array.of(42));
    await assert.rejects(invalid, TypeError);
    await assert.rejects(failed, /read failed/);
    await valid;
    assert.deepEqual(received, [42]);
  });

  it("waits for host writes and reports write errors separately from input acceptance", async () => {
    const gate = Promise.withResolvers<void>();
    const errors: Error[] = [];
    const failure = new Error("socket closed");
    const { session, send, hooks } = openSession({
      async sendToRemote(bytes) { assert.deepEqual(bytes, file.bytes); await gate.promise; },
      writeToTerminal() { throw new Error("render failed"); },
      onError(error) { errors.push(error); },
    });
    await session.processTerminalInput("a");
    const results: (string | null)[] = [];
    send(file.bytes, error => results.push(error));
    await nextTurn();
    assert.deepEqual(results, []);
    gate.reject(failure);
    await nextTurn();
    assert.deepEqual(results, ["socket closed"]);
    const render = await new Promise(resolve => hooks.onTerminalOutput(file.bytes, resolve));
    assert.equal(render, "render failed");
    assert.deepEqual(errors.map(e => e.message), ["socket closed", "render failed"]);
    assert.equal(errors[0], failure);
  });

  it("delivers terminal output and transfer state until close", async () => {
    const output: number[] = [];
    const states: boolean[] = [];
    const { session, hooks } = openSession({
      writeToTerminal(bytes) { output.push(...bytes); },
      onTransferStateChange(active) { states.push(active); },
    });
    assert.ok(hooks.onTransferState);
    hooks.onTransferState(true);
    await new Promise(resolve => hooks.onTerminalOutput(Uint8Array.of(27, 91), resolve));
    hooks.onTransferState(false);
    await nextTurn();
    session.close();
    await new Promise(resolve => hooks.onTerminalOutput(file.bytes, resolve));
    assert.deepEqual(output, [27, 91]);
    assert.deepEqual(states, [true, false]);
  });
});

describe("file transfers", () => {
  it("preserves selected file order and waits for the picker", async () => {
    const selection = Promise.withResolvers<readonly TransferFile[]>();
    const files = [file, { name: "empty", bytes: Buffer.alloc(0) }];
    const { choose } = openSession({
      onSendFile(directory, { signal }) {
        assert.equal(directory, false);
        assert.equal(signal.aborted, false);
        return selection.promise;
      },
    });
    assert.ok(choose);
    const results: unknown[] = [];
    const pending = chooseFiles(choose).then(result => results.push(result));
    await nextTurn();
    assert.deepEqual(results, []);
    selection.resolve(files);
    await pending;
    assert.deepEqual(results, [{ error: null, files }]);
  });

  it("distinguishes cancelled selections, invalid file records and picker errors", async () => {
    const cases: [() => unknown, string | null][] = [
      [() => null, "Expected an array of files"],
      [() => ["/local/path"], "Expected { name, bytes: Uint8Array }"],
      [() => [{ name: "a", bytes: "text" }], "Expected { name, bytes: Uint8Array }"],
      [() => [], null],
      [async () => { throw new Error("read failed"); }, "read failed"],
    ];
    for (const [onSendFile, error] of cases) {
      // @ts-expect-error The host intentionally returns unvalidated values.
      const { choose } = openSession({ onSendFile });
      assert.ok(choose);
      assert.deepEqual(await chooseFiles(choose, true), { error, files: error ? undefined : [] });
    }
  });

  it("rejects an empty, invalid or busy upload batch", async () => {
    const { session } = openSession({}, { uploadFiles: () => "upload is busy" });
    await assert.rejects(session.upload([]), /Nothing to upload/);
    // @ts-expect-error Exercise invalid file records from untyped JavaScript.
    await assert.rejects(session.upload(["one"]), TypeError);
    await assert.rejects(session.upload([file]), /busy/);
  });

  it("settles each upload on completion, transfer error or close", async () => {
    const files = [file, { name: "empty", bytes: new Uint8Array() }];
    let finish!: Done;
    const { session } = openSession({}, {
      uploadFiles(batch, done) { assert.deepEqual(batch, files); finish = done; return null; },
    });
    let completed = false;
    const first = session.upload(files).then(() => { completed = true; });
    await nextTurn();
    assert.equal(completed, false);
    finish(null);
    await first;
    const failed = session.upload(files);
    finish("peer stopped");
    await assert.rejects(failed, /peer stopped/);
    const closed = session.upload(files);
    session.close();
    await assert.rejects(closed, /closed/);
    finish(null);
  });

  it("acknowledges a download after saving and forwards storage failures", async () => {
    for (const error of [null, "disk full"]) {
      const write = Promise.withResolvers<void>();
      const results: (string | null)[] = [];
      const { save } = openSession({
        onReceiveFile(name, bytes) {
          assert.deepEqual({ name, bytes }, file);
          return write.promise;
        },
      });
      save(file.name, file.bytes, result => results.push(result));
      await nextTurn();
      assert.deepEqual(results, []);
      if (error === null) write.resolve();
      else write.reject(new Error(error));
      await nextTurn();
      assert.deepEqual(results, [error]);
    }
  });

  it("reports a declined download to the peer", async () => {
    const { save } = openSession({ onReceiveFile: () => false });
    assert.equal(await new Promise(resolve => save(file.name, file.bytes, resolve)), "Save cancelled");
  });
});

describe("cancellation and close", () => {
  it("passes the upload direction to a synchronous stop decision", async () => {
    const { hooks: { confirmStop } } = openSession({
      onStop({ direction }) { assert.equal(direction, "upload"); return "continue"; },
    });
    assert.ok(confirmStop);
    const result = await new Promise(resolve => confirmStop("upload", (...args) => resolve(args)));
    assert.deepEqual(result, [null, "continue"]);
  });

  it("waits for an asynchronous download stop decision", async () => {
    const gate = Promise.withResolvers<StopDecision>();
    const results: unknown[] = [];
    const { hooks } = openSession({
      onStop({ signal, direction }) {
        assert.equal(signal.aborted, false);
        assert.equal(direction, "download");
        return gate.promise;
      },
    });
    assert.ok(hooks.confirmStop);
    hooks.confirmStop("download", (...args) => results.push(args));
    await nextTurn();
    assert.deepEqual(results, []);
    gate.resolve("keep");
    await nextTurn();
    assert.deepEqual(results, [[null, "keep"]]);
  });

  it("Ctrl-C dismisses the picker and leaves the shell usable", async () => {
    const opened = Promise.withResolvers<AbortSignal>();
    const typed: number[] = [];
    const { session, choose } = openSession({
      onSendFile(_directory, { signal }) {
        opened.resolve(signal);
        return new Promise<never>(() => {});
      },
    }, { input(bytes, done) { typed.push(...bytes); done(null); } });
    assert.ok(choose);
    const pending = chooseFiles(choose);
    const signal = await opened.promise;
    await session.processTerminalInput("\x03");
    assert.deepEqual(await pending, { error: null, files: [] });
    assert.equal(signal.aborted, true);
    await session.processTerminalInput("\r");
    assert.deepEqual(typed, [13]);
  });

  it("close aborts an active picker and ignores its late selection", async () => {
    const opened = Promise.withResolvers<AbortSignal>();
    const picker = Promise.withResolvers<readonly TransferFile[]>();
    const results: unknown[] = [];
    const { session, choose } = openSession({
      onSendFile(_directory, { signal }) { opened.resolve(signal); return picker.promise; },
    });
    assert.ok(choose);
    choose(false, (...args) => results.push(args));
    const signal = await opened.promise;
    session.close();
    assert.equal(signal.aborted, true);
    picker.resolve([file]);
    await nextTurn();
    assert.deepEqual(results, [[null, []]]);
  });

  it("closes the bridge once and rejects subsequent input and output", async () => {
    let closes = 0;
    const { session } = openSession({}, { close() { closes++; } });
    session.close();
    session.close();
    assert.equal(closes, 1);
    await assert.rejects(session.processTerminalInput("a"), /closed/);
    await assert.rejects(session.processRemoteOutput("b"), /closed/);
  });

  it("rejects a pending Blob read and queued remote output on close", { timeout: 1000 }, async () => {
    const reading = Promise.withResolvers<void>();
    const buffer = Promise.withResolvers<ArrayBuffer>();
    class SlowBlob extends Blob {
      override arrayBuffer() {
        reading.resolve();
        return buffer.promise;
      }
    }
    const received: number[] = [];
    const { session } = openSession({}, {
      receive(bytes, done) { received.push(...bytes); done(null); },
    });
    const first = session.processRemoteOutput(new SlowBlob());
    const second = session.processRemoteOutput("queued");
    await reading.promise;
    session.close();
    await Promise.all([assert.rejects(first, /Session closed/), assert.rejects(second, /Session closed/)]);
    buffer.resolve(Uint8Array.of(65).buffer);
    await nextTurn();
    assert.deepEqual(received, []);
  });

  it("suppresses queued and new downloads on close", async () => {
    const files: string[] = [];
    const { session, save } = openSession({
      onReceiveFile(name) { files.push(name); },
    });
    const receiveFile = (name: string) => new Promise(resolve => save(name, file.bytes, resolve));
    assert.equal(await receiveFile("verified"), null);
    const pending = receiveFile("queued");
    session.close();
    assert.equal(await pending, "Session closed");
    assert.equal(await receiveFile("partial"), "Session closed");
    assert.deepEqual(files, ["verified"]);
  });

  it("releases active writes and saves exactly once and ignores late rejections", async () => {
    const signals: AbortSignal[] = [];
    const results: (string | null)[] = [];
    const errors: Error[] = [];
    const gate = Promise.withResolvers<void>();
    function wait({ signal }: { signal: AbortSignal }) {
      signals.push(signal);
      return gate.promise;
    }
    const { session, send, save, hooks } = openSession({
      sendToRemote: (_bytes, ctx) => wait(ctx),
      writeToTerminal: (_bytes, ctx) => wait(ctx),
      onReceiveFile: (_name, _bytes, ctx) => wait(ctx),
      onError(error) { errors.push(error); },
    });
    const done: Done = error => { results.push(error); };
    send(file.bytes, done);
    save(file.name, file.bytes, done);
    hooks.onTerminalOutput(file.bytes, done);
    await nextTurn();
    assert.equal(signals.length, 3);
    session.close();
    assert.ok(signals.every(signal => signal.aborted));
    assert.deepEqual(results, Array(3).fill("Session closed"));
    gate.reject(new Error("late"));
    await nextTurn();
    assert.equal(results.length, 3);
    assert.deepEqual(errors, []);
  });
});
