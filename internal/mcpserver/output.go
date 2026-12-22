package mcpserver

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// ── output of builds and tests ───────────────────────────────────────────────

// Test runners print what failed, and the totals, last. When the output of a
// build or a test run is too long, the middle is left out: a fifth of what is
// kept is the start and the rest the end. (Git output is cut at the end
// instead: a log has its newest commit first.)

// endsBuffer keeps the first and last max/2 bytes written to it.
type endsBuffer struct {
	max        int
	head, tail []byte
	runes      int // written in all
	dropped    bool
}

func (b *endsBuffer) Write(p []byte) (int, error) {
	n := len(p)
	for _, c := range p {
		if utf8.RuneStart(c) {
			b.runes++
		}
	}
	half := b.max / 2
	if room := half - len(b.head); room > 0 {
		room = min(room, len(p))
		b.head = append(b.head, p[:room]...)
		p = p[room:]
	}
	b.tail = append(b.tail, p...)
	// Let it grow to twice the size, so that not every write moves it all.
	if len(b.tail) > 2*half {
		b.trimTail()
	}
	return n, nil
}

func (b *endsBuffer) trimTail() {
	if extra := len(b.tail) - b.max/2; extra > 0 {
		b.tail = append(b.tail[:0], b.tail[extra:]...)
		b.dropped = true
	}
}

// output is the text of one stream: all of it, or its start and its end.
type output struct {
	head, tail string // the same text when nothing was dropped
	runes      int
	dropped    bool
}

func (b *endsBuffer) output() output {
	b.trimTail()
	valid := func(p []byte) string { return strings.ToValidUTF8(string(p), "\uFFFD") }
	if b.dropped {
		return output{valid(b.head), valid(b.tail), b.runes, true}
	}
	all := strings.TrimSpace(valid(append(b.head, b.tail...)))
	return output{all, all, utf8.RuneCountInString(all), false}
}

// cut returns at most about limit characters of o.
func (o output) cut(limit int) string {
	if !o.dropped && o.runes <= limit {
		return o.head
	}
	head := firstRunes(o.head, limit/5)
	tail := lastRunes(o.tail, limit-limit/5)
	// Prefer whole lines, unless that would throw away a lot.
	if i := strings.LastIndexByte(head, '\n'); i >= len(head)/2 {
		head = head[:i]
	}
	if i := strings.IndexByte(tail, '\n'); i >= 0 && i < len(tail)/2 {
		tail = tail[i+1:]
	}
	left := o.runes - utf8.RuneCountInString(head) - utf8.RuneCountInString(tail)
	return fmt.Sprintf("%s\n... [mcp: output too long, about %d characters left out here] ...\n%s",
		strings.TrimSpace(head), max(left, 1), strings.TrimRight(tail, " \t\r\n"))
}

// joinOutput puts stderr after stdout in at most about maxOutput characters.
// When both are long they get half each, so that a flood of warnings on one
// can't push out the test results on the other.
func joinOutput(stdout, stderr output) string {
	half := maxOutput / 2
	outLimit, errLimit := half, half
	switch {
	case !stderr.dropped && stderr.runes < half:
		outLimit = maxOutput - stderr.runes
	case !stdout.dropped && stdout.runes < half:
		errLimit = maxOutput - stdout.runes
	}
	return strings.TrimSpace(stdout.cut(outLimit) + "\n" + stderr.cut(errLimit))
}

func firstRunes(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

func lastRunes(s string, n int) string {
	i := len(s)
	for ; n > 0 && i > 0; n-- {
		_, size := utf8.DecodeLastRuneInString(s[:i])
		i -= size
	}
	return s[i:]
}
