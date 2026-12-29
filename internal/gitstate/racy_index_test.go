package gitstate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// makeRacyIndexRepo commits files files whose modification time is one past
// instant, records that stat in the index, then stamps the index file with
// that same instant: every entry's recorded mtime now equals the index's own,
// which is exactly the racily clean state a fresh `git worktree add` leaves.
func makeRacyIndexRepo(t *testing.T, files int) string {
	t.Helper()
	repo := dirtyContentRepo(t)
	body := strings.Repeat("racily clean content line\n", 600)
	for i := 0; i < files; i++ {
		dirtyContentWrite(t, repo, fmt.Sprintf("pkg/f%04d.txt", i), body)
	}
	dirtyContentGit(t, repo, "add", "-A")
	dirtyContentGit(t, repo, "commit", "-q", "-m", "files")
	// Racy refresh is a per-path stat/content check. Keep every regular file
	// and its full 600-line payload, but share one blob: creating hundreds of
	// unrelated loose objects is not part of the refresh contract.
	staged := dirtyContentGit(t, repo, "ls-files", "--stage", "-z", "--", "pkg")
	entries := strings.Split(strings.TrimSuffix(staged, "\x00"), "\x00")
	if len(entries) != files {
		t.Fatalf("racy fixture has %d index entries, want %d", len(entries), files)
	}
	objects := make(map[string]bool)
	for i, entry := range entries {
		parts := strings.SplitN(entry, "\t", 2)
		if len(parts) != 2 {
			t.Fatalf("invalid fixture index entry %q", entry)
		}
		metadata := strings.Fields(parts[0])
		wantPath := fmt.Sprintf("pkg/f%04d.txt", i)
		if len(metadata) != 3 || metadata[0] != "100644" || !isOID(metadata[1]) || metadata[2] != "0" || parts[1] != wantPath {
			t.Fatalf("unexpected fixture index entry %q for %s", entry, wantPath)
		}
		objects[metadata[1]] = true
		info, err := os.Lstat(filepath.Join(repo, filepath.FromSlash(parts[1])))
		if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(body)) {
			t.Fatalf("fixture path %s is not a complete regular payload: info=%v err=%v", parts[1], info, err)
		}
	}
	if len(objects) != 1 {
		t.Fatalf("racy fixture has %d content objects, want one shared blob", len(objects))
	}
	t.Logf("racy fixture: %d independent regular paths, one content object, %d bytes/path", files, len(body))
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	err := filepath.WalkDir(repo, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.Contains(path, string(filepath.Separator)+".git"+string(filepath.Separator)) {
			return err
		}
		return os.Chtimes(path, past, past)
	})
	if err != nil {
		t.Fatal(err)
	}
	dirtyContentGit(t, repo, "update-index", "-q", "--refresh")
	if err := os.Chtimes(filepath.Join(repo, ".git", "index"), past, past); err != nil {
		t.Fatal(err)
	}
	return repo
}

var refreshIndexTrace = regexp.MustCompile(`performance: ([0-9.]+) s:\s+refresh index`)

// statusRefreshSeconds runs the daemon's own status (no optional locks, so
// nothing is written back) and returns git's "refresh index" time.
func statusRefreshSeconds(t *testing.T, repo string) float64 {
	t.Helper()
	cmd := exec.Command("git", "-C", repo, "--no-optional-locks", "status", "--porcelain=v2", "-z", "--untracked-files=all")
	cmd.Env = append(os.Environ(), "GIT_TRACE_PERFORMANCE=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	var trace bytes.Buffer
	cmd.Stderr = &trace
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("status: %v\n%s", err, trace.Bytes())
	}
	if len(out) != 0 {
		t.Fatalf("status reported a changed fixture: %q", out)
	}
	match := refreshIndexTrace.FindSubmatch(trace.Bytes())
	if match == nil {
		t.Fatalf("no refresh-index trace in:\n%s", trace.Bytes())
	}
	seconds, err := strconv.ParseFloat(string(match[1]), 64)
	if err != nil {
		t.Fatal(err)
	}
	return seconds
}

