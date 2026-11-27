// SSTable file reader verifying footers, loading Bloom filters and index blocks, and caching decoded blocks.
package sstable

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"

	"github.com/ver1619/VERN_KV/internal/cache"
)

// Reader reads an SSTable.
type Reader struct {
	file *os.File
	size int64
	path string

	filterPolicy FilterPolicy
	filterData   []byte
	cache        cache.Cache
}

func NewReader(path string, cache cache.Cache) (*Reader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}

	r := &Reader{
		file:         f,
		size:         info.Size(),
		path:         path,
		filterPolicy: NewBloomFilter(10), // Expect compatible filter
		cache:        cache,
	}

	if err := r.loadFilter(); err != nil {
		// Filter errors are non-fatal.
	}

	return r, nil
}

func (r *Reader) loadFilter() error {
	footer, err := r.ReadFooter()
	if err != nil {
		return err
	}

	// Read MetaIndex
	metaIndexBlock, err := r.ReadBlock(footer.MetaindexHandle)
	if err != nil {
		return err
	}

	// Find filter.
	filterName := "vern.filter.bloom"
	metaIndexBlock.Seek([]byte(filterName))

	if metaIndexBlock.Valid() && string(metaIndexBlock.Key()) == filterName {
		filterHandle := DecodeBlockHandle(metaIndexBlock.Value())

		// Read filter data.
		data := make([]byte, filterHandle.Length)
		n, err := r.file.ReadAt(data, int64(filterHandle.Offset))
		if err != nil {
			return err
		}
		if uint64(n) != filterHandle.Length {
			return errors.New("incomplete filter read")
		}

		r.filterData = data
	}

	return nil
}

func (r *Reader) Close() error {
	return r.file.Close()
}

func (r *Reader) MayContain(key []byte) bool {
	if r.filterData == nil || r.filterPolicy == nil {
		return true // Assume match if no filter.
	}
	return r.filterPolicy.KeyMayMatch(key, r.filterData)
}

func (r *Reader) ReadBlock(handle BlockHandle) (*BlockIterator, error) {
	// Query cache.
	var cacheKey string
	if r.cache != nil {
		cacheKey = fmt.Sprintf("%s|%d", r.path, handle.Offset)
		if data := r.cache.Get(cacheKey); data != nil {
			return NewBlockIterator(data), nil
		}
	}

	// Read block data.
	data := make([]byte, handle.Length)
	n, err := r.file.ReadAt(data, int64(handle.Offset))
	if err != nil {
		return nil, err
	}
	if uint64(n) != handle.Length {
		return nil, errors.New("incomplete block read")
	}

	// Verify Checksum
	if len(data) < 5 { // 1 byte type + 4 bytes CRC
		return nil, errors.New("block too short for checksum")
	}

	content := data[:len(data)-4]
	expectedCRC := binary.LittleEndian.Uint32(data[len(data)-4:])
	actualCRC := crc32.ChecksumIEEE(content)

	if actualCRC != expectedCRC {
		return nil, errors.New("block checksum mismatch")
	}

	// Check compression type.
	cType := content[len(content)-1]
	payload := content[:len(content)-1]

	decoded, err := decompressBlock(payload, cType)
	if err != nil {
		return nil, err
	}

	// Cache decoded block.
	if r.cache != nil {
		r.cache.Put(cacheKey, decoded)
	}

	return NewBlockIterator(decoded), nil
}

func (r *Reader) ReadFooter() (Footer, error) {
	if r.size < int64(FooterSize) {
		return Footer{}, ErrCorruptSSTable
	}

	data := make([]byte, FooterSize)
	_, err := r.file.ReadAt(data, r.size-int64(FooterSize))
	if err != nil {
		return Footer{}, err
	}

	return DecodeFooter(data)
}

func (r *Reader) NewIterator() (*TableIterator, error) {
	return r.newIterator(true)
}

// NewBorrowedIterator returns an iterator whose Close() does not close the shared Reader.
func (r *Reader) NewBorrowedIterator() (*TableIterator, error) {
	return r.newIterator(false)
}

func (r *Reader) newIterator(owned bool) (*TableIterator, error) {
	footer, err := r.ReadFooter()
	if err != nil {
		return nil, err
	}

	indexBlock, err := r.ReadBlock(footer.IndexHandle)
	if err != nil {
		return nil, err
	}

	return &TableIterator{
		reader:      r,
		index:       indexBlock,
		ownedReader: owned,
	}, nil
}

// TableIterator traverses an SSTable.
type TableIterator struct {
	reader      *Reader
	index       *BlockIterator
	data        *BlockIterator
	ownedReader bool

	valid bool
	err   error
}

func (it *TableIterator) Valid() bool {
	return it.valid && it.err == nil
}

// Err returns any I/O or corruption error encountered during iteration.
func (it *TableIterator) Err() error {
	return it.err
}

func (it *TableIterator) Key() []byte {
	return it.data.Key()
}

func (it *TableIterator) Value() []byte {
	return it.data.Value()
}

func (it *TableIterator) SeekToFirst() {
	it.index.SeekToFirst()
	it.loadDataBlock()
	if it.data != nil {
		it.data.SeekToFirst()
		it.valid = it.data.Valid()
	} else {
		it.valid = false
	}
}

func (it *TableIterator) Seek(key []byte) {
	it.err = nil
	it.index.Seek(key)
	it.loadDataBlock()
	if it.data == nil {
		it.valid = false
		return
	}
	it.data.Seek(key)
	if it.data.Err() != nil {
		it.err = it.data.Err()
		it.valid = false
		return
	}
	if !it.data.Valid() {
		// Target falls between this block's last key and the index separator; advance to next block.
		it.index.Next()
		it.loadDataBlock()
		if it.data != nil {
			it.data.SeekToFirst()
			it.valid = it.data.Valid()
		} else {
			it.valid = false
		}
		return
	}
	it.valid = true
}

func (it *TableIterator) Next() {
	if it.data == nil {
		return
	}
	it.data.Next()
	if !it.data.Valid() {
		// Advance to next block.
		it.index.Next()
		it.loadDataBlock()
		if it.data != nil {
			it.data.SeekToFirst()
			it.valid = it.data.Valid()
		} else {
			it.valid = false
		}
	} else {
		it.valid = true
	}
}

func (it *TableIterator) loadDataBlock() {
	if !it.index.Valid() {
		it.data = nil
		it.valid = false
		return
	}

	// Decode block handle.
	handle := DecodeBlockHandle(it.index.Value())

	block, err := it.reader.ReadBlock(handle)
	if err != nil {
		it.err = err
		it.valid = false
		return
	}
	it.data = block
}
