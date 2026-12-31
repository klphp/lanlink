package transfer

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// maxDedupCandidates 去重时最多检查几个候选文件（同名 + name (k).ext），
// 避免接收目录里堆了几百个同名文件时每次落盘都把整目录读一遍。
const maxDedupCandidates = 20

// candidateNames 按落盘改名同样的规则列出候选文件名：name、name (1).ext、
// name (2).ext……最多 limit 个（含第一个 name 本身）。
func candidateNames(name string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	if base == "" {
		// 隐藏文件（.bashrc）filepath.Ext 会把整个名字当扩展名。
		base, ext = name, ""
	}
	out := make([]string, 0, limit)
	out = append(out, name)
	for k := 1; len(out) < limit; k++ {
		out = append(out, fmt.Sprintf("%s (%d)%s", base, k, ext))
	}
	return out
}

// fileSHA256 流式算一个文件的 SHA-256（不整篇读进内存）。
func fileSHA256(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// findDuplicate 在 dir 里按候选名（name 与 name (k).ext，最多
// maxDedupCandidates 个）找和「大小 size、内容哈希 hash」都相同的已有文件。
// 命中返回它在 dir 里的文件名（不含目录）；未命中返回 false。
//
// 先比大小、大小相同才读文件算哈希，避免把整目录都读一遍。
func findDuplicate(dir, name string, size int64, hash []byte) (string, bool) {
	for _, cand := range candidateNames(name, maxDedupCandidates) {
		p := filepath.Join(dir, cand)
		st, err := os.Stat(p)
		if err != nil || !st.Mode().IsRegular() || st.Size() != size {
			continue
		}
		h, err := fileSHA256(p)
		if err != nil {
			continue
		}
		if bytes.Equal(h, hash) {
			return cand, true
		}
	}
	return "", false
}
