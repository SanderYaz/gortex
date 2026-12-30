#!/bin/bash
# The C3 save at 32 agents, main and the change turn by turn on one machine, every search call logged with what its scan did; and one rename with and without the scan.
# harness
export PART=${PART:-1}
FIXED_BASE=8f412713ff42e1b3e206ffbe2726068fc49665d7
git fetch -q origin 12742163e88edaaa498938c318e7bc28248cf3ce 12742163e88edaaa498938c318e7bc28248cf3ce || git fetch -q origin refs/pull/3230/head
FIXED_NEW=12742163e88edaaa498938c318e7bc28248cf3ce
cat > /tmp/diag.patch <<'END_OF_PATCH'
--- /dev/null
+++ b/internal/mcp/diag_gate.go
@@ -0,0 +1,69 @@
+package mcp
+
+import (
+	"context"
+	"errors"
+	"fmt"
+	"os"
+	"sync"
+	"time"
+
+	"github.com/zzet/gortex/internal/indexer"
+)
+
+// Log lines for one measurement run. They change no behaviour and no timeout.
+// They go to a file of their own, because the daemon log drops repeated messages.
+
+var diagFile = sync.OnceValue(func() *os.File {
+	f, err := os.OpenFile(os.Getenv("GORTEX_DIAG_LOG"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
+	if err != nil {
+		return nil // not set: nothing is written
+	}
+	return f
+})
+
+type diagSearch struct {
+	start     time.Time
+	outcome   string // ran, cut, skipped (the 30 s memory), or why else the scan gave no answer
+	scanMS    float64
+	indexedMS float64
+}
+
+func diagNow() time.Time { return time.Now() }
+
+func diagMS(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
+
+func diagOutcome(err error) string {
+	switch {
+	case err == nil:
+		return "ran"
+	case errors.Is(err, context.DeadlineExceeded):
+		return "cut"
+	case errors.Is(err, indexer.ErrSourceSearchBudget):
+		return "budget"
+	case errors.Is(err, errSourceDeclarations):
+		return "declarations"
+	}
+	return "error"
+}
+
+func (s *Server) diagSearchLine(root, query string, d *diagSearch) {
+	if f := diagFile(); f != nil {
+		_, _ = fmt.Fprintf(f, `{"msg":"diag search","root":%q,"query":%q,"start_ns":%d,"total_ms":%.3f,"outcome":%q,"scan_ms":%.3f,"indexed_ms":%.3f}`+"\n",
+			root, query, d.start.UnixNano(), diagMS(time.Since(d.start)), d.outcome, d.scanMS, d.indexedMS)
+	}
+}
+
+// diagRankedLine is the line of a search that reads no source files.
+func (s *Server) diagRankedLine(start time.Time, query string) {
+	s.diagSearchLine("", query, &diagSearch{start: start, outcome: "ranked"})
+}
+
+// diagEditLine splits one edit_file call that reached the disk into its waits.
+func (s *Server) diagEditLine(path string, start, ask, locked, capture, committed, admitted, waited time.Time) {
+	if f := diagFile(); f != nil {
+		_, _ = fmt.Fprintf(f, `{"msg":"diag edit","path":%q,"start_ns":%d,"before_lock_ms":%.3f,"path_lock_wait_ms":%.3f,"checks_ms":%.3f,"commit_ms":%.3f,"admit_ms":%.3f,"await_ms":%.3f,"total_ms":%.3f}`+"\n",
+			path, start.UnixNano(), diagMS(ask.Sub(start)), diagMS(locked.Sub(ask)), diagMS(capture.Sub(locked)), diagMS(committed.Sub(capture)),
+			diagMS(admitted.Sub(committed)), diagMS(waited.Sub(admitted)), diagMS(waited.Sub(start)))
+	}
+}
--- a/internal/mcp/source_name_search.go
+++ b/internal/mcp/source_name_search.go
@@ -72,12 +72,16 @@
 	}
 	var corpus *sourceSearchCorpus
 	var rest []sourceSearchFile
+	diag := &diagSearch{start: started, outcome: "skipped"}
+	defer s.diagSearchLine(view.viewRoot, query, diag)
 	if partial == "" {
 		var err error
+		diagScan := diagNow()
 		corpus, err = s.sourceSearchSnapshot(withSourceSearchDeadline(ctx, deadline), view, paths, resolved)
 		if err == nil {
 			rest, err = scan.search(ctx, corpus.files, nil)
 		}
+		diag.outcome, diag.scanMS = diagOutcome(err), diagMS(time.Since(diagScan))
 		switch {
 		case err == nil:
 		case errors.Is(err, errSourceDeclarations):
@@ -104,6 +108,7 @@
 		var cancel context.CancelFunc
 		ctx, cancel = context.WithDeadline(parentCtx, until)
 		defer cancel()
+		diagIndexed := diagNow()
 		known, err := s.indexedNameFiles(ctx, view, scan, query, paths, repos, resolved)
 		if err == nil && corpus == nil {
 			corpus, err = s.sourceSearchSnapshotOf(withSourceSearchDeadline(ctx, until), view, known, paths, resolved)
@@ -114,6 +119,7 @@
 		if err == nil {
 			_, err = scan.search(ctx, rest, known)
 		}
+		diag.indexedMS = diagMS(time.Since(diagIndexed))
 		if err != nil {
 			return failed(err)
 		}
--- a/internal/mcp/tools_core.go
+++ b/internal/mcp/tools_core.go
@@ -1941,6 +1941,7 @@
 		}
 		return s.handleSourceSearchSymbols(ctx, req, view, pf.fq.Text, pf, resolved)
 	}
+	defer s.diagRankedLine(diagNow(), q)
 	limit := req.GetInt("limit", 20)
 	offset, cursorTag := decodeTaggedCursor(req.GetString("cursor", ""))
 	if cursorTag == "source" {
--- a/internal/mcp/tools_fileops.go
+++ b/internal/mcp/tools_fileops.go
@@ -1238,6 +1238,7 @@
 }
 
 func (s *Server) handleEditFile(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
+	diagStart := diagNow()
 	rawPath, err := req.RequireString("path")
 	if err != nil {
 		return mcp.NewToolResultError("path is required"), nil
@@ -1269,10 +1270,12 @@
 	if resolveErr != nil {
 		return mcp.NewToolResultError(resolveErr.Error()), nil
 	}
+	diagAsk := diagNow()
 	ctx, releaseMutation, lockErr := acquireMutationPath(ctx, absPath)
 	if lockErr != nil {
 		return mcp.NewToolResultError(mutationLockError("edit", lockErr)), nil
 	}
+	diagLocked := diagNow()
 	defer releaseMutation()
 
 	// Replay before reading the file: a landed edit has already consumed
@@ -1374,6 +1377,7 @@
 	if info, err := os.Stat(absPath); err == nil {
 		perm = info.Mode().Perm()
 	}
+	diagCapture := diagNow()
 	fallback := s.captureCommittedSourceReconcile(ctx, absPath)
 	commit, writeErr := s.commitFileMutation(ctx, "edit_file", mutationID, fingerprint, relPath, absPath, newContentBytes, perm, sourceMutationOperation{
 		kind:       sourceWrite,
@@ -1399,12 +1403,15 @@
 	sess.recordModified(relPath)
 
 	fallback.commit = commit
+	diagCommitted := diagNow()
 	admission := s.admitSourceMutationsWithReconcile(ctx, absPath, fallback)
 	releaseMutation()
+	diagAdmitted := diagNow()
 	reindexOutcome := s.awaitSourceMutations(ctx, admission)
 	if admission.receipt == nil || admission.receipt.reconcileCommitSeq == 0 {
 		commit.recordGraph(reindexOutcome)
 	}
+	s.diagEditLine(absPath, diagStart, diagAsk, diagLocked, diagCapture, diagCommitted, diagAdmitted, diagNow())
 
 	resp := map[string]any{
 		"path":          relPath,
END_OF_PATCH
patch_sources() { local x; for x in base pr; do (cd $W/$x && patch -p1 -s < /tmp/diag.patch) || exit 1; echo "logging patch applied to $x, sha256 $(sha256sum < /tmp/diag.patch | cut -c1-16)"; done; }
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS="-O2 -g -fno-strict-aliasing" CGO_CXXFLAGS="-O2 -g -fno-strict-aliasing"
step() { echo "== $(date '+%T') $*"; }
step "the machine, part ${PART:-1}"
nproc; grep -m1 'model name' /proc/cpuinfo; free -m | sed -n 1,2p; go version
NEW=${FIXED_NEW:-$(git rev-parse 'HEAD^')}; git fetch -q origin +refs/heads/main:refs/remotes/origin/main
BASE=${FIXED_BASE:-$(git merge-base "$NEW" origin/main)}
[ -n "${FIXED_NEW:-}" ] || [ "$BASE" != "$NEW" ] || { echo "RESULT BAD $NEW is already on main"; exit 1; }   # FIXED_NEW: one commit of main is looked at
echo "commits under test: base = $BASE, pr = $NEW"; git log --no-merges --format='  %h %s' "$BASE..$NEW" | head -40
W=$(mktemp -d /tmp/gate.XXXXXX)
git worktree add -q --detach "$W/base" "$BASE"; git worktree add -q --detach "$W/pr" "$NEW"
U=/mnt/up   # short, because the path of a socket must fit into 108 characters
[ "$(df --output=avail / | tail -1)" -gt "$(df --output=avail /mnt 2>/dev/null | tail -1 || echo 0)" ] && U=/up
sudo mkdir -p $U && sudo chown "$(id -u)" $U
export UPW=$U UP_GOBIN; UP_GOBIN=$(dirname "$(command -v go)")
mkdir -p $U/t $U/bin $U/src $U/w
export KEEP=${GITHUB_WORKSPACE:-$PWD}/keep; mkdir -p "$KEEP"   # uploaded as an artifact
export UP_END=$(($(date +%s) + ${MINUTES:-170} * 60))
if declare -F patch_sources >/dev/null; then patch_sources; fi   # a gate may change both sides alike before the build
step "build both commits"
for x in "base $BASE" "pr $NEW"; do
  set -- $x; mkdir -p $U/bin/$1
  (cd $W/$1 && go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=0.64.15 -X main.commit=${2:0:9}" -o $U/bin/$1/gortex ./cmd/gortex/)
  echo "$1: built from $2, sha256 $(sha256sum < $U/bin/$1/gortex | cut -c1-16)"
done
export U NEW BASE
G="git -c user.name=t -c user.email=t@example.invalid -c gc.auto=0"
cat > $U/t/lib.py <<'END_OF_LIB'
"""Shared parts of the upgrade test: a home folder per case, a daemon that is measured, comparison of two stores.

READY means all of this in every look for HOLD seconds:
  status     `gortex daemon status` says ready and enrichment_complete, nothing is loading, rebuilding or still owed
  repos      `gortex repos --json` lists no outstanding work
  worktrees  every linked worktree has a ready view (each one is asked a question, because a view is built when it is used)
  cpu        the daemon uses less than a quarter of one processor
Not getting ready in time is a result, not an error of the test."""
import atexit, collections, hashlib, json, os, pathlib, queue, re, shutil, sqlite3, statistics, subprocess, sys, threading, time

P = pathlib.Path
Counter = collections.Counter
W = P(os.environ['UPW'])
SRC, BIN = W / 'src', W / 'bin'
END = float(os.environ['UP_END'])
GOBIN = os.environ['UP_GOBIN']
SYSPATH = '/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin'
R = collections.namedtuple('R', 'rc out err s')


class Fail(Exception):
    pass


def say(*a):
    print(time.strftime('%T'), *a, flush=True)


def left():
    return END - time.time()


def mib(n):
    return round(n / 2**20, 1)


def short(r, n=300):
    return f'rc={r.rc} ' + ' / '.join((r.out + '\n' + r.err).split('\n'))[:n].strip(' /')


def show(label, d):
    print(label, ' '.join(f'{k}={json.dumps(v) if isinstance(v, (dict, list)) else v}' for k, v in d.items()), flush=True)


def path_without_go():
    """The system folders, without a go command in them"""
    if not shutil.which('go', path=SYSPATH):
        return SYSPATH
    d = W / 'nogo'
    if not d.exists():
        d.mkdir()
        for s in SYSPATH.split(':'):
            for f in (P(s).iterdir() if P(s).is_dir() else ()):
                if f.name not in ('go', 'gofmt') and not (d / f.name).exists():
                    (d / f.name).symlink_to(f)
    return str(d)


KEEP = P(os.environ.get('KEEP') or W / 'keep')
PHASE, DAEMONS = ['start'], []


def mark(label):
    """a turn starts: the daemon logs and log sizes from here on are kept under its name"""
    for d in list(DAEMONS):
        d.keep()
    PHASE[0] = re.sub(r'[^\w.-]+', '-', label)
    KEEP.mkdir(parents=True, exist_ok=True)
    with open(KEEP / 'marks.csv', 'a') as f:
        f.write(f'{time.time():.3f},{PHASE[0]}\n')


atexit.register(lambda: [d.keep() for d in list(DAEMONS)])


def quit_all():
    """stop every program of this test that still runs"""
    for p in P('/proc').iterdir():
        if p.name.isdigit():
            try:
                if os.readlink(p / 'exe').startswith(str(W)):
                    os.kill(int(p.name), 9)
            except OSError:
                pass


class Box:
    """One home folder with its own copies of the repositories"""

    def __init__(self, name, repos):
        self.d = W / name
        shutil.rmtree(self.d, ignore_errors=True)
        self.home, self.repos, self.snaps = self.d / 'home', self.d / 'repos', self.d / 'snaps'
        for p in (self.home, self.repos, self.snaps, self.d / 'tmp', self.d / 'logs'):
            p.mkdir(parents=True)
        for r in repos:
            subprocess.run(['cp', '-a', str(SRC / r), str(self.repos / r)], check=True)
        self.go, self.v, self.runs = True, None, 0
        self.path = lambda r: self.repos / r

    @property
    def store(self):
        return self.home / '.gortex/store/store.sqlite'

    @property
    def cache(self):
        return self.home / '.gortex/cache'

    def env(self, **more):
        e = {'HOME': str(self.home), 'USER': 'user', 'LOGNAME': 'user', 'LANG': 'C.UTF-8', 'SHELL': '/bin/bash', 'TERM': 'dumb', 'TMPDIR': str(self.d / 'tmp'),
             'PATH': ':'.join([str(self.home / 'bin'), GOBIN, SYSPATH] if self.go else [str(self.home / 'bin'), path_without_go()]),
             'GOMODCACHE': str(W / 'gomod'), 'GOCACHE': str(W / 'gocache'), 'GOPATH': str(W / 'gopath'), 'GOTOOLCHAIN': 'local'}
        e.update({k: str(v) for k, v in more.items()})
        return e

    def install(self, version):
        b = self.home / 'bin'
        b.mkdir(exist_ok=True)
        shutil.copy2(BIN / version / 'gortex', b / '.next')
        os.replace(b / '.next', b / 'gortex')
        self.v = version

    def run(self, argv, timeout=120, cwd=None, **more):
        t = time.time()
        n = f'{threading.get_ident()}-{time.monotonic_ns()}'
        fo, fe = self.d / f'tmp/o{n}', self.d / f'tmp/e{n}'
        try:   # files, not pipes: a daemon that a command leaves behind must not keep this waiting
            with open(fo, 'wb') as o, open(fe, 'wb') as e:
                p = subprocess.Popen(argv, cwd=cwd or self.repos, env=self.env(**more), stdin=subprocess.DEVNULL, stdout=o, stderr=e)
                try:
                    rc = p.wait(timeout)
                except subprocess.TimeoutExpired:
                    p.kill()
                    p.wait()
                    rc = -9
            txt = lambda f: f.read_text(errors='replace')
            return R(rc, txt(fo), txt(fe) + ('' if rc != -9 else f'[stopped after {timeout} s]'), round(time.time() - t, 3))
        finally:
            fo.unlink(missing_ok=True)
            fe.unlink(missing_ok=True)

    def sh(self, cmd, **k):
        return self.run(['bash', '-c', cmd], **k)

    def call(self, tool, args, repo, timeout=120):
        return self.run(['gortex', 'call', tool, '--json', json.dumps(args), '--format', 'json', '--index', str(repo), '--quiet'], timeout=timeout, cwd=repo)

    def git(self, repo, *a):
        end = time.time() + 10
        while True:   # a commit is tried again for 10 s while another program holds the index lock
            r = subprocess.run(['git', '-c', 'user.name=t', '-c', 'user.email=t@example.invalid', '-c', 'gc.auto=0', *a], cwd=repo, env=self.env(), capture_output=True, text=True)
            if not (r.returncode and a[0] == 'commit' and 'index.lock' in r.stderr and time.time() < end):
                break
            say('git commit: the index is locked, trying again')
            time.sleep(.2)
        if r.returncode:
            raise Fail(f'git {" ".join(a)}: {r.stderr.strip()[:200]}')
        return r.stdout.strip()

    def keep(self, name):
        subprocess.run(['rm', '-rf', str(self.snaps / name)], check=True)
        subprocess.run(['cp', '-a', str(self.home), str(self.snaps / name)], check=True)

    def use(self, name):
        subprocess.run(['rm', '-rf', str(self.home)], check=True)
        subprocess.run(['cp', '-a', str(self.snaps / name), str(self.home)], check=True)

    def snap(self, name):
        return self.snaps / name / '.gortex/store/store.sqlite'

    def files(self):
        d = self.store.parent
        return {f.name: mib(f.stat().st_size) for f in sorted(d.iterdir()) if f.is_file()} if d.exists() else {}


class Daemon:
    def __init__(self, box, tag, args='', limit=900, trees=(), before='', **extra):
        self.b, self.tag, self.trees = box, tag, list(trees)
        box.runs += 1
        for d in [d for d in DAEMONS if d.b is box]:   # an earlier daemon of this home: what it logged last, then done with it
            d.keep()
            DAEMONS.remove(d)
        if box.cache.exists():
            for f in box.cache.glob('daemon*.log*'):   # every start gets its own log
                shutil.move(str(f), str(box.d / 'logs' / f'{box.runs - 1:02d}-{f.name}'))
        self.pid, self.quit, self.peak, self.series, self.status, self.why, self.ready, self.m = None, False, Counter(), [], {}, {}, {}, {}
        self.t0 = time.time()
        self.seen, self.keeping, self.sized = {}, threading.Lock(), 0
        DAEMONS.append(self)
        self.older, self.frames, self.copied, self.salts = 0, 0, 0, None
        self.th = threading.Thread(target=self.sample, daemon=True)
        self.th.start()
        self.r = box.sh(f'{before}gortex daemon start --detach {args}'.strip(), timeout=limit, **extra)
        self.up = self.at()
        while not self.r.rc and not self.pid and self.at() < self.up + 5:
            self.pid = self.pid or self.find()
            time.sleep(.05)

    def at(self):
        return round(time.time() - self.t0, 2)

    def find(self):
        home = f'HOME={self.b.home}'.encode()
        for p in P('/proc').iterdir():
            if p.name.isdigit():
                try:
                    c = (p / 'cmdline').read_bytes().split(b'\0')
                    if len(c) > 2 and c[0].endswith(b'gortex') and c[1:3] == [b'daemon', b'start']:
                        e = (p / 'environ').read_bytes().split(b'\0')
                        if home in e and b'GORTEX_DAEMON_CHILD=1' in e:
                            return int(p.name)
                except OSError:
                    pass

    def children(self):
        kids = collections.defaultdict(list)
        for p in P('/proc').iterdir():
            if p.name.isdigit():
                try:
                    kids[int((p / 'stat').read_text().rsplit(')', 1)[1].split()[1])].append(int(p.name))
                except (OSError, ValueError, IndexError):
                    pass
        out, todo = [], [self.pid]
        while todo:
            for k in kids.get(todo.pop(), ()):
                out.append(k)
                todo.append(k)
        return out

    def keep(self, size=None):
        """appends what the daemon logs gained since the last look to the files of this turn, and at most one line of sizes a second"""
        with self.keeping:
            try:
                out = KEEP / self.b.d.name
                out.mkdir(parents=True, exist_ok=True)
                if size and time.time() - self.sized >= 1:
                    self.sized = time.time()
                    new = not (out / 'wal.csv').exists()
                    with open(out / 'wal.csv', 'a') as f:
                        f.write(('epoch,turn,wal_bytes,store_bytes\n' if new else '') + f'{self.sized:.3f},{PHASE[0]},{size[0]},{size[1]}\n')
                for f in self.b.cache.glob('daemon*.log*'):
                    if f.name.endswith('.gz'):
                        continue
                    st = f.stat()
                    at = self.seen.get(st.st_ino, 0)
                    at = 0 if st.st_size < at else at
                    if st.st_size > at:
                        with open(f, 'rb') as src:
                            src.seek(at)
                            data = src.read(st.st_size - at)
                        with open(out / f'{PHASE[0]}.{"daemon.stderr" if "stderr" in f.name else "daemon"}.log', 'ab') as dst:
                            dst.write(data)
                        self.seen[st.st_ino] = at + len(data)
            except OSError:
                pass

    def sample(self):
        n = 0
        while not self.quit:
            try:
                now = Counter()
                try:
                    for f in os.scandir(self.b.store.parent):
                        k = 'wal' if f.name == 'store.sqlite-wal' else 'store' if f.name == 'store.sqlite' else 'backup' if '.backup' in f.name else 'other'
                        now[k] += f.stat().st_size
                except OSError:
                    pass
                now['disk'] = sum(now.values())
                if time.time() - self.sized >= 1:
                    self.keep((now['wal'], now['store']))
                if self.pid is None and n % 2 == 0:
                    self.pid = self.find()
                if self.pid:
                    s = dict(re.findall(r'^(VmHWM|VmRSS|RssAnon):\s+(\d+)', P(f'/proc/{self.pid}/status').read_text(), re.M))
                    now['rss_top'], now['anon'] = int(s.get('VmHWM', 0)) * 1024, int(s.get('RssAnon', 0)) * 1024
                    if n % 10 == 0:
                        for k in self.children():
                            try:
                                now['helpers'] += int(re.search(r'^VmRSS:\s+(\d+)', P(f'/proc/{k}/status').read_text(), re.M)[1]) * 1024
                            except (OSError, TypeError):
                                pass
                for k, v in now.items():
                    self.peak[k] = max(self.peak[k], v)
                self.series.append((self.at(), now['wal'], now['store'], now['disk']))
                # The head of the log's index, there twice: the frames in the log, which begin again at 0 with other salts, and how many of them are copied into the store.
                h = open(f'{self.b.store}-shm', 'rb').read(100)
                if h[:48] == h[48:96]:
                    if h[32:40] != self.salts:
                        self.older, self.salts = self.older + self.frames, h[32:40]
                    self.frames, self.copied = int.from_bytes(h[16:20], 'little'), int.from_bytes(h[96:100], 'little')
            except Exception:
                pass
            n += 1
            time.sleep(.1)

    def alive(self):
        return self.pid is not None and P(f'/proc/{self.pid}').exists()

    def cpu(self):
        try:
            f = P(f'/proc/{self.pid}/stat').read_text().rsplit(')', 1)[1].split()
            return sum(map(int, f[11:15])) / os.sysconf('SC_CLK_TCK')
        except (OSError, IndexError):
            return 0

    def first_answers(self, wanted, limit=600):
        """{repository: seconds until the first right answer}, and what was said before"""
        got, said = {}, {}
        while len(got) < len(wanted) and self.at() < limit and self.alive():
            for repo, sym in wanted.items():
                if repo not in got:
                    r = self.b.call('search_symbols', {'query': sym}, self.b.path(repo), timeout=60)
                    if r.rc == 0 and f'::{sym}' in r.out:
                        got[repo] = self.at()
                    else:
                        said.setdefault(re.sub(r'[0-9.]+', 'N', (r.err or r.out).strip().replace('\n', ' '))[:230], self.at())
            time.sleep(.2)
        return got, said

    def why_not(self):
        why = {'status': [], 'repos': [], 'worktrees': []}
        r = self.b.sh('gortex daemon status --format json', timeout=60)
        try:
            s = self.status = json.loads(r.out)
        except ValueError:
            why['status'].append('no answer: ' + short(r, 160))
            s = {}
        if s:
            why['status'] += [f'{k}=false' for k in ('ready', 'enrichment_complete') if not s.get(k)]
            if s.get('warmup_incomplete'):
                why['status'].append('incomplete: ' + str(s.get('warmup_incomplete_reason'))[:100])
            if (s.get('enrichment') or {}).get('running'):
                why['status'].append('checking: ' + json.dumps(s['enrichment'])[:140])

        def walk(o, path, into):
            if isinstance(o, dict):
                for k, v in o.items():
                    if v and k in ('relations_pending', 'loading', 'rebuild_phase', 'restamp_state', 'work_outstanding'):
                        into.append(f'{path}.{k}={json.dumps(v)[:140]}')
                    walk(v, f'{path}.{k}', into)
            elif isinstance(o, list):
                for i, v in enumerate(o):
                    walk(v, f'{path}[{i}]', into)
        walk(s, 'status', why['status'])
        r = self.b.sh('gortex repos --json', timeout=60)
        try:
            walk(json.loads(r.out), 'repos', why['repos'])
        except ValueError:
            why['repos'].append('no answer: ' + short(r, 160))
        for tree, main, sym in self.trees:
            r = self.b.run(['gortex', 'repos', 'explain-view', str(tree), '--index', str(main)], timeout=60)
            if 'ready=true' not in r.out:
                q = self.b.call('search_symbols', {'query': sym}, tree, 60)
                why['worktrees'].append(f'{tree.name}: {short(r, 200)} | asked: {short(q, 120)}')
        return why

    def settle(self, name, limit=900, hold=15):
        start, okay, used, wall, parts = time.time(), None, self.cpu(), time.time(), {}
        limit = min(limit, max(45, left() - 90))
        while time.time() - start < limit:
            if not self.alive():
                self.pid = self.pid if self.pid and P(f'/proc/{self.pid}').exists() else self.find()
                if not self.pid:
                    say(name, 'THE DAEMON IS GONE', self.at())
                    return {'gone_at': self.at()}
            time.sleep(2.5)
            why, now, t = self.why_not(), self.cpu(), time.time()
            busy = (now - used) / (t - wall)
            used, wall = now, t
            why['cpu'] = [f'{busy:.0%}'] if busy > .25 else []
            for k, v in why.items():
                if v:
                    parts.pop(k, None)
                    self.why = why
                else:
                    parts.setdefault(k, round(t - self.t0, 1))
            if any(why.values()):
                okay = None
            else:
                okay = okay or t
                if t - okay >= hold:
                    return {'ready_at': round(okay - self.t0, 1), 'waited': round(okay - start, 1), 'parts': parts}
        say(name, 'NOT READY IN TIME', json.dumps({k: v[:4] for k, v in why.items() if v})[:900])
        return {'not_ready_within': round(limit), 'parts': parts, 'still': {k: v[:2] for k, v in why.items() if v}}

    def events(self):
        """[(seconds, message, fields)] of this start"""
        out = []
        for f in sorted(self.b.cache.glob('daemon*.log*')) if self.b.cache.exists() else ():
            for l in f.read_text(errors='replace').splitlines():
                if l.startswith('{'):
                    try:
                        j = json.loads(l)
                        out.append((round(float(j.get('ts', 0)) - self.t0, 2), j.get('msg', ''), j))
                    except ValueError:
                        pass
        return sorted(out, key=lambda x: x[0])

    def timeline(self):
        t = {'start_returned': self.up}
        for s, m, j in self.events():
            if m == 'daemon: backed up the store before its schema upgrade':
                t['backup_took'] = j.get('elapsed')
            elif m == 'daemon: upgrading the store schema without a backup':
                t['no_backup'] = j.get('reason')
            elif m == 'daemon: schema migration complete':
                t.setdefault('schema_steps', {})[str(j.get('version'))] = j.get('elapsed')
                t['schema_done_at'] = s
            elif m == 'daemon: graph queryable':
                t['queryable_at'] = s
            elif m == 'daemon: enrichment complete':
                t['start_work_done_at'] = s
            elif m == 'daemon: reconciled repo from snapshot':
                t.setdefault('reread', {})[j.get('prefix', '?')] = [j.get('route'), j.get('stale_files_reindexed'), round(float(j.get('elapsed') or 0), 1)]
            elif m == 'semantic enrichment starting' and j.get('provider') == 'go-types':
                t.setdefault('go_check', []).append([j.get('repo'), s])
            elif m == 'semantic enrichment complete' and j.get('provider') == 'go-types' and t.get('go_check'):
                t['go_check'][-1] += [s, {k: j.get(k) for k in ('confirmed', 'added', 'partial', 'degraded') if j.get(k)}]
        return t

    def wal_until(self, t):
        return mib(max([w for a, w, *_ in self.series if a <= t] or [0]))

    def log(self, pattern, n=12, width=330):
        hit = [(s, m, j) for s, m, j in self.events() if re.search(pattern, m + ' ' + json.dumps(j), re.I)]
        for s, m, j in hit[:n]:
            say(f'   log {s:8.2f}', m, json.dumps({k: v for k, v in j.items() if k not in ('ts', 'msg', 'level', 'caller', 'stacktrace')})[:width])
        return hit

    def stop(self, kill=False):
        if kill and self.pid:
            os.kill(self.pid, 9)
        t = time.time()
        r = self.b.sh('gortex daemon stop', timeout=300) if not kill else R(0, '', '', 0)
        while self.alive() and time.time() - t < 320:
            time.sleep(.1)
        if self.alive():
            say(self.tag, 'did not stop in time, stopped by force:', short(r))
            os.kill(self.pid, 9)
            time.sleep(1)
        self.quit = True
        self.th.join(5)
        self.keep()
        self.took_stop = round(time.time() - t, 1)
        return r

    def sizes(self):
        return {'peak_log_MiB': mib(self.peak['wal']), 'peak_disk_MiB': mib(self.peak['disk']), 'peak_memory_MiB': mib(self.peak['rss_top']),
                'peak_own_memory_MiB': mib(self.peak['anon']), 'peak_helpers_MiB': mib(self.peak['helpers']), 'files_after_MiB': self.b.files()}


# ---- reading a store -------------------------------------------------------------------------------------------------
# Only tables that say which layers and contract records there are. The links are not read, so their layout does not matter.

def ro(path):
    return sqlite3.connect(f'{P(path).resolve().as_uri()}?mode=ro', uri=True, timeout=20)


def one(path, sql, *a):
    c = ro(path)
    try:
        return c.execute(sql, a).fetchall()
    finally:
        c.close()

class Mcp:
    """A small MCP client over `gortex mcp`"""

    def __init__(self, box, client, cwd, **extra):
        self.err = open(box.d / 'tmp' / f'mcp-{time.monotonic_ns()}.err', 'w+')
        self.p = subprocess.Popen(['bash', '-c', 'gortex mcp; exit $?'], cwd=cwd, env=box.env(**extra), stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=self.err, text=True, bufsize=1)
        self.n, self.waiting, self.lock = 0, {}, threading.Lock()
        threading.Thread(target=self.read, daemon=True).start()
        self.hello = self.ask('initialize', {'protocolVersion': '2025-06-18', 'capabilities': {}, 'clientInfo': {'name': client, 'version': '1.0'}})
        self.send({'jsonrpc': '2.0', 'method': 'notifications/initialized'})

    def read(self):
        """hands every answer to the call that waits for its id, so that several threads can use one client"""
        for line in self.p.stdout:
            try:
                m = json.loads(line)
            except ValueError:
                continue
            if isinstance(m, dict) and 'method' not in m and (q := self.waiting.get(m.get('id'))):
                q.put(m)

    def send(self, o):
        with self.lock:
            self.p.stdin.write(json.dumps(o) + '\n')
            self.p.stdin.flush()

    def wait(self, q, timeout=90):
        end = time.time() + timeout
        while time.time() < end:
            try:
                return q.get(timeout=1)
            except queue.Empty:
                if self.p.poll() is not None:
                    break
        return {'error': {'message': 'no answer in time', 'exit': self.p.poll()}}

    def ask(self, method, params, timeout=90):
        q = queue.Queue()
        with self.lock:
            self.n += 1
            n = self.n
            self.waiting[n] = q
        try:
            self.send({'jsonrpc': '2.0', 'id': n, 'method': method, 'params': params})
            return self.wait(q, timeout)
        finally:
            del self.waiting[n]

    def tool(self, name, args, timeout=90):
        """(is it an error, text)"""
        m = self.ask('tools/call', {'name': name, 'arguments': args}, timeout)
        if 'error' in m:
            return True, json.dumps(m['error'])
        r = m.get('result', {})
        t = '\n'.join(c.get('text', '') for c in r.get('content', []) if c.get('type') == 'text')
        return bool(r.get('isError')), t or json.dumps(r.get('structuredContent', r))

    def close(self):
        try:
            self.p.stdin.close()
            self.p.wait(10)
        except Exception:
            self.p.kill()
        self.err.seek(0)
        return self.err.read()

def status(b):
    r = b.sh('gortex daemon status --format json', timeout=60)
    try:
        return json.loads(r.out)
    except ValueError:
        return {}


def records(path):
    """{repository: {version: number}} of the main copy"""
    out = collections.defaultdict(dict)
    for r, v, n in one(path, 'SELECT repo_prefix, version, count(*) FROM generation_contract_boundary_receipt WHERE view_gen = 0 GROUP BY 1, 2'):
        out[r][v.rsplit('-', 1)[-1]] = n
    return dict(out)


def quiet(b, d, limit, hold=15):
    """seconds until the start work is done and less than a quarter of one processor is used"""
    start, okay, used, wall, s, busy = time.time(), None, d.cpu(), time.time(), {}, 0
    while time.time() - start < limit:
        time.sleep(2.5)
        if not d.alive():
            raise Fail(f'{d.tag}: the daemon is gone')
        s, now, t = status(b), d.cpu(), time.time()
        busy = (now - used) / (t - wall)
        used, wall = now, t
        if s.get('ready') and s.get('enrichment_complete') and busy < .25:
            okay = okay or t
            if t - okay >= hold:
                return round(okay - d.t0, 1)
        else:
            okay = None
    raise Fail(f'{d.tag}: not quiet after {limit} s: ready={s.get("ready")} start work done={s.get("enrichment_complete")} processors in use={busy:.2f}')


def outstanding(b):
    """rows of the store's list of work that is still owed; [] also when a version has no such table"""
    try:
        return one(b.store, 'SELECT repo_prefix, kind, passes FROM repo_work_outstanding')
    except sqlite3.OperationalError as e:
        if 'no such table' in str(e):
            return []
        raise


def settled(b, d, limit, hold=15):
    """quiet() and no work owed: an index timing stops only here. Returns the seconds as quiet() does, of the last quiet stretch"""
    end = time.time() + limit
    while True:
        at = quiet(b, d, max(1, end - time.time()), hold)
        rows = outstanding(b)
        if not rows:
            return at
        if time.time() > end:
            raise Fail(f'{d.tag}: work still owed after {limit} s: {rows[:5]}')
        say(f'{d.tag}: quiet, but work is still owed: {rows[:5]}')
        time.sleep(2.5)


def link_kinds(b, label):
    """the stored links by kind, printed as a result line and added to keep/link-kinds.tsv; every index timing calls it for both sides"""
    rows = dict(one(b.store, 'SELECT kind, count(*) FROM edges WHERE view_gen = 0 GROUP BY kind ORDER BY 2 DESC, 1'))
    print(f'RESULT {label}, links by kind (recorded): {json.dumps(rows)}', flush=True)
    KEEP.mkdir(parents=True, exist_ok=True)
    with open(KEEP / 'link-kinds.tsv', 'a') as f:
        f.write(''.join(f'{label}\t{k}\t{n}\n' for k, n in rows.items()))
    return rows


# ---- saves -----------------------------------------------------------------------------------------------------------
def rest(d, limit=600, hold=10):
    """waits until the daemon uses almost no processor for `hold` seconds"""
    start, calm, used = time.time(), 0, d.cpu()
    while time.time() - start < limit:
        time.sleep(1)
        now = d.cpu()
        calm = calm + 1 if now - used < .15 else 0
        used = now
        if calm >= hold:
            return True
    return False


def disk_bytes(d):
    try:
        return int(re.search(r'^write_bytes: (\d+)', P(f'/proc/{d.pid}/io').read_text(), re.M)[1])
    except (OSError, TypeError):
        return 0


def save_phase(d, m, path, make, seen, start, n, pause):
    """n saves of one line, make(v) is the line; seen(v) asks the tools until they show it. Times in seconds, per save."""
    rest(d)
    c0, w0, acks, backs, bad = d.cpu(), disk_bytes(d), [], [], []
    for v in range(start, start + n):
        t = time.time()
        err, text = m.tool('edit_file', {'path': str(path), 'old_string': make(v), 'new_string': make(v + 1)}, 180)
        ack = time.time() - t
        if err:
            bad.append(text[:300])
            break
        back = None
        while time.time() - t < 60:
            if seen(v + 1):
                back = time.time() - t
                break
            time.sleep(.02)
        acks.append(ack)
        if back is None:
            bad.append(f'save {v} was never read back')
            break
        backs.append(back)
        time.sleep(pause)
    calm = rest(d)
    k = max(1, len(acks))
    return {'saves': len(acks), 'answered_s': round(statistics.median(acks), 4) if acks else 0, 'read_back_s': round(statistics.median(backs), 4) if backs else 0,
            'processor_s_per_save': round((d.cpu() - c0) / k, 4), 'written_mib_per_save': round((disk_bytes(d) - w0) / k / 2**20, 4), 'came_to_rest': calm, 'bad': bad}


def track(b, repo, timeout=2400):
    for _ in range(60):
        r = b.sh(f'gortex track {b.path(repo)}', timeout=timeout)
        if r.rc == 0 or 'retry' not in r.out + r.err:
            break
        time.sleep(2)
    if r.rc:
        raise Fail(f'track {repo} failed: ' + short(r, 600))


def wait_for(m, tool, args, sign, limit=300):
    t, text = time.time(), ''
    while time.time() - t < limit:
        err, text = m.tool(tool, args, 90)
        if not err and sign in text:
            return text
        time.sleep(1)
    raise Fail(f'{tool} never showed {sign}: {text[:300]}')
END_OF_LIB
cat > "$W/judge.py" <<'END_OF_JUDGE'
"""The rule, fixed before the run: the median of the PR turns at most 1.10 times the median of the base turns. Above it: FAIL if every PR turn is above
every base turn, otherwise NOT DECIDED. A wait whose two medians are below 50 ms fails only if it is also at least 10 ms slower; above 1.10 but less is REPORTED."""
import statistics, sys

VERDICTS = []


def judge(name, base, pr, unit, wait=False, room=0.0):
    a, b = statistics.median(base), statistics.median(pr)
    f = b / a if a else (1.0 if not b else float('inf'))
    over = f > 1.10 and b - a > room
    if wait and a < .05 and b < .05 and over and round(b - a, 4) < .010:
        word = 'REPORTED'
    elif not over:
        word = 'PASS'
    else:
        word = 'FAIL' if min(pr) > max(base) else 'NOT DECIDED'
    VERDICTS.append(word)
    print(f'RESULT {name}: {word}, base {a:.6g} -> pr {b:.6g} {unit}, factor {f:.3f}, at most 1.10; turn by turn base {base}, pr {pr}', flush=True)


def wrong(name, text):
    VERDICTS.append('FAIL')
    print(f'RESULT {name}: FAIL, {text}', flush=True)


def end(extra_ok=True):
    word = 'FAIL' if 'FAIL' in VERDICTS else 'NOT DECIDED' if 'NOT DECIDED' in VERDICTS or not VERDICTS else 'PASS'
    print(f'RESULT overall: {word}, {len(VERDICTS)} lines, {VERDICTS.count("PASS")} pass, {VERDICTS.count("REPORTED")} reported', flush=True)
    sys.exit(0 if word == 'PASS' else 1)
END_OF_JUDGE
step "a copy of this repository with a type to change"
R=$U/src/repo; mkdir -p $R
if [ "${SMOKE:-0}" = 1 ]; then   # a small repository, to run the whole path once before the long job
  git clone -q --depth 1 --branch v1.8.1 https://github.com/spf13/cobra $U/src/cobra; git -C $U/src/cobra archive --format=tar HEAD | tar -x -C $R
else git -C $W/base archive --format=tar "$BASE" | tar -x -C $R; fi
mkdir -p $R/internal/upgate
printf 'package upgate\n\n// Shape is implemented by Gate.\ntype Shape interface {\n\tArea() int\n\tName() string\n}\n\ntype Gate struct{ n int }\n\nfunc (g *Gate) Name() string {\n\treturn "gate"\n}\n\nfunc (g *Gate) upbody() int {\n\treturn 1000\n}\n' > $R/internal/upgate/types.go
printf 'package upgate\n\nfunc (g *Gate) Area() int {\n\treturn 1\n}\n\nfunc (g *Gate) upmore() int {\n\treturn 1000\n}\n\nfunc (g *Gate) Extra1000() int {\n\treturn 1\n}\n' > $R/internal/upgate/more.go
printf 'package upgate\n' > $R/internal/upgate/marker.go
(cd $R && git init -q -b main && $G add -A -f && $G commit -qm "a copy")
step "the measurement"
cat > $U/t/main.py <<'END_OF_PY'
import math, os, signal, sys, time
sys.path.insert(0, os.environ['U'] + '/t')
from lib import *

AGENTS, SAVES, TURNS, REPS = (2, 2, 2, 1) if os.environ.get('SMOKE') == '1' else (32, 4, 4, 5)
TYPES, MORE = 'internal/upgate/types.go', 'internal/upgate/more.go'
SPLIT = ('before_lock_ms', 'path_lock_wait_ms', 'checks_ms', 'commit_ms', 'admit_ms', 'await_ms', 'total_ms')
BAD = []


def line(n):
    return f'func (g *Gate) Extra{n}() int {{'


def p95(v):
    v = sorted(v)
    return v[max(0, math.ceil(.95 * len(v)) - 1)] if v else 0


class Agent:
    def __init__(self, b, root, probe, sign):
        self.root, self.m, self.n = root, Mcp(b, 'gate-test', root, GORTEX_TOOLS='core'), 1000
        text = wait_for(self.m, 'search_symbols', {'query': probe, 'limit': 5}, sign, 1800)
        self.prefix = re.search(r'([\w./-]*)' + re.escape(sign), text)[1]

    def search(self, name):
        return f'Gate.{name}' in self.m.tool('search_symbols', {'query': name, 'limit': 5}, 120)[1]

    def save(self):
        """one rename of a method, read back through search_symbols; times in seconds, stamps in ns"""
        n = self.n
        out = {'root': str(self.root), 'query': f'Extra{n + 1}', 't0': time.time_ns(), 'bad': '', 'back': None, 'first_search': None, 'calls': 0}
        t = time.time()
        err, text = self.m.tool('edit_file', {'path': str(self.root / MORE), 'old_string': line(n), 'new_string': line(n + 1)}, 300)
        out['ack'] = time.time() - t
        out['t_ack'] = time.time_ns()
        if err:
            out['bad'] = text[:300]
        else:
            self.n = n + 1
            while time.time() - t < 120:
                s = time.time()
                got = self.search(f'Extra{n + 1}')
                out['calls'] += 1
                if out['first_search'] is None:
                    out['first_search'] = time.time() - s
                if got:
                    out['back'] = time.time() - t
                    break
                time.sleep(.02)
            else:
                out['bad'] = 'never read back'
        out['t_end'] = time.time_ns()
        return out


class Side:
    def __init__(self, v):
        self.v, self.read, self.armed = v, 0, 0
        self.b = b = Box(v, ['repo'])
        b.go = False
        (b.home / '.gortex').mkdir()
        (b.home / '.gortex/config.yaml').write_text(f'repos:\n  - path: {b.path("repo")}\n    name: repo\n    workspace: demo\n')
        b.install(v)
        (KEEP / v).mkdir(parents=True, exist_ok=True)
        self.diag = KEEP / v / 'diag.jsonl'
        self.d = Daemon(b, v, GORTEX_DIAG_LOG=str(self.diag))
        if self.d.r.rc:
            raise Fail(f'{v} did not start: ' + short(self.d.r, 600))
        time.sleep(10)
        track(b, 'repo')
        say(f'{v}: indexed, quiet after', quiet(b, self.d, 2400, 15), 's')   # not settled(): without a go command the type check of this repository stays owed
        print(f'RESULT {v}, work still owed after the first index (recorded): {json.dumps(outstanding(b))}', flush=True)
        link_kinds(b, f'{v} after the first index')
        trees = []
        for k in range(AGENTS):
            root = b.repos / f'tree{k}'
            b.git(b.path('repo'), 'worktree', 'add', '-q', '-b', f'work{k}', str(root))
            (root / 'internal/upgate/marker.go').write_text(f'package upgate\n\nfunc upmarker{k}x() {{}}\n')
            b.git(root, 'commit', '-qam', 'a commit of its own')
            trees.append(root)
        t = time.time()
        self.agents = [Agent(b, root, f'upmarker{k}x', f'internal/upgate/marker.go::upmarker{k}x') for k, root in enumerate(trees)]
        say(f'{v}: {AGENTS} worktrees answer after {time.time() - t:.0f} s')
        say(f'{v}: quiet after the worktrees', quiet(b, self.d, 2400, 15), 's')

    def lines(self):
        """the diag lines written since the last call"""
        if not self.diag.exists():
            return []
        with open(self.diag, 'rb') as f:
            f.seek(self.read)
            data = f.read()
        end = data.rfind(b'\n') + 1
        self.read += end
        return [json.loads(x) for x in data[:end].decode(errors='replace').splitlines()]

    def implementations(self):
        a = self.agents[0]
        err, text = a.m.tool('find_implementations', {'id': f'{a.prefix}{TYPES}::Shape'}, 120)
        return 'error: ' + text[:200] if err else 'Gate' in text


def match(save, lines):
    """puts the lines of one save's own calls into it"""
    mine = [x for x in lines if x['msg'] == 'diag search' and x['root'] == save['root'] and x['query'] == save['query'] and save['t0'] <= x['start_ns'] <= save['t_end']]
    edit = [x for x in lines if x['msg'] == 'diag edit' and x['path'] == f'{save["root"]}/{MORE}' and save['t0'] <= x['start_ns'] <= save['t_ack']]
    ranked = [x for x in lines if x['msg'] == 'diag search' and x['outcome'] == 'ranked' and x['query'] == save['query'] and save['t0'] <= x['start_ns'] <= save['t_end']]   # a ranked search reads no files and carries no root
    save['lines'], save['ranked_lines'] = len(mine), len(ranked)
    save['outcomes'] = dict(Counter(x['outcome'] for x in mine))
    save['scan_s'] = sum(x['scan_ms'] for x in mine) / 1000
    save['indexed_s'] = sum(x['indexed_ms'] for x in mine) / 1000
    save['edit'] = {k: edit[0][k] for k in SPLIT} if edit else None
    if save['back'] is not None:
        save['remainder'] = save['back'] - save['scan_s']
        save['remainder_without_both'] = save['remainder'] - save['indexed_s']


def lock_waits(v, turn):
    """what the daemon log itself says about lock waits in this turn (the daemon log drops repeated messages)"""
    got = {}
    for f in (KEEP / v).glob(f'{turn}.daemon.log'):
        for x in open(f, errors='replace'):
            if 'lock_wait' in x or 'cycle_lock' in x:
                try:
                    j = json.loads(x)
                except ValueError:
                    continue
                for k, val in j.items():
                    if ('lock_wait' in k or 'cycle_lock' in k) and isinstance(val, (int, float)) and val:
                        ms = val if k.endswith('_ms') else val * 1000
                        n, total, top = got.get(k, (0, 0, 0))
                        got[k] = (n + 1, round(total + ms, 1), round(max(top, ms), 1))
    return {k: {'lines': n, 'total_ms': t, 'max_ms': m} for k, (n, t, m) in got.items()}


def keep_saves(label, saves):
    with open(KEEP / 'saves.jsonl', 'a') as f:
        for s in saves:
            f.write(json.dumps({'label': label, **s}) + '\n')


def phase(side, turn, saves_each):
    rest(side.d)
    side.lines()
    out, c0 = [], side.d.cpu()

    def work(a):
        for _ in range(saves_each):
            out.append(a.save())
            time.sleep(1)
    threads = [threading.Thread(target=work, args=(a,)) for a in side.agents]
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    calm = rest(side.d)
    cpu = side.d.cpu() - c0
    side.d.keep()
    lines = side.lines()
    for s in out:
        match(s, lines)
    keep_saves(f'{turn}-{side.v}', out)
    done = [s for s in out if s['back'] is not None]
    bad = [s['bad'] for s in out if s['back'] is None]
    total = len(side.agents) * saves_each
    worst = [s for s in out if s['ack'] >= p95([x['ack'] for x in out]) and s['edit']]
    outcomes = Counter()
    for s in out:
        outcomes.update(s['outcomes'])
    row = {'saves': len(done), 'of': total, 'answered_p95': round(p95([s['ack'] for s in out]), 4), 'read_back_p95': round(p95([s['back'] for s in done]), 4),
           'remainder_p95': round(p95([s['remainder'] for s in done]), 4), 'remainder_without_both_p95': round(p95([s['remainder_without_both'] for s in done]), 4),
           'answered_median': round(statistics.median(s['ack'] for s in out), 4), 'read_back_median': round(statistics.median(s['back'] for s in done), 4) if done else 0,
           'remainder_median': round(statistics.median(s['remainder'] for s in done), 4) if done else 0,
           'searches_per_save_median': statistics.median(s['calls'] for s in out), 'search_outcomes': dict(outcomes),
           'scan_s_per_save_mean': round(sum(s['scan_s'] for s in out) / total, 4), 'indexed_s_per_save_mean': round(sum(s['indexed_s'] for s in out) / total, 4),
           'saves_without_a_search_line': sum(not s['lines'] and not s['ranked_lines'] for s in out), 'saves_without_an_edit_line': sum(not s['edit'] for s in out),
           'processor_s_per_save': round(cpu / total, 4), 'came_to_rest': calm, 'bad': bad[:3]}
    print(f'PHASE {side.v} {turn}', json.dumps(row), flush=True)
    every = {k: round(p95([s['edit'][k] for s in out if s['edit']]), 1) for k in SPLIT}
    top = {k: round(statistics.mean([s['edit'][k] for s in worst]), 1) if worst else 0 for k in SPLIT}
    print(f'RESULT {turn} {side.v}, edit waits in ms (recorded): p95 of each step over all saves {json.dumps(every)}; mean of each step in the {len(worst)} slowest answers {json.dumps(top)}; '
          f'lock waits in the daemon log {json.dumps(lock_waits(side.v, turn))}', flush=True)
    return row


def arm(side, a):
    """makes the 30 s memory. A rename first, because only a view behind the disk reads files; then one search whose daemon stands still for 6 s, so that the 5 s limit of its scan runs out"""
    for attempt, delay in enumerate((.03, .01, .06, .005, .15), 1):
        err, text = a.m.tool('edit_file', {'path': str(a.root / MORE), 'old_string': line(a.n), 'new_string': line(a.n + 1)}, 300)
        if err:
            raise Fail(f'{side.v}: the rename before the slow search failed: {text[:300]}')
        a.n += 1
        side.lines()
        t = threading.Thread(target=lambda: a.search(f'Extra{a.n}'))
        t.start()
        time.sleep(delay)
        os.kill(side.d.pid, signal.SIGSTOP)
        try:
            time.sleep(6)
        finally:
            os.kill(side.d.pid, signal.SIGCONT)
        side.armed = time.time()
        t.join()
        got = [x['outcome'] for x in side.lines() if x['msg'] == 'diag search' and x['root'] in (str(a.root), '')]
        end = time.time() + 20
        while not a.search(f'Extra{a.n}') and time.time() < end:
            time.sleep(.1)
        if 'cut' in got or 'skipped' in got:
            return attempt
        say(f'{side.v}: the search was not cut (stopped {delay} s after sending): {got}')
    return 0


def one_save(side, scan, rep):
    a = side.agents[0]
    tries = None
    if scan:
        time.sleep(max(0, side.armed + 32 - time.time()))
        rest(side.d, 60, 5)
    else:
        time.sleep(max(0, side.armed + 32 - time.time()))   # each arm starts a window of its own
        rest(side.d, 60, 5)
        tries = arm(side, a)
        rest(side.d, 15, 2)
    side.lines()
    c0 = side.d.cpu()
    s = a.save()
    s['cpu_until_read_back_s'] = round(side.d.cpu() - c0, 2)
    rest(side.d, 120, 5)
    s['cpu_until_calm_s'] = round(side.d.cpu() - c0, 2)
    match(s, side.lines())
    s.update({'scan': scan, 'rep': rep, 'arm_tries': tries})
    keep_saves(f'one-{side.v}', [s])
    if s['back'] is None:
        BAD.append(f'one agent, {side.v}: {s["bad"]}')
    return s


def one_agent(sides):
    got = {(v, scan): [] for v in sides for scan in (True, False)}
    for rep in range(REPS):
        for scan in (True, False):
            for v in ('base', 'pr') if rep % 2 == 0 else ('pr', 'base'):
                s = one_save(sides[v], scan, rep)
                got[v, scan].append(s)
                print('ONE', v, 'with the scan' if scan else 'scan skipped', json.dumps({k: s[k] for k in ('ack', 'first_search', 'back', 'calls', 'outcomes', 'scan_s', 'indexed_s', 'cpu_until_read_back_s', 'cpu_until_calm_s', 'arm_tries')}), flush=True)
    for (v, scan), rows in got.items():
        want = 'ran' if scan else 'skipped'
        good = [s for s in rows if s['back'] is not None and set(s['outcomes']) == {want}]
        med = {k: round(statistics.median(s[k] for s in good), 4) for k in ('ack', 'first_search', 'back', 'scan_s', 'indexed_s', 'cpu_until_read_back_s', 'cpu_until_calm_s')} if good else {}
        print(f'RESULT one agent, rename then search_symbols, {v}, {"with the scan" if scan else "scan skipped by the 30 s memory"} (recorded): {len(good)} of {len(rows)} repetitions had only "{want}" searches; '
              f'medians of those {json.dumps(med)}; outcomes of all {json.dumps([s["outcomes"] for s in rows])}', flush=True)


try:
    sides = {v: Side(v) for v in ('base', 'pr')}
    first = {v: s.implementations() for v, s in sides.items()}
    for v, s in sides.items():
        warm = phase(s, f'warm-{v}', 1)   # once through before anything counts
        if not warm['saves']:
            raise Fail(f'{v}: no save was read back: {warm}')
    rows = {'base': [], 'pr': []}
    last = 0
    for i in range(TURNS):
        t = time.time()
        if i > 1 and left() < 1.2 * last + 1200:
            say(f'no time for turn {i + 1}')
            break
        for v in ('base', 'pr') if i % 2 == 0 else ('pr', 'base'):
            mark(f'turn{i + 1}-{v}')
            rows[v].append(phase(sides[v], f'turn{i + 1}-{v}', SAVES))
        last = time.time() - t
    ok = True
    turns = min(len(rows['base']), len(rows['pr']))
    for key, label, judged in (('remainder_p95', 'remainder (read-back minus the scans of its own searches), p95', True), ('answered_p95', 'answered, p95', True),
                               ('read_back_p95', 'read back as measured, p95', False), ('remainder_without_both_p95', 'remainder also without the second read, p95', False),
                               ('processor_s_per_save', 'processor time per save', False)):
        a, c = ([r[key] for r in rows[v][:turns]] for v in ('base', 'pr'))
        x, y = statistics.median(a), statistics.median(c)
        passed = y <= max(1.10 * x, x + .010)
        ok &= passed or not judged
        word = ('PASS' if passed else 'FAIL') if judged else '(recorded)'
        print(f'RESULT C3 32 agents, {label}: {word}, base {x:.4f} s, pr {y:.4f} s, factor {y / x if x else 0:.3f}, difference {y - x:+.4f} s; {turns} turns a side, turn by turn base {a}, pr {c}', flush=True)
    for v in rows:
        outcomes = Counter()
        for r in rows[v][:turns]:
            outcomes.update(r['search_outcomes'])
            if r['bad'] or r['saves'] < r['of']:
                BAD.append(f'{v}: {r["saves"]} of {r["of"]} read back: {r["bad"][:1]}')
            if r['saves_without_a_search_line']:
                BAD.append(f'{v}: {r["saves_without_a_search_line"]} saves with no search line, their scan time is unknown')
        print(f'RESULT C3 32 agents, searches by outcome, {v} (recorded): {json.dumps(dict(outcomes))}', flush=True)
    after = {v: s.implementations() for v, s in sides.items()}
    print(f'RESULT Gate still implements Shape (recorded): before the saves {first}, after {after}', flush=True)
    if first['pr'] is True and after['pr'] is not True:
        BAD.append(f'implements link of pr: there before the saves, later {after["pr"]}')
    mark('one-agent')
    try:   # recorded only: whatever happens here, the lines above stand
        one_agent(sides)
    except Exception as e:
        print(f'RESULT one agent (recorded): stopped by {type(e).__name__}: {str(e)[:300]}', flush=True)
    for v, s in sides.items():
        link_kinds(s.b, f'{v} after the saves')
        for a in s.agents:
            a.m.close()
        s.d.stop()
    for x in BAD:
        print('RESULT wrong:', x, flush=True)
    print(f'RESULT overall: {"PASS" if ok and not BAD and turns >= 2 else "FAIL"}, {turns} turns a side', flush=True)
finally:
    quit_all()
END_OF_PY
export W
python3 $U/t/main.py
