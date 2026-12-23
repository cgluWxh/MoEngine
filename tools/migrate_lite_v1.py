#!/usr/bin/env python3
"""One-off converter for the two Linux Lite databases predating the resource catalog.

Offline snapshots only. Default: validate a conversion in memory. Never install a DB.
"""
import argparse
import base64
from contextlib import closing
import hashlib
import json
import os
from pathlib import Path
import posixpath
import re
import secrets
import sqlite3
import tempfile


SCHEMA = Path(__file__).resolve().parents[1] / 'core/internal/lite/schema.go'
COPY = {
    'metadata': 'owner,key,value',
    'drafts': 'owner,id,rev,body',
    'workspace_sessions': 'session,workspace,kind,cwd,title,created',
    'chat_attachments': 'cid,session,path,size,created',
    'ask_receipts': 'cid,session,created',
}
EMPTY = {'reuse_refs', 'pending_forks', 'topic_bindings'}
OLD = set(COPY) | EMPTY | {'workspaces', 'workspace_resources', 'presentation_intents', 'text_intents'}


def require(condition, reason):
    if not condition:
        raise ValueError(reason)


def scalar(db, sql, *args):
    row = db.execute(sql, args).fetchone()
    require(row is not None, '缺少预期的关联记录')
    return row[0]


def check(db):
    require(db.execute('PRAGMA integrity_check').fetchall() == [('ok',)], '数据库完整性检查失败')
    require(not db.execute('PRAGMA foreign_key_check').fetchall(), '发现外键错误')


def source_schema(old):
    require(scalar(old, 'PRAGMA user_version') == 0, '仅支持未版本化的旧库')
    tables = {r[0] for r in old.execute("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'")}
    require(tables in (OLD, OLD | {'file_openers'}), '不是已盘点的旧版表结构，请重新检查')
    require(not scalar(old, 'SELECT count(*) FROM metadata WHERE owner<>1'), '存在其他用户的数据')
    check(old)
    for table in EMPTY:
        require(not scalar(old, 'SELECT count(*) FROM ' + table), f'{table} 已有数据，需另行确认')
    return tables


def path_key(path):
    require(path.startswith('/') and posixpath.normpath(path) == path, '不是规范的 Linux 绝对路径')
    return path


def site_hash(name, directory):
    return 'm-' + hashlib.sha256((name + '\0' + directory).encode()).hexdigest()[:24]


def token():
    return base64.b32encode(secrets.token_bytes(16)).decode().rstrip('=')


def copy_projects(out):
    row = out.execute("SELECT value FROM metadata WHERE owner=1 AND key='projects'").fetchone()
    require(row is not None, '缺少项目登记记录')
    projects = json.loads(row[0])
    locators = {}
    for name, p in projects.items():
        require(name == p['name'], '项目登记名不一致')
        directory = path_key(p['dir'])
        project = p.get('stable') or site_hash(name, directory)
        key = ('file', path_key(p['file'])) if p.get('file') else ('app', project)
        require(key not in locators.values(), '多份登记指向同一源码')
        require(project not in locators, '项目 ID 冲突')
        locators[project] = key
        if not p.get('registration'):
            p['registration'] = token()
        resource(out, key)
    out.execute("UPDATE metadata SET value=? WHERE owner=1 AND key='projects'", (json.dumps(projects, ensure_ascii=False),))
    return projects, locators


def resource(out, key):
    out.execute('INSERT INTO node_resources(id,kind,locator) VALUES(?,?,?) ON CONFLICT(kind,locator) DO NOTHING', ('res_' + token(), *key))
    return scalar(out, 'SELECT id FROM node_resources WHERE kind=? AND locator=?', *key)


def copy_works(old, out):
    scopes = {}
    # Early file discussions used a reserved scope, not the founding session ID.
    for scope, origin, title, cwd in old.execute('SELECT id,origin,title,cwd FROM workspaces'):
        created = scalar(old, 'SELECT created FROM workspace_sessions WHERE workspace=? AND session=?', scope, origin)
        out.execute('INSERT INTO workspaces VALUES(?,?,?,?)', (origin, title, cwd, created))
        scopes[scope] = origin
    return scopes


def resolve_scope(old, out, scopes, scope):
    if scope in scopes:
        return scopes[scope]
    # Consider all presentations, not just the last opener. A picker-only scope
    # is not a conversation. Never infer membership from a draft by itself.
    origins = old.execute('''SELECT DISTINCT i.origin FROM presentation_intents i
        JOIN workspace_resources r ON r.id=i.resource WHERE r.scope=? AND i.origin<>'' ''', (scope,)).fetchall()
    if not origins:
        scopes[scope] = None
        return None
    require(origins == [(scope,)], '隐式工作存在歧义，拒绝猜测归属')
    row = old.execute('SELECT body FROM drafts WHERE owner=1 AND id=?', (scope,)).fetchone()
    require(row is not None, '隐式工作缺少原始目录')
    cwd = path_key(json.loads(row[0])['cwd'])
    created = scalar(old, 'SELECT min(created) FROM presentation_intents WHERE origin=?', scope)
    out.execute('INSERT INTO workspaces VALUES(?,?,?,?)', (scope, posixpath.basename(cwd) or cwd, cwd, created))
    out.execute('INSERT INTO workspace_sessions VALUES(?,?,?,?,?,?)', (scope, scope, 'general', cwd, '', created))
    scopes[scope] = scope
    return scope


