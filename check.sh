#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
base=39ee5ecfaed91200dd9fc1113c1b347d1ccded24
tree=aa4bdee87d296a93c8251eeb42351fdda1ed4e7b
pins='3552:db28ef48fb5f4b7720b7bf94de19dba0a960e1e2 3554:0d4afcd0336db7841601b4c95aaff7bf53393696 3555:885196dbadffd322129b1014d6f8780309904c0f 3556:401ed1bee796cc496485fae8684e04a8104d9ab7 3657:cda5cee8c1a3cd13da5e4343e7cb757b34968898 3551:e86e947986f2b3c3ff361689fbe1ef070bbd7891'
workspace="$RUNNER_TEMP/combined"
validation="$RUNNER_TEMP/validation"
mkdir -p "$validation/bin"
git worktree add -q --detach "$workspace" "$base"
cd "$workspace"
for entry in $pins; do
  number="${entry%%:*}"
  pin="${entry#*:}"
  git fetch -q origin "+refs/pull/$number/head:refs/remotes/pr/$number"
  test "$(git rev-parse "refs/remotes/pr/$number")" = "$pin"
  git -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false merge -q --no-ff --no-edit "$pin"
done
printf '%s' 'diff --git a/internal/mcp/facade_arg_guard_test.go b/internal/mcp/facade_arg_guard_test.go
index b324c2750..f208473d2 100644
--- a/internal/mcp/facade_arg_guard_test.go
+++ b/internal/mcp/facade_arg_guard_test.go
@@ -23,2 +23 @@ func facadeGuardSpec(t *testing.T, srv *Server, facade, operation string) facade
-// The #597 call on the surface most named clients use: the read still runs by
-// default, but the caller learns that line_range did nothing.
+// read.file validates its window options before the general argument guard.
@@ -34,5 +33,9 @@ func TestFacadeUnknownOptionE2E(t *testing.T) {
-	t.Setenv(toolArgGuardEnv, "")
-	text := guardResultText(guardE2ECall(t, srv, ctx, 2, "read", args(unknown)))
-	require.Contains(t, text, "func helper", "the warn default still runs the read")
-	require.Contains(t, text, "_ignored_options: options.line_range — not options of read.file")
-	require.Contains(t, text, "options.offset", "the rider names the option that would have worked")
+	for i, mode := range []string{"", "off", "reject"} {
+		t.Setenv(toolArgGuardEnv, mode)
+		res := guardE2ECall(t, srv, ctx, 2+i, "read", args(unknown))
+		text := guardResultText(res)
+		require.True(t, res.IsError, "guard mode %q: %s", mode, text)
+		require.Contains(t, text, "options.line_range")
+		require.Contains(t, text, "offset/limit")
+		require.NotContains(t, text, "func helper")
+	}
@@ -40 +43 @@ func TestFacadeUnknownOptionE2E(t *testing.T) {
-	res := guardE2ECall(t, srv, ctx, 3, "read", args(map[string]any{"offset": 1, "limit": 2}))
+	res := guardE2ECall(t, srv, ctx, 5, "read", args(map[string]any{"offset": 1, "limit": 2}))
@@ -43,9 +45,0 @@ func TestFacadeUnknownOptionE2E(t *testing.T) {
-
-	t.Setenv(toolArgGuardEnv, "off")
-	require.NotContains(t, guardResultText(guardE2ECall(t, srv, ctx, 4, "read", args(unknown))), "_ignored_options")
-
-	t.Setenv(toolArgGuardEnv, "reject")
-	res = guardE2ECall(t, srv, ctx, 5, "read", args(unknown))
-	require.True(t, res.IsError)
-	require.Contains(t, guardResultText(res), "options.line_range")
-	require.NotContains(t, guardResultText(res), "func helper")
@@ -58,2 +52 @@ func TestFacadeUnknownOptionReachesJSONReaders(t *testing.T) {
-
-	res := guardE2ECall(t, srv, ctx, 2, "workspace", map[string]any{
+	args := map[string]any{
@@ -61,5 +54,20 @@ func TestFacadeUnknownOptionReachesJSONReaders(t *testing.T) {
-	})
-	require.False(t, res.IsError, guardResultText(res))
-	var payload map[string]any
-	require.NoError(t, json.Unmarshal([]byte(guardResultText(res)), &payload), "the rider must not break the JSON body")
-	require.Contains(t, payload["ignored_options"], "arguments.mystery")
+	}
+
+	for i, mode := range []string{"", "off", "reject"} {
+		t.Setenv(toolArgGuardEnv, mode)
+		res := guardE2ECall(t, srv, ctx, 2+i, "workspace", args)
+		text := guardResultText(res)
+		if mode == "reject" {
+			require.True(t, res.IsError, text)
+			require.Contains(t, text, "arguments.mystery")
+			continue
+		}
+		require.False(t, res.IsError, text)
+		var payload map[string]any
+		require.NoError(t, json.Unmarshal([]byte(text), &payload), "the response must remain valid JSON")
+		if mode == "off" {
+			require.NotContains(t, payload, "ignored_options")
+		} else {
+			require.Contains(t, payload["ignored_options"], "arguments.mystery")
+		}
+	}
' | git apply --index --unidiff-zero -
git -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false commit -qm 'Validate both file-read and facade guards'
test "$(git rev-parse HEAD^{tree})" = "$tree"
git diff --check "$base" HEAD
mapfile -d '' -t gofiles < <(git diff --name-only --diff-filter=ACMRT -z "$base" HEAD -- '*.go')
test -z "$(gofmt -l "${gofiles[@]}")"
names=$(git diff --function-context "$base" HEAD -- 'internal/mcp/*_test.go' | awk '/^[ +]func Test[A-Za-z0-9_]+[(]/ {sub(/^[ +]func /,""); sub(/[(].*/,""); print}' | sort -u | paste -sd '|' -)
test -n "$names"
race=(-race -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc/...=-race=false)
tags="gortex_mcp_sharded,gortex_mcp_shard$PART"
go vet -tags "$tags" ./internal/graphpath/ ./internal/mcp/
go test -trimpath "${race[@]}" -tags "$tags" ./internal/mcp/ -run "^($names)\$" -count=1 -timeout 45m
if [[ "$PART" = 1 ]]; then
  go vet ./internal/... ./cmd/...
  go test -trimpath "${race[@]}" ./internal/graphpath/ -count=1 -timeout 20m
  go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0
  "$(go env GOPATH)/bin/golangci-lint" run --allow-parallel-runners ./internal/graphpath/ ./internal/mcp/
else
  go build -trimpath -buildvcs=false -o "$validation/bin/b78" ./cmd/gortex/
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

' >"$validation/portable_links.py"
  printf '%s' 'from pathlib import Path
import json
import selectors
import subprocess
import sys
import time

root = Path(__file__).parent
sys.path.insert(0,str(root))
import portable_links as links


fixture = root / "facade-3657-fixture"
fixture.mkdir(exist_ok=True)
(fixture / "go.mod").write_text("module example.invalid/fixture\n\ngo 1.27\n")
source = "package fixture\n\nfunc First() string {\n  return \"first\"\n}\n\nfunc Last() string {\n  return \"end marker\"\n}\n"
(fixture / "fixture.go").write_text(source)
run = root / "run-pr3657-facade-runtime"
run.mkdir()
port = int(sys.argv[1])
binary = str(root / "bin/b78")
d = links.Daemon(run, binary, port, [("one", fixture)])

def restart(mode):
    d.stop()
    d.env["GORTEX_TOOL_ARG_GUARD"] = mode
    d.log = (run / "stdout.txt").open("a")
    d.p = subprocess.Popen(
        [binary, "daemon", "start", "--backend-path", str(d.store), "--http-addr", f"127.0.0.1:{port}"],
        cwd=d.root, env=d.env, stdin=subprocess.DEVNULL, stdout=d.log, stderr=subprocess.STDOUT,
    )
    d.settle(5)

def test(mode):
    with (run / f"{mode or '"'"'warn'"'"'}-client.log").open("w") as log, subprocess.Popen(
        [binary, "mcp", "--proxy", "--tools", "facade-v1"], cwd=d.repo, env=d.env,
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=log, text=True, bufsize=1,
    ) as client:
        seq = 0
        def call(method, params, notification=False):
            nonlocal seq
            seq += 1
            obj = {"jsonrpc":"2.0", "method":method, "params":params}
            if not notification:
                obj["id"] = seq
            client.stdin.write(json.dumps(obj) + "\n")
            client.stdin.flush()
            if notification:
                return None
            deadline = time.monotonic() + 70
            selector = selectors.DefaultSelector()
            selector.register(client.stdout, selectors.EVENT_READ)
            try:
                while time.monotonic() < deadline:
                    if not selector.select(max(0, deadline - time.monotonic())):
                        break
                    raw = client.stdout.readline()
                    if not raw:
                        break
                    try:
                        out = json.loads(raw)
                    except ValueError:
                        continue
                    if out.get("id") == seq:
                        if "error" in out:
                            raise RuntimeError(out["error"])
                        return out["result"]
            finally:
                selector.close()
            raise RuntimeError(f"No response to {method}")
        call("initialize", {"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"move-reproduction","version":"1.0"}})
        call("notifications/initialized", {}, notification=True)

        assert "read" in {x["name"] for x in call("tools/list", {})["tools"]}
        args = {"operation":"file","target":{"file":"fixture.go"},"options":{"line_range":[1,2]}}
        baseline_args = {key: value for key, value in args.items() if key != "options"}
        def tool(name, arguments):
            result = call("tools/call", {"name": name, "arguments": arguments})
            blocks = result.get("content") or []
            body = "\n".join(block.get("text", "") for block in blocks)
            return result, body
        valid_res, valid_text = tool("read", {**baseline_args,"options":{"offset":1,"limit":2}})
        assert not valid_res.get("isError"), valid_text
        assert "end marker" not in valid_text and "_ignored_options" not in valid_text, valid_text
        res, unknown = tool("read", args)
        assert res.get("isError") and "options.line_range" in unknown and "end marker" not in unknown, unknown
        graph_res, graph = tool("workspace", {"operation":"graph","arguments":{"example_extra":True},"output":{"format":"json"}})
        if mode == "reject":
            assert graph_res.get("isError") and "example_extra" in graph, graph
        elif mode == "off":
            assert not graph_res.get("isError") and "ignored_options" not in graph, graph
        else:
            assert not graph_res.get("isError"), graph
            graph_payload = json.loads(graph)
            assert "example_extra" in graph_payload["ignored_options"], graph_payload
        print("mode", mode or "warn", "passed", flush=True)
        client.stdin.close()
        client.wait(timeout=10)

try:
    test("")
    restart("off")
    test("off")
    restart("reject")
    test("reject")
    print("RESULT all three modes passed through the real MCP client", flush=True)
finally:
    d.stop()
' >"$validation/b78-smoke.py"
  python3 -I "$validation/b78-smoke.py" 29543
fi
printf "RESULT combined check part %s passed\n" "$PART"
