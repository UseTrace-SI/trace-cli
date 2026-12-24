package adapters

import (
	"bytes"
	"errors"
	"io"
)

const (
	// maxHookPayload is the largest payload a hook keeps in memory whole.
	maxHookPayload = 4 << 20
	// maxHookInput bounds what is read of a larger one.
	maxHookInput = 256 << 20
	// maxLongText is what is kept of one text in a larger payload. An event
	// can repeat it with every character escaped and still fit in a frame.
	maxLongText = 256 << 10
)

// cutMark ends a text of which only the beginning was kept.
const cutMark = `[Trace: the rest of this text was too long to record]`

var errPayloadTooLarge = errors.New("hook payload is too large")

// readPayload reads a hook's JSON payload. Agents send the whole content of the
// file they wrote, which Trace does not need: it reads the file itself. In a
// payload over maxHookPayload every long text is therefore shortened, so that
// the event with its session, tool and path is still recorded.
func readPayload(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxHookPayload+1))
	if err != nil || len(b) <= maxHookPayload {
		return b, err
	}
	return shortenTexts(io.LimitReader(io.MultiReader(bytes.NewReader(b), r), maxHookInput+1))
}

// shortenTexts copies JSON and cuts each string that is longer than
// maxLongText. It cuts only after a complete line and drops a text without
// one: half a line can hold half a secret, which redaction may not recognize.
func shortenTexts(r io.Reader) ([]byte, error) {
	var (
		out              []byte
		buf              = make([]byte, 256<<10)
		read             int
		inString, escape bool
		skipping         bool // the current string is past its limit
		start, line      int  // where it starts and its last complete line ends in out
	)
	for {
		n, err := r.Read(buf)
		if read += n; read > maxHookInput {
			return nil, errPayloadTooLarge
		}
		for i := 0; i < n; i++ {
			c := buf[i]
			switch {
			case !inString:
				out = append(out, c)
				if c == '"' {
					inString, skipping = true, false
					start, line = len(out), len(out)
				}
				continue
			case escape:
				escape = false
				if !skipping {
					out = append(out, c)
					if c == 'n' {
						line = len(out)
					}
				}
			case c == '"':
				inString = false
				out = append(out, c)
				continue
			case c == '\\':
				escape = true
				if !skipping {
					out = append(out, c)
				}
			default:
				// Take the plain characters up to the next quote or escape at once.
				end := i + 1
				for end < n && buf[end] != '"' && buf[end] != '\\' {
					end++
				}
				if !skipping {
					out = append(out, buf[i:end]...)
				}
				i = end - 1
			}
			if !skipping && len(out)-start > maxLongText {
				skipping = true
				out = append(out[:line], cutMark...)
			}
		}
		if len(out) > maxHookPayload {
			return nil, errPayloadTooLarge
		}
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}
