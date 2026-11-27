// Index-backed range and prefix wrapper restricting iterator bounds and stopping cleanly past target end keys.
package engine

import "bytes"

// scanIterator filters keys by range.
type scanIterator struct {
	inner  Iterator
	start  []byte
	end    []byte
	prefix []byte
	stop   bool
}

func (it *scanIterator) SeekToFirst() {
	it.stop = false
	seekTarget := it.lowerBound()
	if seekTarget != nil {
		it.inner.Seek(seekTarget)
	} else {
		it.inner.SeekToFirst()
	}
	it.advance()
}

func (it *scanIterator) Seek(key []byte) {
	it.stop = false
	target := key
	if lb := it.lowerBound(); lb != nil && bytes.Compare(target, lb) < 0 {
		target = lb
	}
	it.inner.Seek(target)
	it.advance()
}

func (it *scanIterator) lowerBound() []byte {
	if it.start != nil && it.prefix != nil {
		if bytes.Compare(it.prefix, it.start) > 0 {
			return it.prefix
		}
		return it.start
	}
	if it.start != nil {
		return it.start
	}
	return it.prefix
}

// Next advances to the next key in range.
func (it *scanIterator) Next() {
	if it.stop {
		return
	}
	it.inner.Next()
	it.advance()
}

func (it *scanIterator) Valid() bool {
	return !it.stop && it.inner.Valid()
}

func (it *scanIterator) Key() []byte {
	return it.inner.Key()
}

func (it *scanIterator) Value() []byte {
	return it.inner.Value()
}

func (it *scanIterator) Close() error {
	return it.inner.Close()
}

func (it *scanIterator) advance() {
	for it.inner.Valid() {
		k := it.inner.Key()

		if it.start != nil && bytes.Compare(k, it.start) < 0 {
			it.inner.Next()
			continue
		}

		if it.prefix != nil && !bytes.HasPrefix(k, it.prefix) {
			// Keys are sorted and we seeked to >= prefix, so once prefix stops matching we are done.
			if bytes.Compare(k, it.prefix) >= 0 {
				it.stop = true
				return
			}
			it.inner.Next()
			continue
		}

		if it.end != nil && bytes.Compare(k, it.end) >= 0 {
			// end bound reached — stop iteration
			it.stop = true
			return
		}

		return
	}
}
