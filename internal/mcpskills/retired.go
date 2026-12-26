package mcpskills

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// RetiredFactorySkill is the name used by the former bundled Factory skill.
const RetiredFactorySkill = "ocman-factory"

// Digests of the Factory skill bodies that shipped before retirement, keyed
// by byte length so paths with other contents can be ignored without reading.
var retiredFactoryDigests = map[int64]string{
	535:  "f4732dbaa9b5869b38b4ba207fb714c174004e663250297d23bc0d831a1135da",
	903:  "7ea958c952ba13ecf5b2a30d6e2406eff68b5f74d15767d62c57e8efe0d38bb2",
	1564: "44cb595a64c5f0f4d4035ef8131e97c24655b553a55e1253b2cfa514809ce236",
}

// OpenRetiredFactorySkill returns a rooted handle to the unmodified copy of
// a previously bundled Factory skill. Missing, redirected and edited copies are
// left alone. The caller closes a non-nil handle.
func OpenRetiredFactorySkill(root *os.Root, skillsDir string) (*os.Root, error) {
	dir := filepath.Join(skillsDir, RetiredFactorySkill)
	var relative string
	for part := range strings.SplitSeq(dir, string(filepath.Separator)) {
		relative = filepath.Join(relative, part)
		info, err := root.Lstat(relative)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, nil
		}
	}
	skill, err := root.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	match, err := matchesRetiredFactorySkill(skill)
	if !match || err != nil {
		_ = skill.Close()
		return nil, err
	}
	return skill, nil
}

func matchesRetiredFactorySkill(root *os.Root) (bool, error) {
	info, err := root.Lstat("SKILL.md")
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	size := info.Size()
	digest, known := retiredFactoryDigests[size]
	if !info.Mode().IsRegular() || !known {
		return false, nil
	}
	file, err := root.Open("SKILL.md")
	if err != nil {
		return false, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return false, err
	}
	body, err := io.ReadAll(io.LimitReader(file, size+1))
	return fmt.Sprintf("%x", sha256.Sum256(body)) == digest, err
}
