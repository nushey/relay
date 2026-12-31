package changes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type FileStatus string

const (
	StatusAdded    FileStatus = "A"
	StatusModified FileStatus = "M"
	StatusDeleted  FileStatus = "D"
	StatusRenamed  FileStatus = "R"
)

type ChangedFile struct {
	Path      string
	OldPath   string
	Status    FileStatus
	Added     int
	Removed   int
	Binary    bool
	Note      string
	Untracked bool
}

// Hunk is a changed range on both sides. Starts are 1-based. A side with a zero
// count starts at the line before which the other side's lines belong, so the
// lines between consecutive hunks always pair up one to one.
type Hunk struct {
	OldStart, OldCount int
	NewStart, NewCount int
}

type FileComparison struct {
	Path     string
	OldPath  string
	Status   FileStatus
	OldLines []string
	NewLines []string
	Hunks    []Hunk
	Binary   bool
	Note     string
}

type comparison struct {
	root, tree string
	env        []string
	untracked  []string
	cleanup    func()
}

func compare(ctx context.Context, base BaseInfo) (comparison, error) {
	root, err := Root(ctx)
	if err != nil {
		return comparison{}, err
	}
	c := comparison{root: root, tree: base.MergeBase, cleanup: func() {}}
	if base.Unborn {
		out, err := gitRun(ctx, root, nil, []byte{}, "hash-object", "-t", "tree", "--stdin")
		if err != nil {
			return comparison{}, err
		}
		c.tree = strings.TrimSpace(out)
	}
	out, err := git(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return comparison{}, err
	}
	c.untracked = splitNUL(out)
	if err := c.restoreUnindexed(ctx); err != nil {
		c.cleanup()
		return comparison{}, err
	}
	return c, nil
}

func (c *comparison) restoreUnindexed(ctx context.Context) error {
	if len(c.untracked) == 0 {
		return nil
	}
	raw, err := c.diff(ctx, "--raw", "--no-abbrev", "--no-renames", "-z")
	if err != nil {
		return err
	}
	var entries strings.Builder
	records := splitNUL(raw)
	for i := 0; i+1 < len(records); i += 2 {
		fields := strings.Fields(strings.TrimPrefix(records[i], ":"))
		name := records[i+1]
		at, found := slices.BinarySearch(c.untracked, name)
		if fields[4] != string(StatusDeleted) || !found {
			continue
		}
		c.untracked = slices.Delete(c.untracked, at, at+1)
		fmt.Fprintf(&entries, "%s %s\t%s\x00", fields[0], fields[2], name)
	}
	if entries.Len() == 0 {
		return nil
	}
	if c.env, c.cleanup, err = repoTempIndex(ctx, c.root); err != nil {
		c.cleanup = func() {}
		return err
	}
	_, err = gitRun(ctx, c.root, c.env, []byte(entries.String()), "update-index", "-z", "--index-info")
	return err
}

func (c *comparison) diff(ctx context.Context, format ...string) (string, error) {
	args := append([]string{"diff", "--no-color", "--no-ext-diff", "--no-textconv"}, format...)
	return gitEnv(ctx, c.root, c.env, append(args, c.tree, "--")...)
}

func ListWorkingChanges(ctx context.Context) ([]ChangedFile, error) {
	root, err := Root(ctx)
	if err != nil {
		return nil, err
	}
	head, err := headAt(ctx, root)
	if err != nil {
		return nil, err
	}
	list, err := ListChanges(ctx, BaseInfo{MergeBase: head, Unborn: head == ""})
	if err != nil {
		return nil, err
	}
	return addStaged(ctx, root, list)
}

func addStaged(ctx context.Context, root string, list []ChangedFile) ([]ChangedFile, error) {
	raw, err := git(ctx, root, "diff", "--cached", "--no-color", "--no-ext-diff", "--no-textconv", "--raw", "-M", "-z", "--")
	if err != nil {
		return nil, err
	}
	listed := map[string]bool{}
	for _, file := range list {
		listed[file.Path], listed[file.OldPath] = true, true
	}
	for name, file := range parseRaw(raw) {
		if !listed[name] {
			list = append(list, *file)
		}
	}
	sortByPath(list)
	return list, nil
}

func sortByPath(list []ChangedFile) {
	slices.SortFunc(list, func(a, b ChangedFile) int { return strings.Compare(a.Path, b.Path) })
}

func parseRaw(raw string) map[string]*ChangedFile {
	files := map[string]*ChangedFile{}
	records := splitNUL(raw)
	for i := 0; i+1 < len(records); i += 2 {
		fields := strings.Fields(strings.TrimPrefix(records[i], ":"))
		file := &ChangedFile{Path: records[i+1], Status: StatusModified}
		switch fields[4][0] {
		case 'A':
			file.Status = StatusAdded
		case 'D':
			file.Status = StatusDeleted
		case 'R':
			file.Status, file.OldPath, file.Path = StatusRenamed, records[i+1], records[i+2]
			i++
		case 'U':
			if files[file.Path] != nil {
				continue
			}
		}
		if fields[0] == gitlinkMode || fields[1] == gitlinkMode {
			file.Note = "submodule"
		}
		files[file.Path] = file
	}
	return files
}

