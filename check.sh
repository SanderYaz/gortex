#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
root="$RUNNER_TEMP/strict-probe"
mkdir -p "$root"
base=39ee5ecfaed91200dd9fc1113c1b347d1ccded24
pin=a161e7e349ba5d3f73c6846ed310281aff212a81
git fetch -q origin +refs/pull/3601/head:refs/remotes/pr/3601
test "$(git rev-parse refs/remotes/pr/3601)" = "$pin"
git worktree add -q --detach "$root/pr" "$base"
git -C "$root/pr" -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false merge -q --no-ff --no-edit "$pin"
test "$(git -C "$root/pr" rev-parse HEAD^{tree})" = 3b9788afa98ff7c5835b74d225c9c96bf57621cc
(cd "$root/pr" && go build -trimpath -buildvcs=false -o "$root/gortex-pr" ./cmd/gortex/)
git -c core.autocrlf=false clone -q --depth 1 --branch v1.82.0 https://github.com/grpc/grpc-go "$root/grpc"
test "$(git -C "$root/grpc" rev-parse HEAD)" = bd239854f0ab7f1ee63457d47f7c1d2675e1f736
(cd "$root/grpc"
 printf 'package grpc\n\nfunc communityGateTarget() {}\n' >community_relation_target.go
 printf 'package grpc\n\nfunc communityGateCaller0000() { communityGateTarget() }\n' >community_relation_caller.go
 git add community_relation_target.go community_relation_caller.go
 git -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false commit -qm 'Add strict relation test fixture'
)

printf '%s' 'from datetime import datetime, timedelta, timezone
from pathlib import Path
import json, math, os, queue, shutil, subprocess, sys, threading, time

class Mcp:
    def __init__(self, cwd, exe, scope, errors):
        self.err = open(errors / f'"'"'mcp-{time.monotonic_ns()}.err'"'"', '"'"'wb'"'"')
        self.p = subprocess.Popen([str(exe), '"'"'mcp'"'"', '"'"'--proxy'"'"'], cwd=cwd, env={**scope, '"'"'GORTEX_TOOLS'"'"': '"'"'facade-v1'"'"'}, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=self.err,
                                  encoding='"'"'utf-8'"'"', errors='"'"'replace'"'"', bufsize=1)
        self.n, self.got = 0, queue.Queue()
        threading.Thread(target=self.read, daemon=True).start()
        self.ask('"'"'initialize'"'"', {'"'"'protocolVersion'"'"': '"'"'2025-06-18'"'"', '"'"'capabilities'"'"': {}, '"'"'clientInfo'"'"': {'"'"'name'"'"': '"'"'gate-test'"'"', '"'"'version'"'"': '"'"'1.0'"'"'}})
        self.send({'"'"'jsonrpc'"'"': '"'"'2.0'"'"', '"'"'method'"'"': '"'"'notifications/initialized'"'"'})

    def read(self):
        for line in self.p.stdout:
            try:
                m = json.loads(line)
            except ValueError:
                continue
            if isinstance(m, dict) and '"'"'method'"'"' not in m:
                self.got.put(m)

    def send(self, o):
        self.p.stdin.write(json.dumps(o) + '"'"'\n'"'"')
        self.p.stdin.flush()

    def ask(self, method, params, timeout=90):
        self.n += 1
        self.send({'"'"'jsonrpc'"'"': '"'"'2.0'"'"', '"'"'id'"'"': self.n, '"'"'method'"'"': method, '"'"'params'"'"': params})
        end = time.time() + timeout
        while time.time() < end:
            try:
                m = self.got.get(timeout=1)
            except queue.Empty:
                if self.p.poll() is not None:
                    break
                continue
            if m.get('"'"'id'"'"') == self.n:
                return m
        return {'"'"'error'"'"': {'"'"'message'"'"': '"'"'no answer in time'"'"', '"'"'exit'"'"': self.p.poll()}}

    def tool(self, name, args, timeout=90, require_fresh_receipt=False):
        m = self.ask('"'"'tools/call'"'"', {'"'"'name'"'"': name, '"'"'arguments'"'"': args}, timeout)
        if '"'"'error'"'"' in m:
            return True, json.dumps(m['"'"'error'"'"'])
        r = m.get('"'"'result'"'"', {})
        t = '"'"'\n'"'"'.join(c.get('"'"'text'"'"', '"'"''"'"') for c in r.get('"'"'content'"'"', []) if c.get('"'"'type'"'"') == '"'"'text'"'"')
        if require_fresh_receipt and not r.get('"'"'isError'"'"'):
            parsed = r.get('"'"'structuredContent'"'"', {})
            if t:
                try:
                    parsed = json.loads(t)
                except ValueError:
                    pass
            fresh = r.get('"'"'_meta'"'"', {}).get('"'"'freshness'"'"', {}) or parsed.get('"'"'freshness'"'"', {})
            if fresh.get('"'"'fresh'"'"') is not True:
                return True, '"'"'freshness receipt not current: '"'"' + json.dumps(fresh)
        return bool(r.get('"'"'isError'"'"')), t or json.dumps(r.get('"'"'structuredContent'"'"', r))

    def close(self):
        try:
            self.p.stdin.close()
            self.p.wait(10)
        except Exception:
            self.p.kill()
        self.err.close()