// racyFixtureContent records every independent path and its complete payload.
// Index stat fields may change during healing; staged modes/OIDs/paths and source
// bytes must not.
func racyFixtureContent(t *testing.T, repo string, files int) [sha256.Size]byte {
	t.Helper()
	hash := sha256.New()
	for i := 0; i < files; i++ {
		path := fmt.Sprintf("pkg/f%04d.txt", i)
		body, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = hash.Write([]byte(path + "\x00"))
		_, _ = hash.Write(body)
	}
	var result [sha256.Size]byte
	copy(result[:], hash.Sum(nil))
	return result
}

// A racily clean index makes every status hash every tracked file, and the
// daemon's statuses never write the refreshed index back, so it stays slow.
// RefreshRacyIndex detects it from the index file and heals it with one
// locked refresh. Preserve timings as diagnostics; correctness is the actual
// index transition with clean status and unchanged staged/source content.
func TestRefreshRacyIndexHealsARacilyCleanCheckout(t *testing.T) {
	repo := makeRacyIndexRepo(t, 800)
	s := dirtyContentSampler(t, repo)
	staged := dirtyContentGit(t, repo, "ls-files", "--stage", "-z")
	content := racyFixtureContent(t, repo, 800)
	report := s.RacyIndex()
	if !report.Known || report.Racy < 800 || !report.NeedsRefresh() {
		t.Fatalf("racy fixture not detected: %+v", report)
	}
	slow := min(statusRefreshSeconds(t, repo), statusRefreshSeconds(t, repo))
	// The daemon's own status does not heal it.
	if again := s.RacyIndex(); !again.NeedsRefresh() {
		t.Fatalf("a no-optional-locks status healed the index: %+v", again)
	}

	before, after, ran, err := s.RefreshRacyIndex(context.Background())
	if err != nil || !ran {
		t.Fatalf("refresh: ran=%v err=%v", ran, err)
	}
	if before.Racy < 800 || after.NeedsRefresh() {
		t.Fatalf("refresh did not heal the index: before=%+v after=%+v", before, after)
	}
	fast := max(statusRefreshSeconds(t, repo), statusRefreshSeconds(t, repo))
	t.Logf("refresh index: %.4fs racily clean, %.4fs after the refresh", slow, fast)
	if got := dirtyContentGit(t, repo, "ls-files", "--stage", "-z"); got != staged {
		t.Fatal("healing changed staged modes, object IDs, or paths")
	}
	if got := racyFixtureContent(t, repo, 800); got != content {
		t.Fatal("healing changed source content")
	}
	if _, _, ranAgain, err := s.RefreshRacyIndex(context.Background()); ranAgain || err != nil {
		t.Fatalf("a healthy index was refreshed again: ran=%v err=%v", ranAgain, err)
	}
}

