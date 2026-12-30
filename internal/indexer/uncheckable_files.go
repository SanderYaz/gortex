package indexer

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/zzet/gortex/internal/graph"
)

// A Go file whose package does not type-check keeps its mark on the re-parse
// ledger, and every start would load the package again for the same result.
// So a failed check leaves a note on the file node, graph.MetaReparseUncheckable:
// the state of the repository's Go text it failed in, and when. A start leaves
// such a file out while that state stands.

// uncheckableRetry bounds how long a note counts. It covers what changes the
// result without a change in the repository: a module downloaded since, another
// Go version, GOFLAGS or build tags.
const uncheckableRetry = 24 * time.Hour

// goTextState names the recorded version of every Go file and of the files
// that select the repository's modules. It is all of them because the error
// can come from another package. It reads no file.
func (idx *Indexer) goTextState() string {
	var entries []string
	modules := map[string]struct{}{".": {}}
	idx.mtimeMu.RLock()
	for file, mtime := range idx.fileMtimes {
		file = filepath.ToSlash(file)
		if path.Base(file) == "go.mod" {
			modules[path.Dir(file)] = struct{}{}
		} else if strings.HasSuffix(file, ".go") {
			entries = append(entries, file+"\x00"+strconv.FormatInt(mtime, 36))
		}
	}
	idx.mtimeMu.RUnlock()
	for dir := range modules {
		for _, name := range []string{"go.mod", "go.sum", "go.work", "go.work.sum", "vendor/modules.txt"} {
			file := path.Join(dir, name)
			if info, err := os.Stat(filepath.Join(idx.rootPath, filepath.FromSlash(file))); err == nil {
				entries = append(entries, file+"\x00"+strconv.FormatInt(info.ModTime().UnixNano(), 36)+"\x00"+strconv.FormatInt(info.Size(), 36))
			}
		}
	}
	sort.Strings(entries)
	sum := sha256.New()
	for _, entry := range entries {
		sum.Write([]byte(entry))
		sum.Write([]byte{'\n'})
	}
	return hex.EncodeToString(sum.Sum(nil)[:8])
}

// noteUncheckable leaves the note on those of the files that are still on the
// ledger under the epoch the pass began with. state is the one from before the
// pass: a file saved during it then counts as a change.
func (idx *Indexer) noteUncheckable(files []string, epochs map[string]string, state string) {
	if len(files) == 0 {
		return
	}
	note := state + " " + strconv.FormatInt(time.Now().Unix(), 10)
	nodesByFile := idx.graph.GetFileNodesByPaths(files)
	var noted []*graph.Node
	for _, file := range files {
		epoch, marked := epochs[file]
		if !marked || reparseEpochOf(nodesByFile[file]) != epoch {
			continue
		}
		for _, node := range nodesByFile[file] {
			if node == nil || node.Kind != graph.KindFile {
				continue
			}
			if pending, _ := node.Meta[graph.MetaReparsePendingEnrichment].(bool); pending {
				node.Meta[graph.MetaReparseUncheckable] = note
				noted = append(noted, node)
			}
			break
		}
	}
	if len(noted) > 0 {
		idx.graph.AddBatch(noted, nil)
	}
}

// worthChecking returns the ledger's files without those whose note still
// stands.
func (idx *Indexer) worthChecking(ledger []*graph.Node) []string {
	var files []string
	var state string
	for _, node := range ledger {
		note, _ := node.Meta[graph.MetaReparseUncheckable].(string)
		failedIn, at, _ := strings.Cut(note, " ")
		if seconds, err := strconv.ParseInt(at, 10, 64); err == nil {
			if state == "" {
				state = idx.goTextState()
			}
			if age := time.Since(time.Unix(seconds, 0)); failedIn == state && age > -time.Minute && age < uncheckableRetry {
				continue
			}
		}
		files = append(files, node.FilePath)
	}
	if left := len(ledger) - len(files); left > 0 {
		idx.logger.Info("saved files left out: their package did not type-check, and nothing changed since",
			zap.String("repo", idx.repoPrefix), zap.Int("files", left))
	}
	return appendUniqueSorted(nil, files...)
}