def convert(old, out):
    tables = source_schema(old)
    # Use the exact DDL of the binary being built, never a second schema copy.
    go = SCHEMA.read_text(encoding='utf-8')
    ddl = re.search(r'(?s)const schema = `([^`]+)`', go)
    require(ddl and re.search(r'(?m)^const schemaVersion = 1$', go), '目标不再是预期的 schema v1')
    out.executescript('PRAGMA foreign_keys=ON; BEGIN;\n' + ddl[1])
    scopes = copy_works(old, out)
    for table, fields in COPY.items():
        marks = ','.join('?' for _ in fields.split(','))
        rows = old.execute(f'SELECT {fields} FROM {table}')
        if table == 'workspace_sessions':
            rows = [(s, scopes[w], *rest) for s, w, *rest in rows]
        out.executemany(f'INSERT INTO {table}({fields}) VALUES({marks})', rows)
    projects, locators = copy_projects(out)
    for usage, scope, asset, project, data, root, name, title, file in old.execute(
            'SELECT id,scope,asset,project,data_id,root,name,title,markdown FROM workspace_resources'):
        work = resolve_scope(old, out, scopes, scope)
        path_key(root)
        if file:
            require(not project and not data and name and not name.startswith('/') and '..' not in name.split('/'), '文件使用记录异常')
            key = ('file', path_key(posixpath.join(root, name)))
        else:
            require(work and project in locators and name in projects and data, '应用失去工作或项目登记')
            p = projects[name]
            require(project == (p.get('stable') or site_hash(name, p['dir'])), '项目名与 ID 不匹配')
            require(asset == (data if root == p['dir'] else site_hash(data, root)), '实际数据路由与登记不匹配')
            key = locators[project]
        out.execute('INSERT INTO workspace_resources VALUES(?,?,?,?,?,?,?,?,?)',
                    (usage, resource(out, key), work, asset, project, data, root, name, title))
    text = {r[0] for r in old.execute('SELECT id FROM text_intents')}
    custom = dict(old.execute('SELECT intent,app FROM file_openers')) if 'file_openers' in tables else {}
    require(custom.keys() <= text, '打开器记录缺少文本展示')
    for seq, ident, usage, origin, refresh, created in old.execute(
            'SELECT seq,id,resource,origin,refresh,created FROM presentation_intents ORDER BY seq'):
        opener = custom.get(ident, 'text-editor' if ident in text else '')
        text.discard(ident)
        out.execute('INSERT INTO presentation_intents VALUES(?,?,?,?,?,?,?)',
                    (seq, ident, usage, origin, opener, refresh, created))
    require(not text, '存在孤立的文本打开记录')
    require(not scalar(out, '''SELECT count(*) FROM presentation_intents i JOIN workspace_resources r ON r.id=i.usage
        WHERE i.origin<>'' AND NOT EXISTS(SELECT 1 FROM workspace_sessions s WHERE s.workspace=r.scope AND s.session=i.origin)'''), '展示来源与工作归属不一致')
    require(not scalar(out, 'SELECT count(*) FROM workspace_resources r WHERE NOT EXISTS(SELECT 1 FROM presentation_intents i WHERE i.usage=r.id)'), '有使用记录缺少展示')
    out.execute('PRAGMA user_version=1')
    check(out)
    out.commit()
    for t in ['workspaces', 'workspace_sessions', 'workspace_resources', 'presentation_intents', 'drafts']:
        print(f'{t}: {scalar(old, "SELECT count(*) FROM " + t)} -> {scalar(out, "SELECT count(*) FROM " + t)}')
    print('resources:', scalar(out, 'SELECT count(*) FROM node_resources'), 'independent:',
          scalar(out, 'SELECT count(*) FROM workspace_resources WHERE scope IS NULL'))


def offline(path):
    require(not any(Path(str(path) + s).exists() for s in ('-wal', '-shm', '-journal')), '有 SQLite 旁文件；请使用一致的离线备份，不要手动删 WAL')
    st = path.stat()
    return st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns


def run(source, output):
    src = source.resolve(strict=True)
    if output:
        require(not output.exists() and not output.is_symlink(), '输出必须是新文件')
        require(output.name != 'lite.db' and not output.name.endswith(('-wal', '-shm', '-journal')), '请输出到独立的暂存文件，不能直接安装')
        offline_output = output.resolve()
        require(not any(Path(str(offline_output) + s).exists() for s in ('-wal', '-shm', '-journal')), '暂存目标已有 SQLite 旁文件')
    stamp = offline(src)
    with closing(sqlite3.connect(src.as_uri() + '?mode=ro&immutable=1', uri=True)) as old, closing(sqlite3.connect(':memory:')) as out:
        convert(old, out)
        require(offline(src) == stamp, '源库发生变化，请重新取离线备份')
        if output:
            with tempfile.TemporaryDirectory(dir=output.parent) as directory:
                tmp = Path(directory) / 'result.db'
                tmp.touch(mode=0o600)
                with closing(sqlite3.connect(tmp)) as disk:
                    out.backup(disk)
                    check(disk)
                os.link(tmp, output)  # atomic, refuses existing destinations
    print('已生成新库，未安装。' if output else '试转换通过，未写入文件。')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('source', type=Path, help='旧版 lite.db 的离线快照')
    parser.add_argument('--output', type=Path, help='新文件；省略时只试转换')
    args = parser.parse_args()
    try:
        run(args.source, args.output)
    except (OSError, sqlite3.Error, ValueError, LookupError, TypeError) as exc:
        parser.exit(1, f'转换停止：{exc}\n')
