package skillcheck

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"unicode/utf8"
)

const (
	maxFile    = 1 << 20
	maxTotal   = 8 << 20
	maxEntries = 512
)

func Check(path string) (Report, error) {
	report := Report{Findings: []Finding{}}
	directory, err := filepath.Abs(path)
	if err != nil {
		return report, errors.New("cannot resolve skill path")
	}
	if filepath.Base(directory) == "SKILL.md" {
		directory = filepath.Dir(directory)
	}
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() {
		return report, errors.New("provide a skill directory or its SKILL.md, without a symlink")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return report, errors.New("cannot open skill directory")
	}
	defer root.Close()
	main, err := root.Lstat("SKILL.md")
	if err != nil || !main.Mode().IsRegular() {
		return report, errors.New("expected a regular SKILL.md at the root of the skill")
	}
	gap := func(relative, message string) {
		report.Findings = append(report.Findings, Finding{"coverage", "error", "incomplete", relative, 0, message})
	}
	remaining := int64(maxTotal)
	entries := 0
	inspect := func(relative string) {
		content, err := readText(root, filepath.FromSlash(relative), &remaining)
		if err != nil {
			gap(relative, err.Error())
			return
		}
		report.scan(relative, filepath.Base(directory), content)
	}
	inspect("SKILL.md")
	err = fs.WalkDir(root.FS(), ".", func(relative string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			gap(relative, "Cannot read this entry. Check permissions.")
			return nil
		}
		if relative == "." || relative == "SKILL.md" {
			return nil
		}
		entries++
		if entries > maxEntries || remaining <= 0 {
			gap(relative, "Scan stopped at the bundle limit (512 additional entries or 8 MiB). Review remaining files separately.")
			return fs.SkipAll
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		inspect(relative)
		return nil
	})
	return report, err
}

func readText(root *os.Root, path string, remaining *int64) ([]byte, error) {
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("Cannot inspect this entry. Replace links or special files with regular files.")
	}
	limit := min(int64(maxFile), *remaining)
	if info.Size() > limit {
		return nil, errors.New("File exceeds the 1 MiB file limit or 8 MiB bundle limit. Review separately.")
	}
	file, err := root.Open(path)
	if err != nil {
		return nil, errors.New("Cannot open file. Check permissions.")
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, limit+1))
	*remaining -= int64(len(content))
	if err != nil || int64(len(content)) > limit {
		return nil, errors.New("Cannot read the complete file within limits.")
	}
	if !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
		return nil, errors.New("Binary or non-UTF-8 file. Review separately.")
	}
	return content, nil
}
