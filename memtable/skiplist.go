// Lock-free-read probabilistic SkipList ordered by internal.Comparator for memtable storage and seeks.
package memtable

import (
	"math/rand"
	"sync/atomic"

	"github.com/ver1619/VERN_KV/internal"
)

const (
	maxLevel    = 12
	probability = 0.5
)

type Node struct {
	key   []byte
	value atomic.Pointer[[]byte]
	next  []atomic.Pointer[Node]
}

func newNode(key, value []byte, level int) *Node {
	n := &Node{
		key:  key,
		next: make([]atomic.Pointer[Node], level),
	}
	n.value.Store(&value)
	return n
}

func (n *Node) getValue() []byte {
	v := n.value.Load()
	if v == nil {
		return nil
	}
	return *v
}

func (n *Node) setValue(value []byte) {
	n.value.Store(&value)
}

func (n *Node) getNext(level int) *Node {
	return n.next[level].Load()
}

func (n *Node) setNext(level int, next *Node) {
	n.next[level].Store(next)
}

// Skiplist is a probabilistic sorted list supporting lock-free concurrent reads.
type Skiplist struct {
	head      *Node
	level     atomic.Int32
	count     atomic.Int64
	sizeBytes atomic.Int64
	cmp       internal.Comparator
}

func NewSkiplist() *Skiplist {
	sl := &Skiplist{
		head: newNode(nil, nil, maxLevel),
		cmp:  internal.Comparator{},
	}
	sl.level.Store(1)
	return sl
}

// Generate random level.
func randomLevel() int {
	lvl := 1
	for rand.Float64() < probability && lvl < maxLevel {
		lvl++
	}
	return lvl
}

func (s *Skiplist) Insert(key, value []byte) {
	update := make([]*Node, maxLevel)
	current := s.head
	currLevel := int(s.level.Load())

	// Find insertion position.
	for i := currLevel - 1; i >= 0; i-- {
		next := current.getNext(i)
		for next != nil && s.cmp.Compare(next.key, key) < 0 {
			current = next
			next = current.getNext(i)
		}
		update[i] = current
	}

	next0 := current.getNext(0)

	if next0 != nil && s.cmp.Compare(next0.key, key) == 0 {
		// Update existing node value atomically.
		oldVal := next0.getValue()
		diff := int64(len(value)) - int64(len(oldVal))
		next0.setValue(value)
		s.sizeBytes.Add(diff)
		return
	}

	// Insert new node.
	lvl := randomLevel()
	if lvl > currLevel {
		for i := currLevel; i < lvl; i++ {
			update[i] = s.head
		}
		s.level.Store(int32(lvl))
	}

	node := newNode(key, value, lvl)

	// Set new node's next pointers first.
	for i := 0; i < lvl; i++ {
		node.setNext(i, update[i].getNext(i))
	}

	// Atomically link into the list from level 0 upwards.
	for i := 0; i < lvl; i++ {
		update[i].setNext(i, node)
	}

	s.count.Add(1)
	s.sizeBytes.Add(int64(len(key) + len(value)))
}

func (s *Skiplist) Size() int {
	return int(s.count.Load())
}

func (s *Skiplist) ApproximateSize() int {
	return int(s.sizeBytes.Load())
}

// Iterator traverses the Skiplist concurrently safely.
type Iterator struct {
	list *Skiplist
	node *Node
}

// NewIterator creates an iterator.
func (s *Skiplist) NewIterator() *Iterator {
	return &Iterator{
		list: s,
		node: nil,
	}
}

// Reset to first element.
func (it *Iterator) SeekToFirst() {
	it.node = it.list.head.getNext(0)
}

// Advance to first node >= target.
func (it *Iterator) Seek(target []byte) {
	current := it.list.head
	currLevel := int(it.list.level.Load())

	for i := currLevel - 1; i >= 0; i-- {
		next := current.getNext(i)
		for next != nil && it.list.cmp.Compare(next.key, target) < 0 {
			current = next
			next = current.getNext(i)
		}
	}
	it.node = current.getNext(0)
}

// Move to next.
func (it *Iterator) Next() {
	if it.node != nil {
		it.node = it.node.getNext(0)
	}
}

// Is valid?
func (it *Iterator) Valid() bool {
	return it.node != nil
}

// Current key.
func (it *Iterator) Key() []byte {
	if it.node == nil {
		return nil
	}
	return it.node.key
}

// Current value.
func (it *Iterator) Value() []byte {
	if it.node == nil {
		return nil
	}
	return it.node.getValue()
}
