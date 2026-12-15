# 按应用类型的做法

## 纯静态 + KV

不需要后端，`moe init` 生成的就是这个。`moe.yaml`：

```yaml moe.yaml
name: notes
access: login
static: web
```

页面里用 `/_moe/client.js`（`moe guide data`）。个人数据用 `moe.kv('user')`，共享的用 `moe.kv('app')`。分享链接：往 `app` 作用域写一条随机 key（`crypto.randomUUID()`）的数据，把 key 放进链接；应用设成 `public` 或把分享页写进 `public_paths`。

## Flask 后端（默认推荐）

`moe init <名字> --kind flask` 生成可运行的骨架：`backend/__main__.py`（Flask，`/healthz`、`/api/hello`，监听 `127.0.0.1:$PORT`）、`web/index.html`、`requirements.txt`。依赖默认用服务器上共享的 `.venv`（`run` 里是 `../../../.venv/bin/python`），要换成自己的 venv 看 `moe guide talk` 和 `moe.yaml` 里的注释。要和用户确认选哪种。

### SQLite 和迁移

数据库放 `DATA_DIR`。没有迁移工具，用 `PRAGMA user_version` 自己管；迁移列表只往后追加，不要改已经发布的。失败时整个迁移回滚，版本号不变：

```python
import os
import sqlite3

MIGRATIONS = [
    "CREATE TABLE notes (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL, body TEXT NOT NULL, created_at INTEGER NOT NULL)",
    "CREATE INDEX notes_user ON notes(user_id, created_at)",
]


def connect():
    db = sqlite3.connect(os.path.join(os.environ["DATA_DIR"], "app.sqlite"), timeout=5, isolation_level=None)
    db.execute("PRAGMA journal_mode=WAL")
    version = db.execute("PRAGMA user_version").fetchone()[0]
    for number, sql in enumerate(MIGRATIONS[version:], start=version + 1):
        db.execute("BEGIN IMMEDIATE")  # 开头就拿写锁；表结构和版本号在同一个事务里
        try:
            db.execute(sql)
            db.execute(f"PRAGMA user_version = {number}")
            db.execute("COMMIT")
        except BaseException:
            db.execute("ROLLBACK")
            raise
    return db
```

Flask 是多线程的：每个请求自己 `connect()`（或用 `flask.g`），不要在线程间共用一个连接。查询一律带上当前用户的 ID（`WHERE user_id = ?`）。

### 提醒类功能

把提醒存进表（时间、内容、`sent_at`）；创建时用 `/v1/cron` 建一个一次性任务（`at`）指向发送接口；接口把所有到期且没发过的提醒发出去并写 `sent_at`——这样重复和迟到都无害（`moe guide background`）。

## Socket.IO / WebSocket

共享 `.venv` 里有 Flask-SocketIO。注意三点：

- Flask-SocketIO 在非调试模式下拒绝启动开发服务器，要明确 `allow_unsafe_werkzeug=True`（实测，不加会报错退出）；
- 有 `static` 时，`/socket.io/*` 要写进 `backend_paths`，否则会被当成静态路径；
- 只有一个后端进程，不要指望多进程间广播。

```python
import os

from flask import Flask
from flask_socketio import SocketIO

app = Flask(__name__)
socketio = SocketIO(app)


@socketio.on("hello")
def hello(data):
    socketio.emit("hello", {"echo": data})


if __name__ == "__main__":
    socketio.run(app, host="127.0.0.1", port=int(os.environ["PORT"]), allow_unsafe_werkzeug=True)
```

```yaml moe.yaml
name: chat
access: login
static: web
run: if [ -x ../../../.venv/bin/python ]; then exec ../../../.venv/bin/python -u -m backend; else exec python3 -u -m backend; fi
backend_paths: [/api/*, /socket.io/*]
```

连接建立时（WebSocket 升级请求）网关就写好了 `X-Moe-*` 头，所以服务端知道是谁。

## 用户脚本（在别人的网站里运行）

应用没有页面，只提供登录和 KV，`moe.yaml` 声明脚本所在网站的 `origins`：

```yaml moe.yaml
name: myscript
access: login
origins: [https://chatgpt.com]
```

脚本里 `// @require https://<应用地址>/_moe/client.js`，然后用 `Moe.createClient({baseUrl, sso})`（`moe guide auth` 有完整写法），KV 用 `user` 作用域。页面的 CSP 挡住请求时传 `fetch: Moe.gmFetch(GM_xmlhttpRequest)`。

## 前端框架（Vite、React 等）

构建产物放 `static` 指向的目录，在服务器上构建：

```yaml moe.yaml
name: board
access: login
static: dist
spa: true
build: npm ci && npm run build
dev: npm run dev -- --port $PORT --host 127.0.0.1
```

`dist/` 在 `.gitignore` 里没关系，因为写了 `build`。服务器要有 Node；构建在服务器上跑，依赖安装会花时间，也受服务器网络影响。`dev` 让 `moe dev` 有热更新。

## 其他语言的后端

只要监听 `127.0.0.1:$PORT`、能响应 `health`、收到 SIGTERM 能退出，什么语言都行：

- **Node**：`run: node server.js`，`build: npm ci`。
- **Go、Rust 等编译型**：服务器的架构要对得上（先问管理员；目前是 linux/arm64，需要交叉编译）。编译好的二进制要进部署包：上传时不能被 `.gitignore` 忽略，`run: ./server`；或者服务器上有工具链时用 `build` 编译。
- 日志写标准输出和标准错误即可，平台会收集。
