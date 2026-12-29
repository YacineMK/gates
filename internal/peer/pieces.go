package peer

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
)

const (
	pieceSize   = 4 << 20
	maxFileSize = 500 << 30
)

func hashPieces(r io.Reader) (size int64, hashes []byte, err error) {
	for {
		h := sha256.New()
		n, err := io.CopyN(h, r, pieceSize)
		if n > 0 {
			size += n
			hashes = h.Sum(hashes)
		}
		if err == io.EOF {
			return size, hashes, nil
		}
		if err != nil {
			return 0, nil, err
		}
	}
}

func fileID(size int64, hashes []byte) string {
	h := sha256.New()
	h.Write(binary.BigEndian.AppendUint64(nil, uint64(size)))
	h.Write(hashes)
	return hex.EncodeToString(h.Sum(nil))
}

func validPieces(size int64, hashes []byte, id string) bool {
	return size >= 0 && size <= maxFileSize &&
		int64(len(hashes)) == (size+pieceSize-1)/pieceSize*sha256.Size &&
		fileID(size, hashes) == id
}
