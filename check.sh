#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
export LINK_RUN="$RUNNER_TEMP/importer-name-reach"
mkdir -p "$LINK_RUN/bin"
base=756454fbf62bdc03551beb7bcf9c8ca21a2cae88
pin=9ae5f86e7e1dc87e879caff245b5ad5005220bb5
git fetch -q origin +refs/pull/3645/head:refs/remotes/pr/3645
test "$(git rev-parse refs/remotes/pr/3645)" = "$pin"
for side in base trial; do git worktree add -q --detach "$LINK_RUN/$side" "$base"; done
git -C "$LINK_RUN/trial" -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false merge -q --no-ff --no-edit "$pin"
test "$(git -C "$LINK_RUN/trial" rev-parse HEAD^{tree})" = 7c299c770562822eb19b89662d9ea7824e84ff0f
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
        self.wait(lambda: subprocess.run([binary, '"'"'track'"'"', '"'"'--loading-wait'"'"', '"'"'30m'"'"', str(self.repo)], cwd=self.repo, env=self.env,
                                         stdout=subprocess.DEVNULL, stderr=self.log).returncode == 0, '"'"'the repository could not be tracked'"'"')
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
printf '%s' 'from pathlib import Path
import json, os, subprocess, sys, time, urllib.request
sys.path.insert(0,str(Path(__file__).parent))
from portable_links import Daemon
from mcp_client import Mcp

root=Path(os.environ['"'"'LINK_RUN'"'"'])
name=sys.argv[1]
src=root/name
package='"'"'community_review'"'"'
folder=src/package
folder.mkdir()
if name=='"'"'typeorm'"'"':
    path='"'"'source.ts'"'"'
    original='"'"'export function keep() { return 7; }\n'"'"'
    replacement=original+'"'"'export function internalMethod() { return 9; }\nexport { internalMethod as visible };\n'"'"'
    users={
        '"'"'barrel.ts'"'"':'"'"'export * from "./source";\n'"'"',
        '"'"'use.ts'"'"':'"'"'import { keep, visible } from "./barrel";\nexport function reviewUse() { return visible(); }\nexport function control() { return keep(); }\n'"'"',
    }
    target='"'"'internalMethod'"'"'
    caller='"'"'use.ts::reviewUse'"'"'
    control='"'"'use.ts::control'"'"'
else:
    path='"'"'source.py'"'"'
    original='"'"'def keep():\n    return 7\n'"'"'
    replacement=original+'"'"'\ndef visible():\n    return 9\n'"'"'
    users={
        '"'"'__init__.py'"'"':'"'"''"'"',
        '"'"'barrel.py'"'"':'"'"'from .source import *\n'"'"',
        '"'"'use.py'"'"':'"'"'from .barrel import *\n\ndef review_use():\n    return visible()\n\ndef control():\n    return keep()\n'"'"',
    }
    target='"'"'visible'"'"'
    caller='"'"'use.py::review_use'"'"'
    control='"'"'use.py::control'"'"'
for file,text in users.items():
    (folder/file).write_text(text)
(folder/path).write_text(original)
relative=package+'"'"'/'"'"'+path


def request(client,symbol,witness):
    ident=f'"'"'repo/{relative}::{symbol}'"'"'
    err,raw=client.tool('"'"'get_callers'"'"',{'"'"'id'"'"':ident,'"'"'format'"'"':'"'"'json'"'"'},timeout=90)
    try: data=json.loads(raw)
    except ValueError: data={}
    match=any(edge.get('"'"'from'"'"','"'"''"'"').endswith(package+'"'"'/'"'"'+witness) and edge.get('"'"'to'"'"')==ident
              for edge in data.get('"'"'edges'"'"',[]))
    return {'"'"'match'"'"':not err and match,'"'"'error'"'"':err,'"'"'view'"'"':data.get('"'"'freshness'"'"',{}).get('"'"'actual_view'"'"'),'"'"'sample'"'"':raw[:350]}


