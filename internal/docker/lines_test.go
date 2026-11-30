package docker

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

func frame(stream byte, payload string) []byte {
	h := make([]byte, 8)
	h[0] = stream
	binary.BigEndian.PutUint32(h[4:], uint32(len(payload)))
	return append(h, payload...)
}

func TestDemuxSplitsStreamsAndJoinsPartialFrames(t *testing.T) {
	var buf bytes.Buffer
	buf.Write(frame(1, "2026-11-18T10:00:00.000000001Z hello\n"))
	buf.Write(frame(2, "2026-11-18T10:00:01.5Z ERROR par"))   // line split across frames
	buf.Write(frame(1, "2026-11-18T10:00:02Z interleaved\n")) // other stream in between
	buf.Write(frame(2, "tial line\n"))

	var got []Line
	if err := ReadLines(&buf, false, func(l Line) { got = append(got, l) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("want 3 lines, got %d: %+v", len(got), got)
	}
	if got[0].Text != "hello" || got[0].Stream != "stdout" || got[0].Time.Nanosecond() != 1 {
		t.Errorf("line 0 = %+v", got[0])
	}
	if got[1].Text != "interleaved" {
		t.Errorf("line 1 = %+v", got[1])
	}
	if got[2].Text != "ERROR partial line" || got[2].Stream != "stderr" {
		t.Errorf("line 2 = %+v", got[2])
	}
}

func TestTTYStreamIsPlainLines(t *testing.T) {
	in := strings.NewReader("2026-11-18T10:00:00Z panic: boom\r\nno timestamp here\nlast without newline")
	var got []Line
	if err := ReadLines(in, true, func(l Line) { got = append(got, l) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Text != "panic: boom" || got[1].Text != "no timestamp here" || got[2].Text != "last without newline" {
		t.Fatalf("got %+v", got)
	}
}

func TestLongLinesAreTruncated(t *testing.T) {
	long := strings.Repeat("x", MaxLineBytes*3)
	var buf bytes.Buffer
	buf.Write(frame(1, long[:MaxLineBytes*2]))
	buf.Write(frame(1, long[MaxLineBytes*2:]+"\n"))
	var got []Line
	_ = ReadLines(&buf, false, func(l Line) { got = append(got, l) })
	if len(got) != 1 || len(got[0].Text) > MaxLineBytes {
		t.Fatalf("got %d lines, len %d", len(got), len(got[0].Text))
	}
}
