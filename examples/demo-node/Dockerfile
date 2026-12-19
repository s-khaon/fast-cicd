# SPDX-License-Identifier: Apache-2.0
# 演示用 Node 服务镜像；构建不依赖任何第三方包。
FROM node:20-alpine

WORKDIR /app
COPY package.json server.js ./

ENV NODE_ENV=production
USER node
EXPOSE 3000

CMD ["node", "server.js"]
