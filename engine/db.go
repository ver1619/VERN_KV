// Core DB lifecycle, point lookups, writes, snapshots, iterators, background lifecycle coordination, and statistics.
package engine

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/ver1619/VERN_KV/internal"
	"github.com/ver1619/VERN_KV/internal/cache"
	"github.com/ver1619/VERN_KV/iterators"
	"github.com/ver1619/VERN_KV/manifest"
	"github.com/ver1619/VERN_KV/memtable"
	"github.com/ver1619/VERN_KV/query"
	"github.com/ver1619/VERN_KV/wal"
)

var ErrNotFound = errors.New("key not found")
var ErrPayloadTooLarge = errors.New("payload exceeds maximum allowed size")
var ErrDBClosed = errors.New("database is closed")
var ErrDBLocked = errors.New("database is already locked by another process")

// DB represents the database instance.
type DB struct {
	mu           sync.RWMutex
	flushMu      sync.Mutex
	compactionMu sync.Mutex
	commitMu     sync.Mutex
	writeQueueMu sync.Mutex
	writeQueue   []*writeTask
	writeActive  bool
	writeWg      sync.WaitGroup
	bgWg         sync.WaitGroup
	closed       atomic.Bool
	wal          *wal.WAL
	lockFile     *os.File
	memtable     atomic.Pointer[memtable.Memtable]
	immutables   atomic.Pointer[[]*memtable.Memtable]

	version *VersionSet
	nextSeq uint64
	dir     string
	opts    *Config // Configuration

	manifest    *manifest.Manifest
	nextFileNum uint64
	cache       cache.Cache
	tableCache  *tableCache

	snapshots         *Snapshot // Head of snapshot list
	activeCompactions atomic.Int32
	recoveredFromWAL  atomic.Bool

	bgErr   error      // Background error
	bgErrMu sync.Mutex // Protects bgErr

	stats struct {
		PutCount     atomic.Uint64
		GetCount     atomic.Uint64
		DeleteCount  atomic.Uint64
		ScanCount    atomic.Uint64
		BatchCount   atomic.Uint64
		BatchOpCount atomic.Uint64
		FlushCount   atomic.Uint64
		CompactCount atomic.Uint64
		CacheHits    atomic.Uint64
		CacheMisses  atomic.Uint64
		BloomHits    atomic.Uint64
		BloomMisses  atomic.Uint64
	}
}

const VaultDirName = "kv_vault"

// GetVaultPath returns the path to the kv_vault directory.
// If dir ends with "data" (e.g. "database/data"), it places kv_vault alongside "data" in the database root.
func GetVaultPath(dir string) string {
	clean := filepath.Clean(dir)
	if filepath.Base(clean) == "data" {
		return filepath.Join(filepath.Dir(clean), VaultDirName)
	}
	return filepath.Join(clean, VaultDirName)
}

// GetConfigFilePath returns the path to .config file inside kv_vault, performing migration if needed.
func GetConfigFilePath(dir string) string {
	vaultDir := GetVaultPath(dir)
	_ = os.MkdirAll(vaultDir, 0700)

	vaultConfigPath := filepath.Join(vaultDir, ".config")

	clean := filepath.Clean(dir)
	parentDir := filepath.Dir(clean)

	candidates := []string{
		filepath.Join(dir, ".config"),
		filepath.Join(parentDir, ".config"),
		filepath.Join(parentDir, "kv_vault", ".config"),
	}

	for _, cand := range candidates {
		if cand == vaultConfigPath {
			continue
		}
		if _, err := os.Stat(cand); err == nil {
			if _, err := os.Stat(vaultConfigPath); os.IsNotExist(err) {
				_ = os.Rename(cand, vaultConfigPath)
			} else {
				_ = os.Remove(cand)
			}
		}
	}

	return vaultConfigPath
}