ROOT = Path(sys.argv[1])
WIN = os.name == '"'"'nt'"'"'
EXT = '"'"'.exe'"'"' if WIN else '"'"''"'"'
SOURCE_PIN = '"'"'bd239854f0ab7f1ee63457d47f7c1d2675e1f736'"'"'
TARGET = '"'"'grpc/community_relation_target.go::communityGateTarget'"'"'
CALLER = '"'"'community_relation_caller.go'"'"'


def run(args, cwd, scope, timeout):
    p = subprocess.run(args, cwd=cwd, env=scope, text=True, capture_output=True, timeout=timeout, errors='"'"'replace'"'"')
    if p.returncode:
        raise RuntimeError(f'"'"'{args[1:3]} at {cwd.name}: {p.stdout[-800:]} {p.stderr[-800:]}'"'"')
    return p.stdout.strip()


def row(client, strict=False, view=None):
    options = {}
    if strict:
        deadline = (datetime.now(timezone.utc) + timedelta(seconds=8)).isoformat()
        options = dict(require_exact=True, require_fresh=True, freshness_scope='"'"'relations'"'"', wait_deadline=deadline)
    args=dict(operation='"'"'impact'"'"',target={'"'"'symbol'"'"':TARGET},options=options,output={'"'"'format'"'"':'"'"'json'"'"'})
    if view: args['"'"'view'"'"']=view
    reply=client.ask('"'"'tools/call'"'"',{'"'"'name'"'"':'"'"'change'"'"','"'"'arguments'"'"':args},timeout=15)
    result = reply.get('"'"'result'"'"', {})
    if '"'"'error'"'"' in reply or result.get('"'"'isError'"'"'):
        return None, reply
    message = '"'"''"'"'.join(c.get('"'"'text'"'"', '"'"''"'"') for c in result.get('"'"'content'"'"', []))
    data = result.get('"'"'structuredContent'"'"') or json.loads(message)
    if strict:
        meta = result.get('"'"'_meta'"'"', {}).get('"'"'freshness'"'"', {})
        body = data.get('"'"'freshness'"'"', {})
        for receipt in (meta, body):
            assert all(receipt.get(k) == v for k,v in dict(exact=True,fresh=True,freshness_scope='"'"'relations'"'"').items()), receipt
    return data, reply


def valid(data, n):
    content = json.dumps(data)
    return data is not None and data.get('"'"'total_affected'"'"') == 1 and f'"'"'{CALLER}::communityGateCaller{n:04d}'"'"' in content


def await_caller(client, n, seconds=15):
    deadline = time.monotonic() + seconds
    data = None
    while time.monotonic() < deadline:
        data, _ = row(client)
        if valid(data, n):
            return
        time.sleep(0.005)
    raise AssertionError(f'"'"'caller {n} missing: {str(data)[:800]}'"'"')


def line(n):
    return f'"'"'func communityGateCaller{n:04d}() {{ communityGateTarget() }}'"'"'




