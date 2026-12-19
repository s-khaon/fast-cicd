// SPDX-License-Identifier: Apache-2.0
// 演示用 Node 服务：零第三方依赖，便于在受限网络下构建。
const http = require("node:http");

const port = Number(process.env.PORT || 3000);
const appVersion = process.env.APP_VERSION || "dev";
const greeting = process.env.GREETING || "hello from fast-cicd demo-node";

const server = http.createServer((req, res) => {
  if (req.url === "/healthz") {
    res.writeHead(200, { "Content-Type": "text/plain" });
    res.end("ok");
    return;
  }
  res.writeHead(200, { "Content-Type": "application/json; charset=utf-8" });
  res.end(
    JSON.stringify({
      app: "demo-node",
      version: appVersion,
      greeting,
      path: req.url,
    })
  );
});

server.listen(port, () => {
  console.log(`demo-node listening on :${port} version=${appVersion}`);
});