// Open up the database.
func Open(dir string, options ...*Config) (openedDB *DB, err error) {
	opts := DefaultConfig()

	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lockFile, err := acquireFileLock(filepath.Join(dir, "LOCK"))
	if err != nil {
		return nil, err
	}
	defer func() {
		if openedDB == nil && lockFile != nil {
			_ = releaseFileLock(lockFile)
		}
	}()

	// Ensure kv_vault directory exists
	vaultDir := GetVaultPath(dir)
	if err := os.MkdirAll(vaultDir, 0700); err != nil {
		return nil, err
	}

	configFilePath := GetConfigFilePath(dir)

	// 1. Read .config file if present
	if data, err := os.ReadFile(configFilePath); err == nil {
		fileCfg, err := ParseConfigFile(string(data))
		if err != nil {
			return nil, fmt.Errorf("invalid .config file: %w", err)
		}
		opts = fileCfg
	}

	// 2. Override with programmatic options if provided (Programmatic > File > Default)
	if len(options) > 0 && options[0] != nil {
		progOpts := options[0]
		if progOpts.WalDir != "" {
			opts.WalDir = progOpts.WalDir
		}
		if progOpts.MemtableSizeLimit > 0 {
			opts.MemtableSizeLimit = progOpts.MemtableSizeLimit
		}
		if progOpts.BlockSize > 0 {
			opts.BlockSize = progOpts.BlockSize
		}
		if progOpts.L0CompactionTrigger > 0 {
			opts.L0CompactionTrigger = progOpts.L0CompactionTrigger
		}
		if progOpts.L1MaxBytes > 0 {
			opts.L1MaxBytes = progOpts.L1MaxBytes
		}
		if progOpts.MaxKeySize > 0 {
			opts.MaxKeySize = progOpts.MaxKeySize
		}
		if progOpts.MaxValueSize > 0 {
			opts.MaxValueSize = progOpts.MaxValueSize
		}
		opts.CompressionType = progOpts.CompressionType
		opts.SyncWrites = progOpts.SyncWrites
	}

	if opts.MaxKeySize == 0 {
		opts.MaxKeySize = 64 * 1024
	}
	if opts.MaxValueSize == 0 {
		opts.MaxValueSize = 8 * 1024 * 1024
	}

	manifestPath := filepath.Join(dir, "MANIFEST")
	walDir := filepath.Join(dir, opts.WalDir)

	var state *RecoveredState

	// Brand new DB
	if _, err := os.Stat(manifestPath); os.IsNotExist(err) {
		if err := os.MkdirAll(walDir, 0700); err != nil {
			return nil, err
		}

		// Save default .config file in kv_vault for new database if not already present.
		if _, statErr := os.Stat(configFilePath); os.IsNotExist(statErr) {
			_ = os.WriteFile(configFilePath, []byte(DefaultConfigFileContent()), 0600)
		}

		state = &RecoveredState{
			VersionSet: NewVersionSet(),
			Memtable:   memtable.New(),
			NextSeq:    1,
		}

		f, err := os.Create(manifestPath)
		if err != nil {
			return nil, err
		}
		f.Close()
	} else {
		// Recover existing state.
		var err error
		state, err = Recover(dir, walDir, opts.MemtableSizeLimit)
		if err != nil {
			return nil, err
		}
	}

	w, err := wal.OpenWAL(walDir, 64*1024*1024, opts.SyncWrites)
	if err != nil {
		return nil, err
	}

	m, err := manifest.OpenManifest(manifestPath)
	if err != nil {
		return nil, err
	}

	db := &DB{
		wal:         w,
		lockFile:    lockFile,
		version:     state.VersionSet,
		nextSeq:     state.NextSeq,
		dir:         dir,
		opts:        opts,
		manifest:    m,
		nextFileNum: state.NextFileNum + 1,
	}
	lockFile = nil // Ownership transferred to db.Close()
	db.memtable.Store(state.Memtable)
	emptyImms := make([]*memtable.Memtable, 0)
	db.immutables.Store(&emptyImms)

	if db.nextFileNum == 0 {
		db.nextFileNum = 1
	}

	// Double check that all SSTables exist.
	for _, meta := range db.version.GetAllTables() {
		path := filepath.Join(db.dir, fmt.Sprintf("%06d.sst", meta.FileNum))
		if _, err := os.Stat(path); os.IsNotExist(err) {
			db.Close()
			return nil, fmt.Errorf("missing sstable: %s", path)
		}
	}

	// 8MB cache + 128-entry open SSTable reader cache.
	db.cache = cache.NewLRUCache(8 * 1024 * 1024)
	db.tableCache = newTableCache(defaultTableCacheCapacity, db.cache)
	if state.Memtable.Size() > 0 {
		db.recoveredFromWAL.Store(true)
	}

	return db, nil
}