// A healthy index is left alone, and a locked one is not waited for.
func TestRefreshRacyIndexSkipsHealthyAndLockedIndexes(t *testing.T) {
	healthy := dirtyContentRepo(t)
	time.Sleep(1100 * time.Millisecond) // past the index's own second
	dirtyContentGit(t, healthy, "update-index", "-q", "--refresh")
	if _, _, ran, err := dirtyContentSampler(t, healthy).RefreshRacyIndex(context.Background()); ran || err != nil {
		t.Fatalf("healthy index: ran=%v err=%v", ran, err)
	}

	racy := makeRacyIndexRepo(t, 20)
	lock := filepath.Join(racy, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s := dirtyContentSampler(t, racy)
	if _, _, _, err := s.RefreshRacyIndex(context.Background()); !errors.Is(err, ErrIndexLocked) {
		t.Fatalf("locked index: %v, want ErrIndexLocked", err)
	}
	if !s.RacyIndex().NeedsRefresh() {
		t.Fatal("a locked index was written")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if _, after, ran, err := s.RefreshRacyIndex(context.Background()); !ran || err != nil || after.NeedsRefresh() {
		t.Fatalf("retry after the lock: ran=%v err=%v after=%+v", ran, err, after)
	}
}

// The refresh never makes a sample wait and never runs beside an edit's
// sample: it takes no sampling lease (a background sample holding it does not
// stop it), and it does not start while an urgent sample holds the lease.
func TestRefreshRacyIndexYieldsToAnEditsSampleOnly(t *testing.T) {
	repo := makeRacyIndexRepo(t, 20)
	s := dirtyContentSampler(t, repo)

	urgent, err := s.acquire(WithUrgentSample(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ran, err := s.RefreshRacyIndex(context.Background()); ran || !errors.Is(err, ErrRefreshYielded) {
		urgent()
		t.Fatalf("refresh beside an edit's sample: ran=%v err=%v", ran, err)
	}
	urgent()

	background, err := s.Hold(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer background()
	done := make(chan error, 1)
	go func() {
		_, _, _, err := s.RefreshRacyIndex(context.Background())
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the refresh waited for a background sample's lease")
	}
	if s.RacyIndex().NeedsRefresh() {
		t.Fatal("the refresh did not heal the index")
	}
}

// gitDirNames lists the checkout's git folder, where the refresh works.
func gitDirNames(t *testing.T, repo string) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(repo, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return strings.Join(names, " ")
}

// Git holds the lock on the index it refreshes until every file is hashed. A
// commit in that time must succeed, and the refresh must not undo it.
func TestRefreshRacyIndexLetsAnotherCommitThrough(t *testing.T) {
	repo := makeRacyIndexRepo(t, 20)
	s := dirtyContentSampler(t, repo)
	names := gitDirNames(t, repo)
	refresh := s.refreshRun
	s.refreshRun = func(ctx context.Context, root, index string, args ...string) ([]byte, error) {
		out, err := refresh(ctx, root, index, args...)
		lock, lockErr := os.OpenFile(index+".lock", os.O_CREATE|os.O_EXCL, 0o600) // as git does
		if lockErr != nil {
			t.Fatal(lockErr)
		}
		_ = lock.Close()
		dirtyContentWrite(t, repo, "own.txt", "the user's\n")
		dirtyContentGit(t, repo, "add", "own.txt")
		dirtyContentGit(t, repo, "commit", "-q", "-m", "own")
		_ = os.Remove(index + ".lock")
		return out, err
	}
	if _, _, _, err := s.RefreshRacyIndex(context.Background()); !errors.Is(err, ErrIndexChanged) {
		t.Fatalf("refresh beside a commit: %v, want ErrIndexChanged", err)
	}
	if out := dirtyContentGit(t, repo, "status", "--porcelain"); out != "" {
		t.Fatalf("the refresh replaced the committed index: %q", out)
	}
	if out := dirtyContentGit(t, repo, "ls-files", "own.txt"); strings.TrimSpace(out) != "own.txt" {
		t.Fatalf("the committed file is not in the index: %q", out)
	}
	// COMMIT_EDITMSG is there since the fixture's own commit.
	if got := gitDirNames(t, repo); got != names {
		t.Fatalf("git folder after the refresh: %s, want %s", got, names)
	}
}

// A file changed in the second the index was written, to the same size, looks
// unchanged by its stat data. Git finds it because the index file is not newer.
func TestRefreshRacyIndexKeepsAChangeOfTheSameSecondVisible(t *testing.T) {
	repo := makeRacyIndexRepo(t, 20)
	dirtyContentGit(t, repo, "config", "core.trustctime", "false")
	path := filepath.Join(repo, "pkg", "f0003.txt")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), int(info.Size())), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, _, ran, err := dirtyContentSampler(t, repo).RefreshRacyIndex(context.Background()); !ran || err != nil {
		t.Fatalf("refresh: ran=%v err=%v", ran, err)
	}
	if out := dirtyContentGit(t, repo, "status", "--porcelain"); strings.TrimSpace(out) != "M pkg/f0003.txt" {
		t.Fatalf("status after the refresh: %q, want the changed file", out)
	}
}

// However a refresh fails, the git folder holds what it held before, and a lock
// that someone else took in the meantime.
func TestRefreshRacyIndexLeavesNothingBehind(t *testing.T) {
	interrupted := errors.New("interrupted")
	for _, tc := range []struct {
		name    string
		during  func(t *testing.T, repo, index string, cancel func()) error
		want    error
		foreign bool
	}{
		{name: "git killed", want: interrupted, during: func(t *testing.T, _, index string, _ func()) error {
			if err := os.WriteFile(index+".lock", nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return interrupted
		}},
		{name: "cancelled", want: context.Canceled, during: func(_ *testing.T, _, _ string, cancel func()) error {
			cancel()
			return nil
		}},
		{name: "locked meanwhile", want: ErrIndexLocked, foreign: true, during: func(t *testing.T, repo, _ string, _ func()) error {
			if err := os.WriteFile(filepath.Join(repo, ".git", "index.lock"), []byte("theirs"), 0o600); err != nil {
				t.Fatal(err)
			}
			return nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := makeRacyIndexRepo(t, 20)
			names := gitDirNames(t, repo)
			s := dirtyContentSampler(t, repo)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			refresh := s.refreshRun
			s.refreshRun = func(ctx context.Context, root, index string, args ...string) ([]byte, error) {
				out, err := refresh(ctx, root, index, args...)
				if err == nil {
					err = tc.during(t, repo, index, cancel)
				}
				return out, err
			}
			if _, _, _, err := s.RefreshRacyIndex(ctx); !errors.Is(err, tc.want) {
				t.Fatalf("refresh: %v, want %v", err, tc.want)
			}
			if !s.RacyIndex().NeedsRefresh() {
				t.Fatal("a refresh that failed replaced the index")
			}
			lock := filepath.Join(repo, ".git", "index.lock")
			if tc.foreign {
				if data, err := os.ReadFile(lock); err != nil || string(data) != "theirs" {
					t.Fatalf("another process's lock: %q %v", data, err)
				}
				_ = os.Remove(lock)
			}
			if got := gitDirNames(t, repo); got != names {
				t.Fatalf("git folder after the refresh: %s, want %s", got, names)
			}
		})
	}
}

// With core.splitIndex git writes an index whose only stale entries are the ones
// recorded with size 0 in two files, and with core.fsmonitor it starts a daemon
// that keeps a socket in the git folder.
func TestRefreshRacyIndexDoesNotSplitTheIndex(t *testing.T) {
	repo := makeRacyIndexRepo(t, 20)
	dirtyContentGit(t, repo, "config", "core.trustctime", "false")
	info, err := os.Stat(filepath.Join(repo, "pkg", "f0003.txt"))
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		dirtyContentWrite(t, repo, name, body)
		if err := os.Chtimes(filepath.Join(repo, name), info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
	}
	body, err := os.ReadFile(filepath.Join(repo, "pkg", "f0003.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// Git records a file with size 0 that differs in the index's own second.
	write("pkg/f0003.txt", strings.Repeat("x", len(body)))
	write("new.txt", "new\n")
	dirtyContentGit(t, repo, "add", "new.txt")
	write("pkg/f0003.txt", string(body))
	s := dirtyContentSampler(t, repo)
	if report := s.RacyIndex(); report.Smudged != 1 || report.Racy != 0 {
		t.Fatalf("fixture: %+v, want one entry of size 0 and no racy one", report)
	}
	dirtyContentGit(t, repo, "config", "core.splitIndex", "true")
	dirtyContentGit(t, repo, "config", "core.fsmonitor", "true")
	names := gitDirNames(t, repo)
	if _, after, _, err := s.RefreshRacyIndex(t.Context()); err != nil || !after.Known || after.NeedsRefresh() {
		t.Fatalf("refresh: %+v %v", after, err)
	}
	if got := gitDirNames(t, repo); got != names {
		t.Fatalf("git folder after the refresh: %s, want %s", got, names)
	}
}

// Copies of a killed daemon are removed by the next refresh, one of a running
// daemon and files of other names are not.
func TestRefreshRacyIndexRemovesAbandonedCopies(t *testing.T) {
	repo := makeRacyIndexRepo(t, 20)
	names := gitDirNames(t, repo)
	running := fmt.Sprintf("%s%d-2", indexCopyPrefix, time.Now().Unix())
	kept := []string{running, indexCopyPrefix + "notes", "index.backup"}
	for _, name := range append([]string{indexCopyPrefix + "1700000000-1", indexCopyPrefix + "1700000000-1.lock"}, kept...) {
		dirtyContentWrite(t, repo, ".git/"+name, "copy")
	}
	if _, _, ran, err := dirtyContentSampler(t, repo).RefreshRacyIndex(context.Background()); !ran || err != nil {
		t.Fatalf("refresh: ran=%v err=%v", ran, err)
	}
	for _, name := range kept {
		if err := os.Remove(filepath.Join(repo, ".git", name)); err != nil {
			t.Fatal(err)
		}
	}
	if got := gitDirNames(t, repo); got != names {
		t.Fatalf("git folder after the refresh: %s, want %s", got, names)
	}
}
