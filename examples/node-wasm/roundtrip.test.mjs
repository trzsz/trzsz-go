import assert from "node:assert/strict";
import { execFile, spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { createTrzszFilterSession } from "trzsz-wasm";

const run = promisify(execFile);
const demo = fileURLToPath(new URL("./roundtrip.mjs", import.meta.url));

test("a failed upload command rejects its batch and reports the transport failure", { timeout: 5000 }, async t => {
  const errors = [];
  const channelError = new Error("SSH channel closed");
  const session = await createTrzszFilterSession({
    sendToRemote() { throw channelError; },
    writeToTerminal() {},
    onReceiveFile() {},
    onError(error) { errors.push(error); },
  });
  t.after(() => session.close());
  await assert.rejects(session.upload([
    { name: "one", bytes: Uint8Array.of(1) },
    { name: "two", bytes: Uint8Array.of(2) },
  ]), /SSH channel closed/);
  assert.deepEqual(errors, [channelError]);
});

test("interactive channel resumes shell input after peer-requested upload", {
  skip: process.platform === "win32",
  timeout: 45000,
}, async t => {
  const dir = await mkdtemp(join(tmpdir(), "trzsz-terminal-test-"));
  t.after(() => rm(dir, { recursive: true, force: true }));
  // A deterministic shell peer on pipes: check the typed command, run the
  // native receiver, then wait for the next command on the same connection.
  const child = spawn("sh", ["-ec", [
    'IFS= read -r cmd && test "$cmd" = trz',
    '"$TRZ" -q .',
    'IFS= read -r cmd && test "$cmd" = pwd',
    'echo shell-resumed',
  ].join("\n")], {
    cwd: dir, env: { ...process.env, TRZ: process.env.TRZ || "trz", TMUX: undefined },
    stdio: ["pipe", "pipe", "inherit"], timeout: 30000, killSignal: "SIGKILL",
  });
  t.after(() => child.kill());
  const finished = Promise.withResolvers();
  const displayed = Promise.withResolvers();
  const states = [];
  let output = "";
  const session = await createTrzszFilterSession({
    sendToRemote: bytes => new Promise((resolve, reject) => {
      child.stdin.write(bytes, error => error ? reject(error) : resolve());
    }),
    writeToTerminal(bytes) {
      output += Buffer.from(bytes).toString();
      if (output.includes("shell-resumed")) displayed.resolve();
    },
    async onReceiveFile() {},
    onSendFile: async () => [{ name: "picked.txt", bytes: Buffer.from("selected") }],
    onTransferStateChange(active) {
      states.push(active);
      if (!active) finished.resolve();
    },
  });
  t.after(() => session.close());
  const exit = new Promise((resolve, reject) => {
    child.once("error", reject);
    child.stdin.on("error", reject);
    child.once("close", (code, signal) => code === 0 ? resolve() : reject(new Error(`peer exited: ${signal ?? code}`)));
  });
  await Promise.all([exit, (async () => {
    for await (const bytes of child.stdout) await session.processRemoteOutput(bytes);
  })(), (async () => {
    session.setTerminalColumns(80);
    await session.processTerminalInput("trz\n");
    await finished.promise;
    await session.processTerminalInput("pwd\n");
    await displayed.promise;
  })()]);
  assert.deepEqual(states, [true, false]);
  assert.equal(await readFile(join(dir, "picked.txt"), "utf8"), "selected");
});

for (const [name, bytes] of [
  ["文件 样本.bin", randomBytes(128 * 1024)],
  ["empty.bin", Buffer.alloc(0)],
]) {
  test(`uploads and downloads ${name}`, async () => {
    const dir = await mkdtemp(join(tmpdir(), "trzsz-node-test-"));
    try {
      const input = join(dir, name);
      const output = join(dir, "downloaded.bin");
      await writeFile(input, bytes);
      const { stdout } = await run(process.execPath, [demo, input, output], { timeout: 75000 });
      assert.match(stdout, /Downloaded and verified/);
      assert.deepEqual(await readFile(output), bytes);
    } finally {
      await rm(dir, { recursive: true, force: true });
    }
  });
}