func (db *DB) Close() error {
	db.writeQueueMu.Lock()
	if db.closed.Load() {
		db.writeQueueMu.Unlock()
		return nil
	}
	db.closed.Store(true)
	db.writeQueueMu.Unlock()

	// Wait for any in-flight writers and background flushes/compactions.
	db.writeWg.Wait()
	db.bgWg.Wait()

	// Acquire exclusive lock briefly so active point-reads/iterator opens finish before closing handles.
	db.mu.Lock()
	defer db.mu.Unlock()

	if db.tableCache != nil {
		db.tableCache.CloseAll()
	}
	var closeErr error
	if err := db.wal.Close(); err != nil {
		closeErr = err
	}
	// One last cleanup.
	db.cleanupObsoleteFiles()
	if db.manifest != nil {
		if err := db.manifest.Close(); err != nil && closeErr == nil {
			closeErr = err
		}
	}
	if err := releaseFileLock(db.lockFile); err != nil && closeErr == nil {
		closeErr = err
	}
	db.lockFile = nil
	return closeErr
}

// scheduleFlushAsync launches MaybeScheduleFlush tracked by bgWg. Caller must hold db.mu.
func (db *DB) scheduleFlushAsync() {
	if db.closed.Load() {
		return
	}
	db.bgWg.Add(1)
	go func() {
		defer db.bgWg.Done()
		db.MaybeScheduleFlush()
	}()
}

// TriggerCompactionAsync schedules compaction tracked by bgWg.
func (db *DB) TriggerCompactionAsync() {
	db.mu.RLock()
	if db.closed.Load() {
		db.mu.RUnlock()
		return
	}
	db.bgWg.Add(1)
	db.mu.RUnlock()

	go func() {
		defer db.bgWg.Done()
		db.MaybeScheduleCompaction()
	}()
}

// Delete unused SSTables.
func (db *DB) cleanupObsoleteFiles() {
	// Find them.
	db.version.mu.RLock()
	var obsolete []uint64
	for fileNum := range db.version.Obsolete {
		obsolete = append(obsolete, fileNum)
	}
	db.version.mu.RUnlock()

	// Nuke them.
	for _, fileNum := range obsolete {
		path := filepath.Join(db.dir, fmt.Sprintf("%06d.sst", fileNum))
		if err := os.Remove(path); err == nil || os.IsNotExist(err) {
			// Clear from map.
			db.version.mu.Lock()
			delete(db.version.Obsolete, fileNum)
			db.version.mu.Unlock()
		}
	}
}

func (db *DB) Put(key, value []byte) error {
	if len(key) > db.opts.MaxKeySize || len(value) > db.opts.MaxValueSize {
		return ErrPayloadTooLarge
	}
	db.stats.PutCount.Add(1)
	return db.submitWrite([]wal.LogicalRecord{
		{
			Key:   key,
			Value: value,
			Type:  wal.LogicalTypePut,
		},
	})
}

// Write applies a batch.
func (db *DB) Write(batch *wal.Batch) error {
	db.mu.RLock()
	batch.SeqStart = db.nextSeq
	db.mu.RUnlock()
	return db.submitWrite(batch.Records)
}

func (db *DB) Delete(key []byte) error {
	if len(key) > db.opts.MaxKeySize {
		return ErrPayloadTooLarge
	}
	db.stats.DeleteCount.Add(1)
	return db.submitWrite([]wal.LogicalRecord{
		{
			Key:  key,
			Type: wal.LogicalTypeDelete,
		},
	})
}

