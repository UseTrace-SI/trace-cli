package transcriptio

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"time"
)

// tailBytes is enough to find the time of a transcript's last records.
const tailBytes = 64 << 10

// OffsetAt returns where the first record begins that was written at or after
// a time, in Unix milliseconds. It looks from an earlier record on. Without
// such a record it is the end of the last complete one.
//
// A turn begins at the end of the transcript when Trace hears of it at once.
// It can also hear of several turns together, after it was not running.
func OffsetAt(path string, from, at int64) int64 {
	f, info, err := OpenRegularNoFollow(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	size := info.Size()
	if from < 0 || from > size {
		from = 0
	}
	if tail := size - tailBytes; tail > from {
		if last := lastTime(f, tail); last > 0 && last < at {
			from = tail
		}
	}
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return size
	}
	reader := bufio.NewReader(f)
	for offset := from; ; {
		line, err := ReadBoundedLine(reader, MaxLineBytes)
		if err != nil {
			return offset // the end, or a record that nothing can read
		}
		if written := timeOf(line); written >= at {
			return offset
		}
		offset += int64(len(line))
	}
}

// lastTime is the latest time in the records after offset, or 0.
func lastTime(f *os.File, offset int64) (last int64) {
	reader := bufio.NewReader(io.NewSectionReader(f, offset, tailBytes))
	for {
		line, err := ReadBoundedLine(reader, MaxLineBytes)
		if err != nil {
			return last
		}
		last = max(last, timeOf(line))
	}
}

// timeOf reads the time of a record, or 0.
func timeOf(line []byte) int64 {
	var record struct {
		Timestamp string `json:"timestamp"`
	}
	if json.Unmarshal(line, &record) != nil {
		return 0
	}
	written, err := time.Parse(time.RFC3339, record.Timestamp)
	if err != nil {
		return 0
	}
	return written.UnixMilli()
}
