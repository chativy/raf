package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
)

type Attachment struct {
	Reference Reference
	Path      string
	Size      int64
	SHA256    string
}

type Instruction struct {
	Text        string
	TextSHA256  string
	References  []Reference
	Attachments []Attachment
}

func BuildInstruction(root, text string) (Instruction, error) {
	references, err := ParseReferences(text)
	if err != nil {
		return Instruction{}, err
	}

	instruction := Instruction{
		Text:       text,
		TextSHA256: hashString(text),
		References: references,
	}
	seen := make(map[string]struct{})
	for _, reference := range references {
		resolved, err := ResolveReference(root, reference.Path)
		if err != nil {
			return Instruction{}, err
		}
		if _, exists := seen[resolved]; exists {
			continue
		}
		seen[resolved] = struct{}{}

		info, err := os.Stat(resolved)
		if err != nil {
			return Instruction{}, fmt.Errorf("stat attachment %q: %w", resolved, err)
		}
		if !info.Mode().IsRegular() {
			return Instruction{}, fmt.Errorf("attachment %q is not a regular file", reference.Path)
		}
		hash, err := hashFile(resolved)
		if err != nil {
			return Instruction{}, err
		}
		instruction.Attachments = append(instruction.Attachments, Attachment{
			Reference: reference,
			Path:      resolved,
			Size:      info.Size(),
			SHA256:    hash,
		})
	}
	return instruction, nil
}

func hashString(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func hashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open attachment %q: %w", path, err)
	}
	defer file.Close()

	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", fmt.Errorf("hash attachment %q: %w", path, err)
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}