func (db *DB) GetWithOptions(key []byte, opts *ReadOptions) ([]byte, error) {
	if err := db.checkBackgroundError(); err != nil {
		return nil, err
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	if db.closed.Load() {
		return nil, ErrDBClosed
	}

	var readSeq uint64
	if opts != nil && opts.Snapshot != nil {
		readSeq = opts.Snapshot.ReadSeq
	} else {
		// Use maximum possible sequence number for point-lookup if no snapshot
		readSeq = ^uint64(0) >> 8
	}
	
	// Create lookup key. Seek will find first internal key >= lookupKey.
	// Since sequence is sorted descending, this finds the highest sequence <= readSeq.
	lookupKey := internal.EncodeInternalKey(key, readSeq, internal.RecordTypeValue)

	// Helper to check an internal iterator for the target key
	checkIterator := func(it iterators.InternalIterator) ([]byte, bool, error) {
		if opts != nil && opts.Snapshot != nil {
			it = iterators.NewVersionFilterIterator(it, readSeq)
		}
		it.Seek(lookupKey)
		if it.Valid() {
			userKey := internal.ExtractUserKey(it.Key())
			if bytes.Equal(userKey, key) {
				_, typ, _ := internal.ExtractTrailer(it.Key())
				if typ == internal.RecordTypeTombstone {
					return nil, true, ErrNotFound
				}
				val, expired := CheckTTL(typ, it.Value())
				if expired {
					return nil, true, ErrNotFound
				}
				return val, true, nil
			}
		}
		return nil, false, nil
	}

	// 1. Check active memtable
	var mtIt iterators.InternalIterator = iterators.NewMemtableIterator(db.memtable.Load())
	if val, found, err := checkIterator(mtIt); found {
		return val, err
	}

	// 2. Check immutable memtables (newest to oldest)
	imms := *db.immutables.Load()
	for i := len(imms) - 1; i >= 0; i-- {
		im := imms[i]
		var imIt iterators.InternalIterator = iterators.NewMemtableIterator(im)
		if val, found, err := checkIterator(imIt); found {
			return val, err
		}
	}

	// 3. Check SSTables (newest to oldest)
	sstables := db.getSortedCandidatedTables()
	for _, meta := range sstables {
		// Key range check.
		if len(meta.SmallestKey) > 0 && len(meta.LargestKey) > 0 {
			smallestUser := internal.ExtractUserKey(meta.SmallestKey)
			largestUser := internal.ExtractUserKey(meta.LargestKey)
			if bytes.Compare(key, smallestUser) < 0 || bytes.Compare(key, largestUser) > 0 {
				continue
			}
		}

		path := filepath.Join(db.dir, fmt.Sprintf("%06d.sst", meta.FileNum))

		// Acquire cached reader to check Bloom Filter without reopening file/footer.
		reader, release, err := db.tableCache.Acquire(meta.FileNum, path)
		if err != nil {
			return nil, err
		}

		// Bloom Filter check
		if !reader.MayContain(key) {
			db.stats.BloomHits.Add(1) // Hit = successfully filtered out
			release()
			continue
		}
		db.stats.BloomMisses.Add(1) // Miss = could not filter, must seek

		// Read data
		sstIt, err := reader.NewBorrowedIterator()
		if err != nil {
			release()
			return nil, err
		}

		var it iterators.InternalIterator = sstIt
		val, found, err := checkIterator(it)
		sstErr := sstIt.Err()
		_ = sstIt.Close()
		release()

		if sstErr != nil {
			return nil, sstErr
		}
		if found {
			return val, err
		}
	}

	return nil, ErrNotFound
}

func (db *DB) Get(key []byte) ([]byte, error) {
	db.stats.GetCount.Add(1)
	return db.GetWithOptions(key, nil)
}

func (db *DB) GetSnapshot() *Snapshot {
	db.mu.Lock()
	defer db.mu.Unlock()

	s := &Snapshot{
		ReadSeq: db.nextSeq - 1,
		db:      db,
	}

	// Add to list.
	s.next = db.snapshots
	if db.snapshots != nil {
		db.snapshots.prev = s
	}
	s.prev = nil
	db.snapshots = s

	return s
}

func (db *DB) ReleaseSnapshot(s *Snapshot) {
	db.mu.Lock()
	defer db.mu.Unlock()

	if s.prev != nil {
		s.prev.next = s.next
	} else {
		db.snapshots = s.next
	}
	if s.next != nil {
		s.next.prev = s.prev
	}

	s.db = nil
	s.prev = nil
	s.next = nil
}

func (db *DB) getOldestSnapshotSeq() uint64 {
	// Caller holds lock.
	oldest := db.nextSeq
	for s := db.snapshots; s != nil; s = s.next {
		if s.ReadSeq < oldest {
			oldest = s.ReadSeq
		}
	}
	return oldest
}

func (db *DB) NewIterator(opts *ReadOptions) (Iterator, error) {
	db.mu.RLock()
	if db.closed.Load() {
		db.mu.RUnlock()
		return nil, ErrDBClosed
	}

	var iters []iterators.InternalIterator

	// Active memtable.
	var mtIt iterators.InternalIterator = iterators.NewMemtableIterator(db.memtable.Load())
	if opts != nil && opts.Snapshot != nil {
		mtIt = iterators.NewVersionFilterIterator(
			mtIt,
			opts.Snapshot.ReadSeq,
		)
	}
	iters = append(iters, mtIt)

	// Immutables.
	imms := *db.immutables.Load()
	for _, im := range imms {
		var imIt iterators.InternalIterator = iterators.NewMemtableIterator(im)
		if opts != nil && opts.Snapshot != nil {
			imIt = iterators.NewVersionFilterIterator(
				imIt,
				opts.Snapshot.ReadSeq,
			)
		}
		iters = append(iters, imIt)
	}

	// SSTables.
	sstables := db.getSortedCandidatedTables()
	validSSTs := make([]iterators.InternalIterator, 0, len(sstables))
	closers := make([]func() error, 0, len(sstables))

	for _, meta := range sstables {
		path := filepath.Join(db.dir, fmt.Sprintf("%06d.sst", meta.FileNum))
		reader, release, err := db.tableCache.Acquire(meta.FileNum, path)
		if err != nil {
			for _, closeFn := range closers {
				_ = closeFn()
			}
			db.mu.RUnlock()
			return nil, fmt.Errorf("failed to open sstable %s: %w", path, err)
		}
		sstIt, err := reader.NewBorrowedIterator()
		if err != nil {
			release()
			for _, closeFn := range closers {
				_ = closeFn()
			}
			db.mu.RUnlock()
			return nil, fmt.Errorf("failed to open sstable %s: %w", path, err)
		}
		closers = append(closers, func() error {
			err := sstIt.Close()
			release()
			return err
		})

		var it iterators.InternalIterator = sstIt
		if opts != nil && opts.Snapshot != nil {
			it = iterators.NewVersionFilterIterator(it, opts.Snapshot.ReadSeq)
		}
		validSSTs = append(validSSTs, it)
	}
	iters = append(iters, validSSTs...)

	db.mu.RUnlock()

	merge := iterators.NewMergeIterator(iters, true)

	return &dbIterator{
		inner:   merge,
		closers: closers,
	}, nil
}

// Return tables ordered by Level ascending (L0 newest FileNum first, then L1..L6).
func (db *DB) getSortedCandidatedTables() []SSTableMeta {
	metas := db.version.GetAllTables()

	sort.Slice(metas, func(i, j int) bool {
		if metas[i].Level != metas[j].Level {
			return metas[i].Level < metas[j].Level
		}
		if metas[i].Level == 0 {
			return metas[i].FileNum > metas[j].FileNum
		}
		if c := compareMetaKeys(metas[i].SmallestKey, metas[j].SmallestKey); c != 0 {
			return c < 0
		}
		return metas[i].FileNum > metas[j].FileNum
	})

	return metas
}

func (db *DB) NewRangeIterator(
	start []byte,
	end []byte,
	opts *ReadOptions,
) (Iterator, error) {
	db.stats.ScanCount.Add(1)
	base, err := db.NewIterator(opts)
	if err != nil {
		return nil, err
	}
	return &scanIterator{
		inner: base,
		start: start,
		end:   end,
	}, nil
}

func (db *DB) NewPrefixIterator(
	prefix []byte,
	opts *ReadOptions,
) (Iterator, error) {
	db.stats.ScanCount.Add(1)
	base, err := db.NewIterator(opts)
	if err != nil {
		return nil, err
	}
	return &scanIterator{
		inner:  base,
		prefix: prefix,
	}, nil
}

// Move active memtable to immutable list.
func (db *DB) rotateMemtableLocked() {
	frozen := db.memtable.Load()
	imms := *db.immutables.Load()
	newImms := make([]*memtable.Memtable, len(imms)+1)
	copy(newImms, imms)
	newImms[len(imms)] = frozen
	db.immutables.Store(&newImms)
	
	newMem := memtable.New()
	db.memtable.Store(newMem)
}

// Rotate and schedule flush.
func (db *DB) freezeMemtable() {
	db.mu.Lock()
	db.rotateMemtableLocked()
	db.mu.Unlock()

	db.MaybeScheduleFlush()
}

func (db *DB) MaybeScheduleFlush() {
	db.stats.FlushCount.Add(1)

	db.flushMu.Lock()
	defer db.flushMu.Unlock()

	defer func() {
		if r := recover(); r != nil {
			db.setBackgroundError(fmt.Errorf("panic in flush: %v", r))
		}
	}()

	for {
		runtime.Gosched()
		db.mu.Lock()
		imms := *db.immutables.Load()
		if len(imms) == 0 {
			db.mu.Unlock()
			break
		}
		im := imms[0]

		fileNum := db.nextFileNum
		db.nextFileNum++
		db.mu.Unlock()

		// Flush it.
		meta, err := db.flushMemtable(im, fileNum)
		if err != nil {
			db.setBackgroundError(err)
			return
		}

		// Commit.
		db.mu.Lock()

		if err := db.version.AddTable(meta); err != nil {
			db.mu.Unlock()
			db.setBackgroundError(err)
			return
		}

		db.version.SetWALCutoff(meta.LargestSeq)

		if err := db.rewriteManifest(); err != nil {
			db.mu.Unlock()
			db.setBackgroundError(err)
			return
		}

		imms = *db.immutables.Load()
		newImms := make([]*memtable.Memtable, len(imms)-1)
		copy(newImms, imms[1:])
		db.immutables.Store(&newImms)
		db.mu.Unlock()

		// Truncate WAL.
		if meta.LargestSeq > 0 {
			if err := db.wal.Truncate(meta.LargestSeq); err != nil {
				db.setBackgroundError(err)
			}
		}
	}

	// Compact if needed.
	if !db.closed.Load() {
		db.MaybeScheduleCompaction()
	}

	// Cleanup.
	db.cleanupObsoleteFiles()
}

func (db *DB) setBackgroundError(err error) {
	db.bgErrMu.Lock()
	defer db.bgErrMu.Unlock()
	if db.bgErr == nil {
		db.bgErr = err
	}
}

func (db *DB) checkBackgroundError() error {
	db.bgErrMu.Lock()
	defer db.bgErrMu.Unlock()
	return db.bgErr
}

// rewriteManifest atomically completely replaces the manifest with current state.
func (db *DB) rewriteManifest() error {
	var records []manifest.Record

	tables := db.version.GetAllTables()
	db.version.mu.RLock()
	cutoff := db.version.WALCutoffSeq
	db.version.mu.RUnlock()

	for _, meta := range tables {
		records = append(records, manifest.Record{
			Type: manifest.RecordTypeAddSSTable,
			Data: manifest.AddSSTable{
				FileNum:     meta.FileNum,
				Level:       meta.Level,
				SmallestKey: meta.SmallestKey,
				LargestKey:  meta.LargestKey,
				SmallestSeq: meta.SmallestSeq,
				LargestSeq:  meta.LargestSeq,
				FileSize:    meta.FileSize,
			},
		})
	}

	records = append(records, manifest.Record{
		Type: manifest.RecordTypeSetWALCutoff,
		Data: manifest.SetWALCutoff{Seq: cutoff},
	})

	manifestPath := filepath.Join(db.dir, "MANIFEST")
	if db.manifest != nil {
		if err := db.manifest.Close(); err != nil {
			return err
		}
		db.manifest = nil
	}

	if err := manifest.Rewrite(manifestPath, records); err != nil {
		if m, reopenErr := manifest.OpenManifest(manifestPath); reopenErr == nil {
			db.manifest = m
		}
		return err
	}

	m, err := manifest.OpenManifest(manifestPath)
	if err != nil {
		return err
	}
	db.manifest = m
	return nil
}

// CompactManifest rewrites the manifest.
func (db *DB) CompactManifest() error {
	db.mu.Lock()
	defer db.mu.Unlock()

	// Snapshot state.
	var records []manifest.Record

	// Tables.
	for _, meta := range db.version.GetAllTables() {
		records = append(records, manifest.Record{
			Type: manifest.RecordTypeAddSSTable,
			Data: manifest.AddSSTable{
				FileNum:     meta.FileNum,
				Level:       meta.Level,
				SmallestKey: meta.SmallestKey,
				LargestKey:  meta.LargestKey,
				SmallestSeq: meta.SmallestSeq,
				LargestSeq:  meta.LargestSeq,
				FileSize:    meta.FileSize,
			},
		})
	}

	// WAL Cutoff.
	records = append(records, manifest.Record{
		Type: manifest.RecordTypeSetWALCutoff,
		Data: manifest.SetWALCutoff{Seq: db.version.WALCutoffSeq},
	})

	// Rewrite.
	manifestPath := filepath.Join(db.dir, "MANIFEST")

	if err := db.manifest.Close(); err != nil {
		return err
	}

	if err := manifest.Rewrite(manifestPath, records); err != nil {
		// Try to recover.
		m, reopenErr := manifest.OpenManifest(manifestPath)
		if reopenErr == nil {
			db.manifest = m
		}
		return err
	}

	// Reopen.
	m, err := manifest.OpenManifest(manifestPath)
	if err != nil {
		return err
	}
	db.manifest = m

	return nil
}

// Scan returns a KVStream over the range [start, end).
func (db *DB) Scan(start, end []byte) (query.KVStream, error) {
	it, err := db.NewRangeIterator(start, end, nil)
	return query.FromIterator(it, err)
}

// Prefix returns a KVStream for keys matching the given prefix.
func (db *DB) Prefix(prefix []byte) (query.KVStream, error) {
	it, err := db.NewPrefixIterator(prefix, nil)
	return query.FromIterator(it, err)
}

// All returns a KVStream over the entire database.
func (db *DB) All() (query.KVStream, error) {
	db.stats.ScanCount.Add(1)
	it, err := db.NewIterator(nil)
	return query.FromIterator(it, err)
}

// ApplyConfig reloads live configuration options into the active database instance.
func (db *DB) ApplyConfig(cfg *Config) {
	db.mu.Lock()
	defer db.mu.Unlock()

	if cfg == nil {
		return
	}
	db.opts = cfg
	if db.wal != nil {
		db.wal.SetSyncWrites(cfg.SyncWrites)
	}
}

// Stats returns current database statistics.
func (db *DB) Stats() query.DBStats {
	db.version.mu.RLock()

	l0Files := len(db.version.Levels[0])
	var totalSSTables int
	var totalDiskSize int64
	var levelFiles [NumLevels]int
	var levelBytes [NumLevels]int64

	for l, files := range db.version.Levels {
		levelFiles[l] = len(files)
		totalSSTables += len(files)
		for _, f := range files {
			levelBytes[l] += f.FileSize
			totalDiskSize += f.FileSize
		}
	}

	db.version.mu.RUnlock()

	// WAL stats
	walStats := db.wal.Stats()

	// Cache stats
	var cacheSize, cacheUsage int
	var cacheHits, cacheMisses uint64
	if db.cache != nil {
		cacheHits, cacheMisses = db.cache.Stats()
		if lru, ok := db.cache.(*cache.LRUCache); ok {
			cacheSize = lru.Capacity()
			cacheUsage = lru.Usage()
		}
	}

	db.mu.RLock()
	nextSeq := db.nextSeq
	nextFileNum := db.nextFileNum
	flushThreshold := db.opts.MemtableSizeLimit
	compressionType := db.opts.CompressionType
	blockSize := db.opts.BlockSize
	memtableSize := db.memtable.Load().ApproximateSize()
	memtableEntries := db.memtable.Load().Size()
	db.mu.RUnlock()

	return query.DBStats{
		PutCount:     db.stats.PutCount.Load(),
		GetCount:     db.stats.GetCount.Load(),
		DeleteCount:  db.stats.DeleteCount.Load(),
		ScanCount:    db.stats.ScanCount.Load(),
		BatchCount:   db.stats.BatchCount.Load(),
		BatchOpCount: db.stats.BatchOpCount.Load(),

		FlushCount:        db.stats.FlushCount.Load(),
		CompactCount:      db.stats.CompactCount.Load(),
		ActiveCompactions: int(db.activeCompactions.Load()),
		RecoveredFromWAL:  db.recoveredFromWAL.Load(),

		CacheHits:   cacheHits,
		CacheMisses: cacheMisses,
		CacheSize:   cacheSize,
		CacheUsage:  cacheUsage,

		BloomHits:   db.stats.BloomHits.Load(),
		BloomMisses: db.stats.BloomMisses.Load(),

		ActiveLevel0:  l0Files,
		TotalSSTables: totalSSTables,
		MemtableSize:  memtableSize,
		TotalDiskSize: totalDiskSize,

		LevelFiles: levelFiles,
		LevelBytes: levelBytes,

		MemtableEntries: memtableEntries,
		FlushThreshold:  flushThreshold,

		WALSegmentCount: walStats.SegmentCount,
		WALTotalSize:    walStats.TotalSize,
		ActiveWALName:   walStats.ActiveName,
		SyncWrites:      walStats.SyncWrites,

		CompressionType: compressionType,
		BlockSize:       blockSize,

		NextSeq:     nextSeq,
		NextFileNum: nextFileNum,
	}
}
