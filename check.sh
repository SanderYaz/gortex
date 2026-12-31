#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
export LINK_RUN="$RUNNER_TEMP/glob-promotion"
mkdir -p "$LINK_RUN/bin"
base=756454fbf62bdc03551beb7bcf9c8ca21a2cae88
pin=9312af6b283926e68d4706480f2018f1c9a84863
git fetch -q origin +refs/pull/3485/head:refs/remotes/pr/3485
test "$(git rev-parse refs/remotes/pr/3485)" = "$pin"
for side in base trial; do git worktree add -q --detach "$LINK_RUN/$side" "$base"; done
git -C "$LINK_RUN/trial" -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false merge -q --no-ff --no-edit "$pin"
test "$(git -C "$LINK_RUN/trial" rev-parse HEAD^{tree})" = 7464dda4901f6aa2391e524b1cf40335a9ac2802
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
                        GORTEX_DAEMON_LOGFILE=str(root / '"'"'daemon.log'"'"'), GORTEX_POTION_DOWNLOAD='"'"'0'"'"', GORTEX_DAEMON_HTTP_TOKEN='"'"'trial-only'"'"')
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
import json, math, os, re, statistics, subprocess, sys, time
sys.path.insert(0,str(Path(__file__).parent))
from portable_links import Daemon
from mcp_client import Mcp

root=Path(os.environ['"'"'LINK_RUN'"'"'])
src=root/sys.argv[1]
file='"'"'community_glob_qualification.go'"'"'
marker='"'"'CommunityGlobQualification8457'"'"'
package='"'"'grpc'"'"' if src.name=='"'"'grpc-go'"'"' else '"'"'qualification'"'"'
dest=src/file if src.name=='"'"'grpc-go'"'"' else src/'"'"'qualification'"'"'/file
dest.parent.mkdir(exist_ok=True)
dest.write_text(f'"'"'package {package}\n\nfunc {marker}() int {{ return 4101 }}\n'"'"')
repo_file=dest.relative_to(src)
path_count=sum(p.suffix=='"'"'.go'"'"' for p in src.rglob('"'"'*.go'"'"'))
print('"'"'FIXTURE'"'"',src.name,'"'"'go_files'"'"',path_count,flush=True)
assert path_count > 500, path_count


def status(d):
    proc=subprocess.run([d.binary,'"'"'daemon'"'"','"'"'status'"'"','"'"'--format'"'"','"'"'json'"'"'],cwd=d.repo,env=d.env,
                        capture_output=True,text=True,check=True)
    data=json.loads(proc.stdout[proc.stdout.index('"'"'{'"'"'):])
    cache=data.get('"'"'trigram_cache'"'"') or {}
    text=Path(f'"'"'/proc/{d.p.pid}/status'"'"').read_text()
    mem={name:int(value) for name,value in re.findall(r'"'"'(?m)^Vm(RSS|HWM):\s+(\d+) kB'"'"',text)}
    return {**cache,**mem}


def search(d,path,query=marker):
    start=time.monotonic()
    err,raw=client.tool('"'"'search_text'"'"',dict(query=query,path=path,repo='"'"'repo'"'"',limit=10,format='"'"'json'"'"'))
    spent=round(1000*(time.monotonic()-start),3)
    assert not err,raw
    data=json.loads(raw)
    assert data.get('"'"'count'"'"')==1 and file in raw, (path,raw[:800])
    return {'"'"'ms'"'"':spent,**status(d)}


def p95(data):
    return sorted(data)[math.ceil(len(data)*0.95)-1]