func ListChanges(ctx context.Context, base BaseInfo) ([]ChangedFile, error) {
	c, err := compare(ctx, base)
	if err != nil {
		return nil, err
	}
	defer c.cleanup()
	raw, err := c.diff(ctx, "--raw", "-M", "-z")
	if err != nil {
		return nil, err
	}
	files := parseRaw(raw)
	if len(files) > 0 {
		if err := c.countLines(ctx, files); err != nil {
			return nil, err
		}
	}
	total := 0
	for _, name := range c.untracked {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p, ok := previewUntracked(c.root, name, &total)
		if !ok {
			continue
		}
		files[name] = &ChangedFile{Path: name, Status: StatusAdded, Added: len(splitLines(p.content)), Binary: p.binary, Note: p.note, Untracked: true}
	}
	list := make([]ChangedFile, 0, len(files))
	for _, file := range files {
		list = append(list, *file)
	}
	sortByPath(list)
	return list, nil
}

func (c *comparison) countLines(ctx context.Context, files map[string]*ChangedFile) error {
	out, err := c.diff(ctx, "--numstat", "-M", "-z")
	if err != nil {
		return err
	}
	records := splitNUL(out)
	for i := 0; i < len(records); i++ {
		fields := strings.SplitN(records[i], "\t", 3)
		if len(fields) != 3 {
			continue
		}
		name := fields[2]
		if name == "" && i+2 < len(records) {
			name = records[i+2]
			i += 2
		}
		file := files[name]
		if file == nil {
			continue
		}
		if fields[0] == "-" {
			file.Binary, file.Note = true, "binary file"
			continue
		}
		added, addedErr := strconv.Atoi(fields[0])
		removed, removedErr := strconv.Atoi(fields[1])
		if err := errors.Join(addedErr, removedErr); err != nil {
			return err
		}
		file.Added, file.Removed = added, removed
	}
	return nil
}

func CompareFile(ctx context.Context, base BaseInfo, file ChangedFile) (FileComparison, error) {
	result := FileComparison{Path: file.Path, OldPath: file.OldPath, Status: file.Status, Binary: file.Binary, Note: file.Note}
	if result.Binary || result.Note != "" {
		return result, nil
	}
	root, err := Root(ctx)
	if err != nil {
		return FileComparison{}, err
	}
	var before, after string
	if !base.Unborn && !file.Untracked && file.Status != StatusAdded {
		name := file.OldPath
		if name == "" {
			name = file.Path
		}
		if before, err = git(ctx, root, "cat-file", "blob", base.MergeBase+":"+name); err != nil {
			return FileComparison{}, err
		}
	}
	if file.Status != StatusDeleted {
		if after, result.Note, err = workingText(root, file); err != nil || result.Note != "" {
			return result, err
		}
	}
	if strings.IndexByte(before, 0) >= 0 || strings.IndexByte(after, 0) >= 0 {
		result.Binary, result.Note = true, "binary file"
		return result, nil
	}
	result.OldLines, result.NewLines = splitLines(before), splitLines(after)
	if result.Hunks, err = hunks(ctx, before, after); err != nil {
		return FileComparison{}, err
	}
	if file.Status == StatusModified && len(result.Hunks) == 0 {
		result.Note = "no line changes (mode or line endings only)"
	}
	return result, nil
}

func workingText(root string, file ChangedFile) (content, note string, err error) {
	path := filepath.Join(root, file.Path)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	if file.Untracked {
		total := 0
		p, _ := previewUntracked(root, file.Path, &total)
		return p.content, p.note, nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		return target, "", err
	}
	if !info.Mode().IsRegular() {
		return "", "not a readable file", nil
	}
	data, err := os.ReadFile(path)
	return string(data), "", err
}

func normalize(content string) string { return strings.ReplaceAll(content, "\r\n", "\n") }

func splitLines(content string) []string {
	if content == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(normalize(content), "\n"), "\n")
}

func hunks(ctx context.Context, before, after string) ([]Hunk, error) {
	before, after = normalize(before), normalize(after)
	if before == after {
		return nil, nil
	}
	dir, err := os.MkdirTemp("", "relay-diff-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	for name, content := range map[string]string{"old": before, "new": after} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			return nil, err
		}
	}
	out, err := git(ctx, dir, "-c", "core.autocrlf=false", "diff", "--no-index", "--text", "--no-color", "--no-ext-diff", "--no-textconv", "--unified=0", "--inter-hunk-context=0", "--", "old", "new")
	if err != nil && !exitedOne(err) {
		return nil, err
	}
	var result []Hunk
	for _, line := range bytes.Split([]byte(out), []byte("\n")) {
		if !bytes.HasPrefix(line, []byte("@@ ")) {
			continue
		}
		fields := strings.Fields(string(line))
		var h Hunk
		var oldErr, newErr error
		h.OldStart, h.OldCount, oldErr = lineRange(fields[1][1:])
		h.NewStart, h.NewCount, newErr = lineRange(fields[2][1:])
		if err := errors.Join(oldErr, newErr); err != nil {
			return nil, err
		}
		result = append(result, h)
	}
	return result, nil
}

func lineRange(text string) (start, count int, err error) {
	first, rest, found := strings.Cut(text, ",")
	count = 1
	if found {
		if count, err = strconv.Atoi(rest); err != nil {
			return 0, 0, err
		}
	}
	start, err = strconv.Atoi(first)
	if count == 0 {
		start++
	}
	return start, count, err
}

func BranchPatch(ctx context.Context, base BaseInfo) (string, error) {
	c, err := compare(ctx, base)
	if err != nil {
		return "", err
	}
	defer c.cleanup()
	patch, err := c.diff(ctx, "--patch", "-M", "--src-prefix=a/", "--dst-prefix=b/")
	if err != nil {
		return "", err
	}
	return strings.Trim(strings.TrimRight(patch, "\r\n")+"\n"+untracked(c.root, c.untracked), "\n"), nil
}
