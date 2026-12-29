package peer

import (
	"crypto/sha256"
	"strings"
	"testing"
)

func TestHashPieces(t *testing.T) {
	for size, pieces := range map[int]int{0: 0, 1: 1, pieceSize - 1: 1, pieceSize: 1, pieceSize + 1: 2} {
		n, hashes, err := hashPieces(strings.NewReader(strings.Repeat("x", size)))
		if err != nil || n != int64(size) || len(hashes) != pieces*sha256.Size {
			t.Errorf("%d bytes: size %d, %d hash bytes, err %v, want %d pieces", size, n, len(hashes), err, pieces)
		}
		if !validPieces(n, hashes, fileID(n, hashes)) {
			t.Errorf("%d bytes: valid pieces rejected", size)
		}
	}
	for _, size := range []int64{-1, 0, 2 * pieceSize, maxFileSize + 1} {
		if hashes := make([]byte, sha256.Size); validPieces(size, hashes, fileID(size, hashes)) {
			t.Errorf("size %d accepted with one piece", size)
		}
	}
}
