package claude

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

// maxTranscriptLineBytes is generous because pasted files and images make records of 15MB
// and more; readers sharing it agree on which records exist.
const maxTranscriptLineBytes = 32 << 20

// scanLines calls fn (false stops) for each non-empty line of r, skipping oversized ones; complete
// is false for a last line without a newline. It returns the bytes read through the last newline.
func scanLines(r io.Reader, fn func(line []byte, complete bool) bool) (consumed int64, err error) {
	br := bufio.NewReaderSize(r, 64<<10)
	var long []byte // the start of a line that outgrew the reader's buffer
	var n int64     // bytes of the current line so far
	for {
		chunk, err := br.ReadSlice('\n')
		n += int64(len(chunk))
		oversized := n > maxTranscriptLineBytes
		if errors.Is(err, bufio.ErrBufferFull) {
			if oversized {
				long = nil
			} else {
				long = append(long, chunk...)
			}
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return consumed, err
		}
		complete := err == nil
		if !oversized {
			line := chunk
			if len(long) > 0 {
				line = append(long, chunk...)
			}
			if line = bytes.TrimSuffix(line, []byte{'\n'}); len(line) > 0 && !fn(line, complete) {
				return consumed, nil
			}
		}
		if !complete {
			return consumed, nil
		}
		consumed += n
		long, n = nil, 0
	}
}
