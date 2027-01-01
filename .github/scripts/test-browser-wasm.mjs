// Run in a temporary Vite consumer with the packed npm archive installed.
import assert from "node:assert/strict";
import { writeFile } from "node:fs/promises";
import { chromium } from "playwright";
import { build, preview } from "vite";

await writeFile("index.html", `<script type="module">
  import { createTrzszFilterSession } from "trzsz-wasm";
  window.createSession = createTrzszFilterSession;
</script>`);
await build();
const server = await preview({ preview: { host: "127.0.0.1", port: 0 } });
try {
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage();
    await page.goto(server.resolvedUrls.local[0]);
    const output = await page.evaluate(async () => {
      const written = Promise.withResolvers();
      const session = await window.createSession({
        sendToRemote: bytes => written.resolve(Array.from(bytes)),
        writeToTerminal() {},
        onReceiveFile() {},
        onError: written.reject,
      });
      try {
        await session.processTerminalInput("A");
        return await written.promise;
      } finally {
        session.close();
      }
    });
    assert.deepEqual(output, [65]);
  } finally {
    await browser.close();
  }
} finally {
  await new Promise(resolve => server.httpServer.close(resolve));
}
