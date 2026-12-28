package lzma

import (
	"bufio"
	"context"
	"io"
)

// Keep only the history required by encountered matches. A small stream
// announcing a large dictionary should not allocate it upfront.
const MaxWindow = 64 << 20

type window struct {
	ctx          context.Context
	sink         *bufio.Writer
	limit, total int64
	pos          uint64
	dictionary   uint32
	capacity     int
	history      []byte
}

func open(ctx context.Context, out io.Writer, dictionary uint32, limit int64) *decoder {
	d := &decoder{}
	d.ctx = ctx
	d.limit = limit
	d.dictionary = max(dictionary, 4096)
	d.capacity = int(min(int64(MaxWindow), int64(d.dictionary), limit))
	if out != nil {
		d.sink = bufio.NewWriterSize(out, 32<<10)
	}
	return d
}

func (w *window) resetDictionary() {
	w.pos = 0
	w.history = w.history[:0]
}

func (w *window) put(b byte) error {
	if w.total >= w.limit {
		return ErrLimit
	}
	if w.total&4095 == 0 {
		if e := w.ctx.Err(); e != nil {
			return e
		}
	}
	if len(w.history) == w.capacity {
		w.history[w.pos%uint64(w.capacity)] = b
	} else {
		if len(w.history) == cap(w.history) {
			size := min(w.capacity, max(4096, 2*cap(w.history)))
			grown := make([]byte, len(w.history), size)
			copy(grown, w.history)
			w.history = grown
		}
		w.history = append(w.history, b)
	}
	w.pos++
	w.total++
	if w.sink != nil {
		return w.sink.WriteByte(b)
	}
	return nil
}

// Backward distances are checked before each match. Reading one byte
// at a time also handles matches overlapping their own destination.
func (w *window) back(distance uint32) byte {
	return w.history[(w.pos-uint64(distance))%uint64(w.capacity)]
}
func (w *window) match(distance uint32, length int) error {
	if distance == 0 || distance > w.dictionary || uint64(distance) > w.pos {
		return ErrData
	}
	if int64(distance) > int64(w.capacity) {
		return ErrLimit
	}
	if int64(length) > w.limit-w.total {
		return ErrLimit
	}
	for i := 0; i < length; i++ {
		if e := w.put(w.back(distance)); e != nil {
			return e
		}
	}
	return nil
}
func (w *window) finish() error {
	if e := w.ctx.Err(); e != nil {
		return e
	}
	if w.sink != nil {
		return w.sink.Flush()
	}
	return nil
}