samples=[]
for seq,side in enumerate(('"'"'base'"'"','"'"'trial'"'"','"'"'trial'"'"','"'"'base'"'"')):
    binary=str(root/'"'"'bin'"'"'/side)
    d=Daemon(root/f'"'"'{seq}-{side}'"'"',binary,29623,[('"'"'main'"'"',src)])
    client=None
    try:
        initial=status(d)
        assert not initial.get('"'"'live'"'"'),initial
        start_hwm=initial['"'"'HWM'"'"']
        client=Mcp(d.repo,binary,d.env,d.root)
        for _ in range(3):
            narrow=search(d,str(repo_file))
            assert not narrow.get('"'"'live'"'"'),narrow
        hits=[]
        for index in range(1,13):
            result=search(d,'"'"'**/*.go'"'"')
            hits.append(result)
            expected=side=='"'"'trial'"'"' and index>=3
            assert bool(result.get('"'"'live'"'"'))==expected,(seq,side,index,result)
        ack=[]
        read=[]
        for n in range(4102,4128):
            start=time.monotonic()
            err,raw=client.tool('"'"'edit_file'"'"',{'"'"'path'"'"':str(d.repo/repo_file),'"'"'old_string'"'"':f'"'"'return {n-1}'"'"','"'"'new_string'"'"':f'"'"'return {n}'"'"'})
            reply=1000*(time.monotonic()-start)
            assert not err,raw
            until=time.monotonic()+15
            while time.monotonic()<until:
                err,raw=client.tool('"'"'get_symbol_source'"'"',{'"'"'id'"'"':f'"'"'repo/{repo_file}::{marker}'"'"','"'"'require_fresh'"'"':True})
                if not err and f'"'"'return {n}'"'"' in raw: break
                time.sleep(0.1)
            else: raise RuntimeError(raw[:800])
            if n>4103:
                ack.append(reply)
                read.append(1000*(time.monotonic()-start))
        last=status(d)
        row={'"'"'side'"'"':side,'"'"'queries'"'"':[r['"'"'ms'"'"'] for r in hits],'"'"'cache'"'"':last['"'"'bytes'"'"'],
             '"'"'start_hwm_kib'"'"':start_hwm,'"'"'peak_kib'"'"':max([last['"'"'HWM'"'"']]+[r['"'"'HWM'"'"'] for r in hits]),
             '"'"'search_rss_kib'"'"':[r['"'"'RSS'"'"'] for r in hits],'"'"'ack'"'"':ack,'"'"'readback'"'"':read,
             '"'"'ack_p95'"'"':p95(ack),'"'"'readback_p95'"'"':p95(read)}
        print('"'"'ARM'"'"',seq,json.dumps(row),flush=True)
        samples.append(row)
    finally:
        if client is not None: client.close()
        d.stop()


evidence=[]
for i in (0,2):
    b,p=sorted(samples[i:i+2],key=lambda s:s['"'"'side'"'"'])
    assert b['"'"'side'"'"']=='"'"'base'"'"' and p['"'"'side'"'"']=='"'"'trial'"'"'
    median=lambda a: statistics.median(a)
    build=p['"'"'queries'"'"'][2]
    base_warm=median(b['"'"'queries'"'"'][3:])
    warm=median(p['"'"'queries'"'"'][3:])
    first=[b['"'"'queries'"'"'][0],p['"'"'queries'"'"'][0]]
    def passes(key):
        return p[key] <= 1.10*b[key] or p[key]-b[key] <= 10
    check={'"'"'first_ms'"'"':first,'"'"'third_ms'"'"':[b['"'"'queries'"'"'][2],build],'"'"'later_median_ms'"'"':[base_warm,warm],
           '"'"'cache_bytes'"'"':p['"'"'cache'"'"'],'"'"'peak_mib'"'"':[b['"'"'peak_kib'"'"']/1024,p['"'"'peak_kib'"'"']/1024],
           '"'"'peak_ratio'"'"':p['"'"'peak_kib'"'"']/b['"'"'peak_kib'"'"'],'"'"'ack_p95_ms'"'"':[b['"'"'ack_p95'"'"'],p['"'"'ack_p95'"'"']],
           '"'"'readback_p95_ms'"'"':[b['"'"'readback_p95'"'"'],p['"'"'readback_p95'"'"']],
           '"'"'saves_pass'"'"':passes('"'"'ack_p95'"'"') and passes('"'"'readback_p95'"'"')}
    extra=build-b['"'"'queries'"'"'][2]
    check['"'"'later_searches_to_recover_build'"'"']=math.ceil(max(extra,0)/(base_warm-warm)) if base_warm>warm else None
    print('"'"'PAIR'"'"',i//2+1,json.dumps(check),flush=True)
    evidence.append(check)
positive=all(e['"'"'peak_ratio'"'"']<=1.05 and e['"'"'saves_pass'"'"'] for e in evidence)
negative=all(e['"'"'peak_ratio'"'"']>1.05 or not e['"'"'saves_pass'"'"'] for e in evidence)
print('"'"'RESULT'"'"',src.name,'"'"'PASS'"'"' if positive else ('"'"'FAIL'"'"' if negative else '"'"'REPEAT'"'"'),flush=True)
' >"$LINK_RUN/glob.py"
case "$PART" in
  1) project=grpc-go; repo=grpc/grpc-go; pin=bd239854f0ab7f1ee63457d47f7c1d2675e1f736 ;;
  2) project=client-go; repo=kubernetes/client-go; pin=d033c497ffef47be9b4f81abde5c3d94dd78089a ;;
  *) exit 2 ;;
esac
fixture "$project" "$repo" "$pin"
python3 -I "$LINK_RUN/glob.py" "$project"
