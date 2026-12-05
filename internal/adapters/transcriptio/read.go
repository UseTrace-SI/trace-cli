package transcriptio

import (
	"bufio"
	"errors"
	"os"
)

// MaxLineBytes bounds a single JSONL transcript record so an oversized line
// cannot exhaust daemon memory.
const MaxLineBytes = 4 << 20

var (
	// ErrLineTooLong reports a JSONL line exceeding MaxLineBytes.
	ErrLineTooLong = errors.New("transcript line exceeds maximum size")
	// ErrNotRegular reports a symlink or non-regular transcript path.
	ErrNotRegular = errors.New("transcript path is not a regular file")
)

// OpenRegularNoFollow opens path only if its leaf is a regular file and not a
// symlink, returning its FileInfo. Callers retain os.IsNotExist semantics when
// path does not exist.
func OpenRegularNoFollow(path string) (*os.File, os.FileInfo, error) {
	return openRegularNoFollow(path)
}

// ReadBoundedLine reads up to '\n' while bounding buffered bytes to maxBytes.
// Partial final lines return io.EOF with the bytes read so far, matching
// bufio.Reader.ReadBytes('\n').
func ReadBoundedLine(reader *bufio.Reader, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = MaxLineBytes
	}
	var line []byte
	for {
		frag, err := reader.ReadSlice('\n')
		if len(line)+len(frag) > maxBytes {
			return nil, ErrLineTooLong
		}
		line = append(line, frag...)
		if err != bufio.ErrBufferFull {
			return line, err
		}
	}
}
