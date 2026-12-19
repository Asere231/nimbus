package storage

import "io"

// sparse is the bytes that have been written to a file, with the holes left
// out. A file's size is declared before anything is written to it, and 4 TiB
// may be declared, so the content cannot simply be a slice of that length --
// and which ranges were written is an answer of its own (List Ranges), which
// zeros would not give.
//
// Pieces are in order and do not overlap. The bytes of a piece are never
// changed once stored, only cut shorter or appended to, so a reader or a
// snapshot that holds a piece keeps what it had.
type sparse []piece

type piece struct {
	at   int64
	data []byte
}

func (p piece) end() int64 { return p.at + int64(len(p.data)) } // exclusive

// clone lets two files hold the same bytes. Capping each piece makes the next
// append of either copy, so neither writes after the other's end.
func (s sparse) clone() sparse {
	out := make(sparse, len(s))
	for i, p := range s {
		out[i] = piece{p.at, p.data[:len(p.data):len(p.data)]}
	}
	return out
}

// cut removes [start, end).
func (s sparse) cut(start, end int64) sparse {
	out := make(sparse, 0, len(s)+1)
	for _, p := range s {
		if p.end() <= start || p.at >= end {
			out = append(out, p)
			continue
		}
		if p.at < start {
			n := start - p.at
			out = append(out, piece{p.at, p.data[:n:n]})
		}
		if p.end() > end {
			out = append(out, piece{end, p.data[end-p.at:]})
		}
	}
	return out
}

// write puts b at start. b is kept, so the caller must not change it.
func (s sparse) write(start int64, b []byte) sparse {
	if len(b) == 0 {
		return s
	}
	out := s.cut(start, start+int64(len(b)))
	i := 0
	for i < len(out) && out[i].at < start {
		i++
	}
	// An upload arrives in order, so it grows one piece instead of making one
	// for each request.
	if i > 0 && out[i-1].end() == start {
		out[i-1].data = append(out[i-1].data, b...)
		return out
	}
	out = append(out, piece{})
	copy(out[i+1:], out[i:])
	out[i] = piece{start, b}
	return out
}

// ranges is what List Ranges answers: the written ranges, joined where they
// touch.
func (s sparse) ranges() []pageRange {
	var out []pageRange
	for _, p := range s {
		if n := len(out); n > 0 && out[n-1].End+1 == p.at {
			out[n-1].End = p.end() - 1
			continue
		}
		out = append(out, pageRange{p.at, p.end() - 1})
	}
	return out
}

// read writes [start, end) to w, with zeros in the holes.
func (s sparse) read(w io.Writer, start, end int64) error {
	for _, p := range s {
		if p.end() <= start || p.at >= end {
			continue
		}
		if p.at > start {
			if err := writeZeros(w, p.at-start); err != nil {
				return err
			}
			start = p.at
		}
		stop := p.end()
		if stop > end {
			stop = end
		}
		if _, err := w.Write(p.data[start-p.at : stop-p.at]); err != nil {
			return err
		}
		start = stop
	}
	return writeZeros(w, end-start)
}

func writeZeros(w io.Writer, n int64) error {
	var buf [32 << 10]byte
	for n > 0 {
		b := buf[:]
		if n < int64(len(b)) {
			b = b[:n]
		}
		if _, err := w.Write(b); err != nil {
			return err
		}
		n -= int64(len(b))
	}
	return nil
}

// touches says whether any byte of [start, end) was written.
func (s sparse) touches(start, end int64) bool {
	for _, p := range s {
		if p.at < end && p.end() > start {
			return true
		}
	}
	return false
}
