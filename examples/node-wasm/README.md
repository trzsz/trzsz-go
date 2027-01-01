# Node.js WASM 文件往返示例

Node.js 从磁盘读取文件，通过 WASM 上传给原生 `trz`。示例从临时目录读取对端收到的文件，验证内容后用原生 `tsz` 回传。同一个 WASM 会话收完文件后，示例再次逐字节校验，并保存到指定路径。对端通过本机子进程模拟，协议数据走标准输入和输出；结束后清理对端临时目录。

## 准备

需要 Node.js 22 或以上、PATH 中可执行的 `trz` 和 `tsz`。示例通过 `trzsz-wasm` 加载过滤器。

从仓库根目录安装本地包：

```sh
npm --prefix wasm ci
npm --prefix wasm run build
make wasm-assets
npm --prefix examples/node-wasm install --package-lock=false
```

本地源码依赖需要 TypeScript 生成的 JS 入口和 Go 1.26 生成的 WASM 资源。发布包已包含两者。

## 运行

在仓库根目录执行：

```sh
node examples/node-wasm/roundtrip.mjs README.cn.md ./README.received.md
cmp README.cn.md ./README.received.md
```

也可以在示例目录下运行 `npm start -- <输入文件> <输出文件>`。输出路径的父目录须已存在，已有文件会保留。可以通过环境变量 `TRZ` 和 `TSZ` 指定对端程序的绝对路径。

## 测试

在示例目录下运行 `npm test`。测试执行同一个命令行入口，覆盖带中文和空格的二进制文件名及空文件，并读回下载文件比对内容。

`roundtrip.mjs` 展示了宿主如何调用 `createTrzszFilterSession`，将子进程的标准输出交给 `session.processRemoteOutput(bytes)`，以及如何通过 `onReceiveFile(fileName, fileBytes)` 接收下载内容。示例按文件在内存中缓冲。