def wait_for(client,symbol,witness,want):
    end=time.monotonic()+35
    while time.monotonic()<end:
        result=request(client,symbol,witness)
        if result['"'"'match'"'"']==want and not result['"'"'error'"'"']: return result
        time.sleep(2)
    return result


for side in ('"'"'base'"'"','"'"'trial'"'"'):
    binary=str(root/'"'"'bin'"'"'/side)
    d=Daemon(root/(side+'"'"'-linked'"'"'),binary,29661,[('"'"'main'"'"',src)])
    client=None
    try:
        linked=d.root/'"'"'linked'"'"'
        d.git('"'"'worktree'"'"','"'"'add'"'"','"'"'-q'"'"','"'"'-b'"'"','"'"'comparison'"'"',str(linked))
        client=Mcp(linked,binary,d.env,d.root)
        prior=request(client,target,caller)
        old_control=request(client,'"'"'keep'"'"',control)
        err,raw=client.tool('"'"'edit_file'"'"',{'"'"'path'"'"':str(linked/relative),'"'"'old_string'"'"':original.strip(),'"'"'new_string'"'"':replacement.strip()})
        assert not err,raw[:800]
        assert replacement.strip() in (linked/relative).read_text() and original==(d.repo/relative).read_text()
        added=wait_for(client,target,caller,True)
        control_after=request(client,'"'"'keep'"'"',control)
        (linked/relative).unlink()
        gone=wait_for(client,target,caller,False)
        temp=d.root/'"'"'tmp'"'"'/'"'"'restore'"'"'
        temp.write_text(replacement)
        os.replace(temp,linked/relative)
        restored=wait_for(client,target,caller,True)
        client.close(); client=None
        d.stop()
        d.log=open(d.root/'"'"'stdout.txt'"'"','"'"'a'"'"')
        d.p=subprocess.Popen([binary,'"'"'daemon'"'"','"'"'start'"'"','"'"'--backend-path'"'"',str(d.store),'"'"'--http-addr'"'"','"'"'127.0.0.1:29661'"'"'],
                           cwd=d.root,env=d.env,stdin=subprocess.DEVNULL,stdout=d.log,stderr=subprocess.STDOUT)
        req=urllib.request.Request('"'"'http://127.0.0.1:29661/v1/health'"'"',headers={'"'"'Authorization'"'"':'"'"'Bearer trial-only'"'"'})
        d.wait(lambda:urllib.request.urlopen(req,timeout=10).status==200,'"'"'restart did not answer'"'"')
        client=Mcp(linked,binary,d.env,d.root)
        restarted=wait_for(client,target,caller,True)
    finally:
        if client is not None: client.close()
        d.stop()
    (folder/path).write_text(replacement)
    d=Daemon(root/(side+'"'"'-fresh'"'"'),binary,29661,[('"'"'main'"'"',src)])
    client=None
    try:
        client=Mcp(d.repo,binary,d.env,d.root)
        fresh=request(client,target,caller)
        fresh_control=request(client,'"'"'keep'"'"',control)
    finally:
        if client is not None: client.close()
        d.stop()
        (folder/path).write_text(original)
    print('"'"'RESULT'"'"',name,side,json.dumps(dict(before=prior,control_before=old_control,linked=added,
              control_after=control_after,removed=gone,restored=restored,restarted=restarted,
              fresh=fresh,fresh_control=fresh_control)),flush=True)
' >"$LINK_RUN/importers.py"
case "$PART" in
  1) project=typeorm; repo=typeorm/typeorm; pin=9ea8577f42311e970e7b7078a1eb636f13af0107 ;;
  2) project=twisted; repo=twisted/twisted; pin=2e59e1fb322bc4b20009443f2252ecc6d7c79f80 ;;
  *) exit 2 ;;
esac
fixture "$project" "$repo" "$pin"
python3 -I "$LINK_RUN/importers.py" "$project"
