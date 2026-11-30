package docker

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// MaxLineBytes caps a single log line; longer lines are truncated.
const MaxLineBytes = 8 * 1024

type Line struct {
	Stream string // "stdout" or "stderr"
	Time   time.Time
	Text   string
}

// ReadLines reads a Docker log stream and calls fn for every complete line.
// tty=false means the stream uses Docker's 8-byte multiplexing header per frame.
func ReadLines(r io.Reader, tty bool, fn func(Line)) error {
	if tty {
		return splitLines(r, "stdout", fn)
	}
	return demux(r, fn)
}

// demux implements Docker's stream framing:
// [stream(1) 0 0 0 size(4, big-endian)] followed by size bytes of payload.
// Frames do not align with lines, so each stream keeps its own partial-line buffer.
func demux(r io.Reader, fn func(Line)) error {
	br := bufio.NewReaderSize(r, 32*1024)
	hdr := make([]byte, 8)
	partial := map[string]*strings.Builder{"stdout": {}, "stderr": {}}

	for {
		if _, err := io.ReadFull(br, hdr); err != nil {
			flushPartial(partial, fn)
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return err
		}
		stream := "stdout"
		switch hdr[0] {
		case 0, 1:
		case 2:
			stream = "stderr"
		default:
			return fmt.Errorf("bad stream header byte %d (is this a TTY container?)", hdr[0])
		}
		size := int64(binary.BigEndian.Uint32(hdr[4:8]))
		payload := make([]byte, size)
		if _, err := io.ReadFull(br, payload); err != nil {
			flushPartial(partial, fn)
			return nil
		}
		emit(partial[stream], string(payload), stream, fn)
	}
}

func splitLines(r io.Reader, stream string, fn func(Line)) error {
	br := bufio.NewReaderSize(r, 32*1024)
	buf := &strings.Builder{}
	for {
		chunk, err := br.ReadString('\n')
		if chunk != "" {
			emit(buf, chunk, stream, fn)
		}
		if err != nil {
			if buf.Len() > 0 {
				fn(parseLine(stream, buf.String()))
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// emit appends data to the partial buffer and calls fn for each finished line.
func emit(partial *strings.Builder, data, stream string, fn func(Line)) {
	for data != "" {
		i := strings.IndexByte(data, '\n')
		if i < 0 {
			if partial.Len() < MaxLineBytes {
				partial.WriteString(data)
			}
			return
		}
		if partial.Len() < MaxLineBytes {
			partial.WriteString(data[:i])
		}
		fn(parseLine(stream, partial.String()))
		partial.Reset()
		data = data[i+1:]
	}
}

func flushPartial(partial map[string]*strings.Builder, fn func(Line)) {
	for stream, b := range partial {
		if b.Len() > 0 {
			fn(parseLine(stream, b.String()))
			b.Reset()
		}
	}
}

// parseLine splits off the RFC3339Nano timestamp Docker adds with timestamps=1.
func parseLine(stream, s string) Line {
	s = strings.TrimRight(s, "\r")
	if len(s) > MaxLineBytes {
		s = s[:MaxLineBytes]
	}
	l := Line{Stream: stream, Text: s, Time: time.Now().UTC()}
	if sp := strings.IndexByte(s, ' '); sp > 0 && sp <= 40 {
		if t, err := time.Parse(time.RFC3339Nano, s[:sp]); err == nil {
			l.Time = t.UTC()
			l.Text = s[sp+1:]
		}
	}
	return l
}
