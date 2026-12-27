package claudeprovider

import (
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"
)

// prefixHasher digests growing prefixes of one open transcript. A longer prefix
// continues from the previous one, so validating the old End and publishing the
// new one reads the file once.
//
// Bytes are hashed when first requested. An edit to already hashed bytes later
// in the same read therefore leaves a digest of the old content, which fails
// the next validation instead of blessing a mixed view.
type prefixHasher struct {
	source io.ReaderAt
	hash   hash.Hash
	end    int64
	read   int64
}

func newPrefixHasher(source io.ReaderAt) *prefixHasher {
	return &prefixHasher{source: source, hash: sha256.New()}
}

// digest returns the hex SHA-256 of the first end bytes, or "" when they cannot
// all be read. An empty digest never validates.
func (p *prefixHasher) digest(end int64) string {
	if end < p.end {
		p.reset()
	}
	n, err := io.Copy(p.hash, io.NewSectionReader(p.source, p.end, end-p.end))
	p.read += n
	p.end += n
	if err != nil || p.end != end {
		p.reset()
		return ""
	}
	return hex.EncodeToString(p.hash.Sum(nil))
}

func (p *prefixHasher) reset() {
	p.hash.Reset()
	p.end = 0
}
