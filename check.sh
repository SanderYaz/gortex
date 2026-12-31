#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
export LINK_RUN="$RUNNER_TEMP/sqlite-private-cache"
mkdir -p "$LINK_RUN/bin"
base=59dac01f89f492b1c5be22ef3a1e0504fe8f1221
pin=e797a812963c081ce8e070aff2305127fa67bf93
git fetch -q origin +refs/pull/2682/head:refs/remotes/pr/2682
test "$(git rev-parse refs/remotes/pr/2682)" = "$pin"
for side in base trial; do git worktree add -q --detach "$LINK_RUN/$side" "$base"; done
git -C "$LINK_RUN/trial" -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false merge -q --no-ff --no-edit "$pin"
test "$(git -C "$LINK_RUN/trial" rev-parse HEAD^{tree})" = eaefac76e1d52d0c1d149c66a14728461af6286c
for side in base trial; do
  (cd "$LINK_RUN/$side" && go build -trimpath -buildvcs=false -o "$LINK_RUN/bin/$side" ./cmd/gortex/)
done
fixture() {
  local project=$1 repo=$2 pin=$3
  local dest="$LINK_RUN/$project"
  mkdir -p "$dest"
  curl -fsSL --retry 2 "https://codeload.github.com/$repo/tar.gz/$pin" -o "$dest/source.tgz"
  gzip -dc "$dest/source.tgz" > "$dest/source.tar"
  test "$(git get-tar-commit-id < "$dest/source.tar")" = "$pin"
  tar -xf "$dest/source.tar" -C "$dest" --strip-components=1 --exclude='source.tar' --exclude='source.tgz'
  rm "$dest/source.tgz" "$dest/source.tar"
}
printf '%s' 'import os, shutil, subprocess, sys, time, urllib.request

def say(*args):
    print(*args, flush=True)

def cpu(pid):
    """CPU seconds of a process and whether it has running children."""
    if os.path.isdir('"'"'/proc/self'"'"'):
        ticks, kids = 0, False
        for d in os.listdir('"'"'/proc'"'"'):
            if d.isdigit():
                try:
                    s = open(f'"'"'/proc/{d}/stat'"'"').read().rsplit('"'"')'"'"', 1)[1].split()
                except OSError:
                    continue
                if int(d) == pid:
                    ticks = int(s[11]) + int(s[12])
                elif int(s[1]) == pid and s[0] != '"'"'Z'"'"':
                    kids = True
        return ticks / os.sysconf('"'"'SC_CLK_TCK'"'"'), kids
    t = subprocess.run(['"'"'ps'"'"', '"'"'-o'"'"', '"'"'time='"'"', '"'"'-p'"'"', str(pid)], capture_output=True, text=True).stdout.strip().split('"'"':'"'"')
    kids = subprocess.run(['"'"'pgrep'"'"', '"'"'-P'"'"', str(pid)], capture_output=True).returncode == 0
    return (sum(float(x) * 60 ** n for n, x in enumerate(reversed(t))) if t != ['"'"''"'"'] else 0), kids


