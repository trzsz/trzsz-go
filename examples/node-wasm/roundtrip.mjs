import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { basename, join } from "node:path";
import { Writable } from "node:stream";
import { createTrzszFilterSession } from "trzsz-wasm";

async function roundTrip(input, output) {
  const name = basename(input);
  const source = await readFile(input);
  let peer;
  let downloaded;
  const uploadCommand = Promise.withResolvers();

  const transport = new Writable({
    write(bytes, _encoding, done) {
      if (peer) {
        peer.stdin.write(bytes, done);
      } else if (bytes.equals(Buffer.from([3]))) {
        // The filter clears the simulated terminal line before sending trz.
        done();
      } else if (bytes.equals(Buffer.from("trz\r"))) {
        uploadCommand.resolve();
        done();
      } else {
        const error = new Error("Expected the WASM filter to run trz");
        uploadCommand.reject(error);
        done(error);
      }
    },
  });
  // The WASM adapter receives write errors through the write callback.
  transport.on("error", () => {});

  const session = await createTrzszFilterSession({
    sendToRemote: bytes => new Promise((resolve, reject) => {
      transport.write(bytes, error => error ? reject(error) : resolve());
    }),
    writeToTerminal() {},
    async onReceiveFile(filename, bytes) {
      assert.equal(filename, name);
      assert.equal(downloaded, undefined, "Expected exactly one downloaded file");
      downloaded = Buffer.from(bytes);
    },
  });
  const remoteDir = await mkdtemp(join(tmpdir(), "trzsz-node-peer-"));
  const remoteFile = join(remoteDir, name);

  async function runPeer(program, path) {
    const child = spawn(program, ["-q", path], {
      cwd: remoteDir,
      stdio: ["pipe", "pipe", "inherit"],
      env: { ...process.env, TMUX: undefined },
      timeout: 30000,
      killSignal: "SIGKILL",
    });
    peer = child;
    const closed = new Promise(resolve => child.once("close", resolve));
    const exit = new Promise((resolve, reject) => {
      child.on("error", reject);
      child.stdin.on("error", error => {
        if (error.code !== "EPIPE") reject(error);
      });
      child.once("close", (code, signal) => {
        if (code === 0) resolve();
        else reject(new Error(`${program} exited with ${signal ?? code}`));
      });
    });
    try {
      await Promise.all([exit, (async () => {
        for await (const bytes of child.stdout) await session.processRemoteOutput(bytes);
      })()]);
    } finally {
      child.kill("SIGKILL");
      await closed;
      peer = undefined;
    }
  }

  try {
    const deadline = setTimeout(() => {
      uploadCommand.reject(new Error("Timed out waiting for the WASM upload command"));
    }, 10000);
    try {
      await Promise.all([
        session.upload([{ name, bytes: source }]),
        uploadCommand.promise.then(() => runPeer(process.env.TRZ || "trz", remoteDir)),
      ]);
    } finally {
      clearTimeout(deadline);
    }

    assert.deepEqual(await readFile(remoteFile), source, "Uploaded file differs from the input");
    console.log(`Uploaded ${name} (${source.length} bytes)`);

    await runPeer(process.env.TSZ || "tsz", remoteFile);
    assert.deepEqual(downloaded, source, "Downloaded file differs from the input");
    await writeFile(output, downloaded, { flag: "wx" });
    console.log(`Downloaded and verified ${output}`);
  } finally {
    session.close();
    transport.destroy();
    await rm(remoteDir, { recursive: true, force: true });
  }
}

const [input, output, ...extra] = process.argv.slice(2);
if (!input || !output || extra.length) {
  console.error("Usage: node roundtrip.mjs <input-file> <output-file>");
  process.exitCode = 2;
} else {
  try {
    await roundTrip(input, output);
  } catch (error) {
    console.error(error);
    process.exitCode = 1;
  }
}
