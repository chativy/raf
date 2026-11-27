package agent

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Reference struct {
	Path  string
	Start int
	End   int
}

func ParseReferences(text string) ([]Reference, error) {
	var references []Reference
	for offset := 0; offset < len(text); {
		r, size := utf8.DecodeRuneInString(text[offset:])
		if r != '@' || (offset > 0 && !unicode.IsSpace(rune(text[offset-1]))) {
			offset += size
			continue
		}

		start := offset
		offset += size
		if offset >= len(text) {
			return nil, fmt.Errorf("empty reference at byte %d", start)
		}

		var path string
		if text[offset] == '"' {
			offset++
			endQuote := strings.IndexByte(text[offset:], '"')
			if endQuote < 0 {
				return nil, fmt.Errorf("unterminated quoted reference at byte %d", start)
			}
			path = text[offset : offset+endQuote]
			offset += endQuote + 1
		} else {
			end := offset
			for end < len(text) {
				r, size := utf8.DecodeRuneInString(text[end:])
				if unicode.IsSpace(r) {
					break
				}
				end += size
			}
			path = text[offset:end]
			offset = end
		}

		if path == "" {
			return nil, fmt.Errorf("empty reference at byte %d", start)
		}
		references = append(references, Reference{Path: path, Start: start, End: offset})
	}
	return references, nil
}

func ResolveReference(root, reference string) (string, error) {
	if reference == "" {
		return "", fmt.Errorf("reference path is empty")
	}
	if filepath.IsAbs(reference) {
		return "", fmt.Errorf("absolute reference %q is not allowed", reference)
	}

	rootPath, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("resolve agent root: %w", err)
	}
	rootPath, err = filepath.Abs(rootPath)
	if err != nil {
		return "", fmt.Errorf("absolute agent root: %w", err)
	}

	candidate, err := filepath.Abs(filepath.Join(rootPath, filepath.Clean(reference)))
	if err != nil {
		return "", fmt.Errorf("resolve reference: %w", err)
	}
	candidate, err = filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("resolve reference %q: %w", reference, err)
	}
	relative, err := filepath.Rel(rootPath, candidate)
	if err != nil {
		return "", fmt.Errorf("compare reference root: %w", err)
	}
	if relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("reference %q escapes the agent root", reference)
	}
	return candidate, nil
}