repo=ROOT/'"'"'grpc'"'"'
conf=ROOT/'"'"'config'"'"'
profile=conf/'"'"'gortex'"'"'
profile.mkdir(parents=True)
watch='"'"'watch:\n  enabled: true\n  paths: ["."]\n  debounce_ms: 150\n'"'"'
(profile/'"'"'config.yaml'"'"').write_text(watch)
(repo/'"'"'.gortex.yaml'"'"').write_text(watch)
exe=ROOT/f'"'"'gortex-pr{EXT}'"'"'
scope={k:v for k,v in os.environ.items() if not k.upper().startswith(('"'"'GORTEX_'"'"','"'"'XDG_'"'"','"'"'GITHUB_'"'"','"'"'ACTIONS_'"'"','"'"'RUNNER_'"'"'))}
scope.update({k:str(conf) for k in ('"'"'XDG_CONFIG_HOME'"'"','"'"'XDG_CACHE_HOME'"'"','"'"'XDG_DATA_HOME'"'"','"'"'XDG_RUNTIME_DIR'"'"','"'"'USERPROFILE'"'"','"'"'APPDATA'"'"','"'"'LOCALAPPDATA'"'"')})
scope.update(GORTEX_DAEMON_PIDFILE=str(ROOT/'"'"'d.pid'"'"'),GORTEX_DAEMON_SOCKET=str(ROOT/'"'"'d.sock'"'"'),GORTEX_DAEMON_LOGFILE=str(ROOT/'"'"'daemon.log'"'"'),GORTEX_POTION_DOWNLOAD='"'"'0'"'"')

def cli(*args,timeout=60):
    return run([exe,*args],repo,scope,timeout)

def walk(obj):
    if isinstance(obj,dict):
        yield obj
        for v in obj.values(): yield from walk(v)
    elif isinstance(obj,list):
        for v in obj: yield from walk(v)

def data(text): return json.loads(text[text.index('"'"'{'"'"'):])

cli('"'"'daemon'"'"','"'"'start'"'"','"'"'--detach'"'"',timeout=120)
client=None
try:
    print(cli('"'"'track'"'"','"'"'--loading-wait'"'"','"'"'5m'"'"',str(repo),timeout=360),flush=True)
    cli('"'"'daemon'"'"','"'"'stop'"'"',timeout=180)
    cli('"'"'daemon'"'"','"'"'start'"'"','"'"'--detach'"'"',timeout=120)
    client=Mcp(repo,exe,scope,ROOT)
    await_caller(client,0,45)
    state=data(cli('"'"'daemon'"'"','"'"'status'"'"','"'"'--format'"'"','"'"'json'"'"'))
    print('"'"'DAEMON STATUS'"'"',json.dumps({k:state.get(k) for k in ('"'"'ready'"'"','"'"'enrichment_complete'"'"','"'"'watchers'"'"','"'"'watching'"'"','"'"'repos'"'"','"'"'repo_watch'"'"','"'"'repo_watchers'"'"','"'"'view_state'"'"')})[:4500],flush=True)
    print('"'"'STATUS FIELDS'"'"',sorted(state),flush=True)
    families=data(cli('"'"'repos'"'"','"'"'families'"'"','"'"'--format'"'"','"'"'json'"'"'))
    print('"'"'CHECKOUTS'"'"',json.dumps(families)[:5000],flush=True)
    ids=list(dict.fromkeys(x.get('"'"'graph_id'"'"') for x in walk(families) if x.get('"'"'graph_id'"'"')))
    receipts=[]
    for key,view in [('"'"'cwd'"'"',None)]+[(s,{'"'"'kind'"'"':'"'"'base'"'"','"'"'graph_id'"'"':s}) for s in ids]:
        graph, reply=row(client,True,view)
        print('"'"'CHECK'"'"',key,str(reply)[:4000],flush=True)
        if valid(graph,0): receipts.append((key,view))
    assert receipts, '"'"'no strict exact/fresh relation result from candidate'"'"'
    err, body=client.tool('"'"'edit'"'"',{'"'"'operation'"'"':'"'"'file'"'"','"'"'target'"'"':{'"'"'file'"'"':str(repo/CALLER)},'"'"'match'"'"':line(0),'"'"'replacement'"'"':line(1)})
    assert not err,body
    for key,view in receipts:
        graph, reply=row(client,True,view)
        assert valid(graph,1), (key,reply)
        print('"'"'RESULT'"'"',key,'"'"'exact and fresh before and after the save'"'"',flush=True)
finally:
    if client: client.close()
    cli('"'"'daemon'"'"','"'"'stop'"'"',timeout=180)
' >"$root/probe.py"
python3 -I "$root/probe.py" "$root"