class Daemon:
    def __init__(self, root, binary, port, trees):
        self.root, self.binary, self.port, self.store, self.repo = root, binary, port, root / '"'"'store.sqlite'"'"', root / os.environ.get('"'"'FOLDER'"'"', '"'"'repo'"'"')
        for d in ('"'"'home'"'"', '"'"'tmp'"'"', self.repo.name):
            (root / d).mkdir(parents=True)
        config_root, drop = str(root / '"'"'home'"'"'), ('"'"'GORTEX_'"'"', '"'"'GIT_'"'"', '"'"'XDG_'"'"', '"'"'GITHUB_'"'"', '"'"'RUNNER_'"'"', '"'"'ACTIONS_'"'"')
        self.env = {k: v for k, v in os.environ.items() if not k.startswith(drop)}
        for name in ('"'"'GOCACHE'"'"', '"'"'GOMODCACHE'"'"', '"'"'GOPATH'"'"'):
            self.env[name] = subprocess.run(['"'"'go'"'"', '"'"'env'"'"', name], capture_output=True, text=True, check=True).stdout.strip()
        self.env.update({k: config_root for k in ('"'"'XDG_CONFIG_HOME'"'"', '"'"'XDG_CACHE_HOME'"'"', '"'"'XDG_DATA_HOME'"'"', '"'"'XDG_RUNTIME_DIR'"'"')})
        self.env.update(TMPDIR=str(root / '"'"'tmp'"'"'), GORTEX_DAEMON_SOCKET=str(root / '"'"'d.sock'"'"'), GORTEX_DAEMON_PIDFILE=str(root / '"'"'d.pid'"'"'),
                        GORTEX_DAEMON_LOGFILE=str(root / '"'"'daemon.log'"'"'), GORTEX_POTION_DOWNLOAD='"'"'0'"'"', GORTEX_GO_TYPES='"'"'1'"'"', GORTEX_DAEMON_HTTP_TOKEN='"'"'trial-only'"'"')
        self.git('"'"'init'"'"', '"'"'-q'"'"', '"'"'-b'"'"', '"'"'start'"'"', '"'"'.'"'"')
        for branch, tree in reversed(trees):  # the first one stays checked out
            for x in self.repo.iterdir():
                if x.name != '"'"'.git'"'"':
                    shutil.rmtree(x) if x.is_dir() else x.unlink()
            shutil.copytree(tree, self.repo, dirs_exist_ok=True)
            self.git('"'"'checkout'"'"', '"'"'-q'"'"', '"'"'-B'"'"', branch)
            self.git('"'"'add'"'"', '"'"'-A'"'"', '"'"'-f'"'"', '"'"'.'"'"')
            self.git('"'"'commit'"'"', '"'"'-qm'"'"', branch)
        self.log = open(root / '"'"'stdout.txt'"'"', '"'"'w'"'"')
        self.p = subprocess.Popen([binary, '"'"'daemon'"'"', '"'"'start'"'"', '"'"'--backend-path'"'"', str(self.store), '"'"'--http-addr'"'"', f'"'"'127.0.0.1:{port}'"'"'],
                                  cwd=root, env=self.env, stdin=subprocess.DEVNULL, stdout=self.log, stderr=subprocess.STDOUT)
        self.wait(lambda: urllib.request.urlopen(urllib.request.Request(f'"'"'http://127.0.0.1:{port}/v1/health'"'"', headers={'"'"'Authorization'"'"': '"'"'Bearer trial-only'"'"'}), timeout=5).status == 200, '"'"'the daemon did not answer'"'"')
        self.track_start = time.monotonic()
        self.wait(lambda: subprocess.run([binary, '"'"'track'"'"', '"'"'--loading-wait'"'"', '"'"'30m'"'"', str(self.repo)], cwd=self.repo, env=self.env,
                                         stdout=subprocess.DEVNULL, stderr=self.log).returncode == 0, '"'"'the repository could not be tracked'"'"')
        self.track_seconds = time.monotonic() - self.track_start
        self.settle(15)

    def fail(self, why):
        self.log.flush()
        say(why, '"'"'\n'"'"'.join((self.root / '"'"'stdout.txt'"'"').read_text(errors='"'"'replace'"'"').split('"'"'\n'"'"')[-25:]))
        self.p.poll() is None and self.p.kill()
        sys.exit(1)

    def wait(self, ready, failed, limit=600):
        start = time.time()
        while time.time() - start < limit and self.p.poll() is None:
            try:
                if ready():
                    return
            except OSError:
                pass
            time.sleep(1)
        self.fail(failed)

    def git(self, *a):
        own = ['"'"'-c'"'"', '"'"'user.name=t'"'"', '"'"'-c'"'"', '"'"'user.email=t@example.invalid'"'"', '"'"'-c'"'"', '"'"'core.autocrlf=false'"'"', '"'"'-c'"'"', '"'"'gc.auto=0'"'"', '"'"'-c'"'"', '"'"'maintenance.auto=false'"'"']
        subprocess.run(['"'"'git'"'"', *own, *a], cwd=self.repo, env=self.env, check=True, stdout=subprocess.DEVNULL)

    def settle(self, seconds, limit=1800):
        """Waits until the daemon has no child process and uses less than a fifth of one CPU for that long."""
        time.sleep(4)
        start = began = time.time()
        used, _ = cpu(self.p.pid)
        while time.time() - began < seconds:
            time.sleep(1)
            now, kids = cpu(self.p.pid)
            if now - used > .2 or kids:
                began = time.time()
            used = now
            if self.p.poll() is not None or time.time() - start > limit:
                self.fail('"'"'the daemon stopped or never went idle'"'"')

    def put(self, tree, name):
        """Writes one file of a tree in one step, or removes it."""
        source, target = tree / name, self.repo / name
        if source.exists():
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(source, self.root / '"'"'tmp'"'"' / '"'"'next'"'"')
            os.replace(self.root / '"'"'tmp'"'"' / '"'"'next'"'"', target)
        elif target.exists():
            target.unlink()

    def stop(self):
        if self.p.poll() is None:
            subprocess.run([self.binary, '"'"'daemon'"'"', '"'"'stop'"'"'], cwd=self.repo, env=self.env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            try:
                self.p.wait(300)
            except subprocess.TimeoutExpired:
                self.p.kill()
        self.log.close()

' >"$LINK_RUN/portable_links.py"
printf '%s' 'from datetime import datetime, timedelta, timezone
from pathlib import Path
import json, math, os, queue, shutil, subprocess, sys, threading, time

class Mcp:
    def __init__(self, cwd, exe, scope, errors):
        self.err = open(errors / f'"'"'mcp-{time.monotonic_ns()}.err'"'"', '"'"'wb'"'"')
        self.p = subprocess.Popen([str(exe), '"'"'mcp'"'"', '"'"'--proxy'"'"'], cwd=cwd, env={**scope, '"'"'GORTEX_TOOLS'"'"': '"'"'full'"'"'}, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=self.err,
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



' >"$LINK_RUN/mcp_client.py"
printf '%s' '
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
import hashlib
import json
import math
import os
import shutil
import sqlite3
import subprocess
import sys
import threading
import time
import urllib.request

sys.path.insert(0, str(Path(__file__).parent))
from portable_links import Daemon, cpu
from mcp_client import Mcp

root = Path(os.environ["LINK_RUN"])
d = Daemon(root / "bench", str(root / "bin" / "base"), 29671, [("main", root / "gortex-src")])
d.stop()
seed = root / "seed"
seed.mkdir()
for file in d.root.glob("store.sqlite*"):
    shutil.copy2(file, seed / file.name)

uri = (seed / "store.sqlite").resolve().as_uri() + "?mode=ro"
with sqlite3.connect(uri, uri=True) as db:
    rows = db.execute("""SELECT f.text, t.text FROM edges e
        JOIN symbol_ids f ON f.key=e.from_key JOIN symbol_ids t ON t.key=e.to_key
        WHERE e.kind='"'"'calls'"'"' AND e.view_gen=0 AND f.text LIKE '"'"'repo/internal/%.go::%'"'"'
             AND t.text LIKE '"'"'repo/internal/%.go::%'"'"'
        GROUP BY f.text, t.text ORDER BY t.text, f.text""").fetchall()
targets = {}
for caller, callee in rows:
    targets.setdefault(callee, set()).add(caller)
symbols = [name for name, calls in targets.items() if 3 <= len(calls) <= 35]
assert len(symbols) > 160, len(symbols)
sample = [symbols[i*len(symbols)//144] for i in range(144)]
print("TRACE", len(sample), "qualified symbol targets", hashlib.sha256("\n".join(sample).encode()).hexdigest(), flush=True)


def open_arm(side):
    for file in d.root.glob("store.sqlite*"):
        file.unlink()
    for file in seed.iterdir():
        shutil.copy2(file, d.root / file.name)
    d.binary = str(root / "bin" / side)
    d.log = open(d.root / "stdout.txt", "a")
    d.p = subprocess.Popen([d.binary, "daemon", "start", "--backend-path", str(d.store),
                             "--http-addr", "127.0.0.1:29671"], cwd=d.root, env=d.env,
                            stdin=subprocess.DEVNULL, stdout=d.log, stderr=subprocess.STDOUT)
    url = urllib.request.Request("http://127.0.0.1:29671/v1/health", headers={"Authorization": "Bearer trial-only"})
    d.wait(lambda: urllib.request.urlopen(url, timeout=5).status == 200, "daemon did not reopen")
    d.settle(15)


def rss():
    status = Path(f"/proc/{d.p.pid}/status").read_text().splitlines()
    return next(int(line.split()[1]) for line in status if line.startswith("VmRSS:")) / 1024


def call(client, key):
    error, reply = client.tool("get_callers", {"id": key, "format": "json", "max_bytes": 0}, timeout=30)
    assert not error, (key, reply[:500])
    links = {(row["from"], row["to"]) for row in json.loads(reply).get("edges", [])
             if row.get("to") == key and row.get("from") in targets[key]}
    assert links, (key, reply[:400])
    return links


def workload(pool, count, queries, phase):
    go = threading.Event()
    stop = threading.Event()
    timings, snapshots, edge_sets = [], [], set()

    def sample_rss():
        while not stop.is_set():
            snapshots.append(rss())
            stop.wait(0.10)

    def send(client_no):
        client = clients[client_no]
        go.wait()
        local = []
        visible = set()
        for i in range(client_no, queries, count):
            key = sample[(i*131 + phase*17) % len(sample)]
            started = time.monotonic()
            visible.update(call(client, key))
            local.append(time.monotonic() - started)
        return local, visible

    processes = [pool.submit(send, i) for i in range(count)]
    before = rss()
    cpu_start = cpu(d.p.pid)[0]
    tracker = threading.Thread(target=sample_rss)
    tracker.start()
    start = time.monotonic()
    go.set()
    try:
        for thread in processes:
            seconds, edges = thread.result()
            timings.extend(seconds)
            edge_sets.update(edges)
        elapsed = time.monotonic() - start
    finally:
        stop.set()
        tracker.join()
    assert len(timings) == queries
    result = {
        "calls": queries,
        "wall_seconds": elapsed,
        "daemon_cpu_seconds": cpu(d.p.pid)[0] - cpu_start,
        "p95_request_ms": sorted(timings)[math.ceil(.95 * queries)-1]*1000,
        "start_rss_mib": before,
        "peak_rss_mib": max([before, rss(), *snapshots]),
        "verified_edges": len(edge_sets),
        "edge_digest": hashlib.sha256(repr(sorted(edge_sets)).encode()).hexdigest(),
    }
    return result


clients = []
for pair, order in enumerate((("base","trial"), ("trial","base")), 1):
    paired = {}
    for side in order:
        open_arm(side)
        try:
            clients = []
            for _ in range(32):
                clients.append(Mcp(d.repo, d.binary, d.env, d.root))
            with ThreadPoolExecutor(max_workers=32) as pool:
                baseline = workload(pool, 1, 144, 0)
                print("WARM", pair, side, json.dumps(baseline, sort_keys=True), flush=True)
                arms = (("single", 1, 600), ("eight", 8, 1200), ("thirtytwo", 32, 1600), ("single-after-burst", 1, 600))
                paired[side] = {}
                for phase, (name, count, queries) in enumerate(arms, 1):
                    response = workload(pool, count, queries, phase)
                    paired[side][name] = response
                    print("SAMPLE", pair, side, name, json.dumps(response, sort_keys=True), flush=True)
        finally:
            for client in clients:
                client.close()
            d.stop()
    for name in paired["base"]:
        before, after = paired["base"][name], paired["trial"][name]
        assert before["edge_digest"] == after["edge_digest"], (pair, name, before, after)
        print("PAIR", pair, name, json.dumps({key: round(after[key]/before[key],4)
              for key in ("wall_seconds", "daemon_cpu_seconds", "p95_request_ms", "peak_rss_mib")}, sort_keys=True), flush=True)
print("RESULT all 1/8/32 read controls had matching expected graph edges", flush=True)
' >"$LINK_RUN/read_workload.py"
project=gortex-src
fixture "$project" zzet/gortex 59dac01f89f492b1c5be22ef3a1e0504fe8f1221
(cd "$LINK_RUN/$project" && go list -trimpath -buildvcs=false -deps -export ./... > "$LINK_RUN/exported.txt")
python3 -I "$LINK_RUN/read_workload.py"
