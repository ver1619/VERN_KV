// Redis RESP2 TCP wire protocol parser and command dispatcher for KV, TTL, scan, admin, and packed binary/JSON vector commands (VADD, VSEARCH, VDEL, VINFO).
package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/ver1619/VERN_KV/engine"
	"github.com/ver1619/VERN_KV/vector"
)

const (
	maxRESPArrayLen = 1024
	maxRESPBulkLen  = 16 * 1024 * 1024 // 16 MB
	maxRESPInline   = 64 * 1024
	respReadTimeout = 5 * time.Minute
	maxTTLSeconds   = math.MaxInt64 / int64(time.Second)
	maxTTLMillis    = math.MaxInt64 / int64(time.Millisecond)
)

func (s *Server) serveRESP(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-s.quit:
				return
			default:
				continue
			}
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			s.handleRESPConn(c)
		}(conn)
	}
}

func (s *Server) handleRESPConn(conn net.Conn) {
	defer conn.Close()

	// Close connection promptly on server shutdown.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-s.quit:
			_ = conn.Close()
		case <-done:
		}
	}()

	r := bufio.NewReaderSize(conn, 32*1024)
	w := bufio.NewWriterSize(conn, 32*1024)
	authed := !s.requiresAuth()

	for {
		_ = conn.SetReadDeadline(time.Now().Add(respReadTimeout))
		args, err := readRESPCommand(r)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return
			}
			writeRESPError(w, "ERR "+err.Error())
			_ = w.Flush()
			return
		}
		if len(args) == 0 {
			continue
		}

		cmd := strings.ToUpper(string(args[0]))
		if cmd == "QUIT" {
			writeRESPSimple(w, "OK")
			_ = w.Flush()
			return
		}

		if cmd == "AUTH" {
			if !s.requiresAuth() {
				writeRESPSimple(w, "OK")
				_ = w.Flush()
				continue
			}
			var user, pass string
			if len(args) == 2 {
				pass = string(args[1])
			} else if len(args) == 3 {
				user = string(args[1])
				pass = string(args[2])
			} else {
				writeRESPError(w, "ERR wrong number of arguments for 'auth' command")
				_ = w.Flush()
				continue
			}
			if !s.verifyCredentials(user, pass) {
				writeRESPError(w, "WRONGPASS invalid username-password pair")
				_ = w.Flush()
				continue
			}
			authed = true
			writeRESPSimple(w, "OK")
			_ = w.Flush()
			continue
		}

		if cmd == "PING" {
			if len(args) == 1 {
				writeRESPSimple(w, "PONG")
			} else {
				writeRESPBulk(w, args[1])
			}
			_ = w.Flush()
			continue
		}

		if !authed {
			writeRESPError(w, "NOAUTH Authentication required.")
			_ = w.Flush()
			continue
		}

		s.dispatchRESP(w, cmd, args)
		if err := w.Flush(); err != nil {
			return
		}
	}
}

func (s *Server) dispatchRESP(w *bufio.Writer, cmd string, args [][]byte) {
	switch cmd {
	case "COMMAND":
		writeRESPArrayHeader(w, 0)

	case "GET":
		if len(args) != 2 {
			writeRESPError(w, "ERR wrong number of arguments for 'get' command")
			return
		}
		val, err := s.db.Get(args[1])
		if errors.Is(err, engine.ErrNotFound) {
			writeRESPNullBulk(w)
			return
		}
		if err != nil {
			writeRESPError(w, "ERR "+err.Error())
			return
		}
		writeRESPBulk(w, val)

	case "MGET":
		if len(args) < 2 {
			writeRESPError(w, "ERR wrong number of arguments for 'mget' command")
			return
		}
		writeRESPArrayHeader(w, len(args)-1)
		for _, key := range args[1:] {
			val, err := s.db.Get(key)
			if err != nil {
				writeRESPNullBulk(w)
			} else {
				writeRESPBulk(w, val)
			}
		}

	case "SET":
		if len(args) < 3 {
			writeRESPError(w, "ERR wrong number of arguments for 'set' command")
			return
		}
		var ttl time.Duration
		if len(args) > 3 {
			if len(args) != 5 {
				writeRESPError(w, "ERR syntax error")
				return
			}
			opt := strings.ToUpper(string(args[3]))
			n, err := strconv.ParseInt(string(args[4]), 10, 64)
			if err != nil || n <= 0 {
				writeRESPError(w, "ERR invalid expire time in 'set' command")
				return
			}
			switch opt {
			case "EX":
				if n > maxTTLSeconds {
					writeRESPError(w, "ERR invalid expire time in 'set' command")
					return
				}
				ttl = time.Duration(n) * time.Second
			case "PX":
				if n > maxTTLMillis {
					writeRESPError(w, "ERR invalid expire time in 'set' command")
					return
				}
				ttl = time.Duration(n) * time.Millisecond
			default:
				writeRESPError(w, "ERR syntax error")
				return
			}
		}
		var err error
		if ttl > 0 {
			err = s.db.PutWithTTL(args[1], args[2], ttl)
		} else {
			err = s.db.Put(args[1], args[2])
		}
		if err != nil {
			writeRESPError(w, "ERR "+err.Error())
			return
		}
		writeRESPSimple(w, "OK")

	case "SETEX":
		if len(args) != 4 {
			writeRESPError(w, "ERR wrong number of arguments for 'setex' command")
			return
		}
		secs, err := strconv.ParseInt(string(args[2]), 10, 64)
		if err != nil || secs <= 0 || secs > maxTTLSeconds {
			writeRESPError(w, "ERR invalid expire time in 'setex' command")
			return
		}
		if err := s.db.PutWithTTL(args[1], args[3], time.Duration(secs)*time.Second); err != nil {
			writeRESPError(w, "ERR "+err.Error())
			return
		}
		writeRESPSimple(w, "OK")

	case "DEL":
		if len(args) < 2 {
			writeRESPError(w, "ERR wrong number of arguments for 'del' command")
			return
		}
		deleted := 0
		batch := engine.NewWriteBatch()
		for _, k := range args[1:] {
			if _, err := s.db.Get(k); err == nil {
				deleted++
			}
			batch.Delete(k)
		}
		if err := s.db.CommitBatch(batch); err != nil {
			writeRESPError(w, "ERR "+err.Error())
			return
		}
		writeRESPInt(w, deleted)

	case "EXISTS":
		if len(args) < 2 {
			writeRESPError(w, "ERR wrong number of arguments for 'exists' command")
			return
		}
		found := 0
		for _, k := range args[1:] {
			if _, err := s.db.Get(k); err == nil {
				found++
			}
		}
		writeRESPInt(w, found)

	case "KEYS":
		if len(args) != 2 {
			writeRESPError(w, "ERR wrong number of arguments for 'keys' command")
			return
		}
		prefix := bytes.TrimSuffix(args[1], []byte("*"))
		var it engine.Iterator
		var err error
		if len(prefix) > 0 && !bytes.Equal(args[1], []byte("*")) {
			it, err = s.db.NewPrefixIterator(prefix, nil)
		} else {
			it, err = s.db.NewIterator(nil)
		}
		if err != nil {
			writeRESPError(w, "ERR "+err.Error())
			return
		}
		defer it.Close()

		var keys [][]byte
		for it.SeekToFirst(); it.Valid(); it.Next() {
			k := make([]byte, len(it.Key()))
			copy(k, it.Key())
			keys = append(keys, k)
		}
		writeRESPArrayHeader(w, len(keys))
		for _, k := range keys {
			writeRESPBulk(w, k)
		}

	case "SCAN":
		if len(args) < 2 {
			writeRESPError(w, "ERR wrong number of arguments for 'scan' command")
			return
		}
		cursor, err := strconv.Atoi(string(args[1]))
		if err != nil || cursor < 0 {
			writeRESPError(w, "ERR invalid cursor")
			return
		}
		count := 100
		var prefix []byte
		for i := 2; i+1 < len(args); i += 2 {
			opt := strings.ToUpper(string(args[i]))
			switch opt {
			case "MATCH":
				pat := args[i+1]
				if !bytes.Equal(pat, []byte("*")) {
					prefix = bytes.TrimSuffix(pat, []byte("*"))
				}
			case "COUNT":
				c, err := strconv.Atoi(string(args[i+1]))
				if err != nil || c <= 0 {
					writeRESPError(w, "ERR syntax error")
					return
				}
				if c > 10000 {
					c = 10000
				}
				count = c
			default:
				writeRESPError(w, "ERR syntax error")
				return
			}
		}

		var it engine.Iterator
		if len(prefix) > 0 {
			it, err = s.db.NewPrefixIterator(prefix, nil)
		} else {
			it, err = s.db.NewIterator(nil)
		}
		if err != nil {
			writeRESPError(w, "ERR "+err.Error())
			return
		}
		defer it.Close()

		var keys [][]byte
		idx := 0
		hasMore := false
		for it.SeekToFirst(); it.Valid(); it.Next() {
			if idx < cursor {
				idx++
				continue
			}
			if len(keys) >= count {
				hasMore = true
				break
			}
			k := make([]byte, len(it.Key()))
			copy(k, it.Key())
			keys = append(keys, k)
			idx++
		}
		nextCursor := "0"
		if hasMore {
			nextCursor = strconv.Itoa(cursor + len(keys))
		}
		writeRESPArrayHeader(w, 2)
		writeRESPBulk(w, []byte(nextCursor))
		writeRESPArrayHeader(w, len(keys))
		for _, k := range keys {
			writeRESPBulk(w, k)
		}

	case "DBSIZE":
		it, err := s.db.NewIterator(nil)
		if err != nil {
			writeRESPError(w, "ERR "+err.Error())
			return
		}
		defer it.Close()
		count := 0
		for it.SeekToFirst(); it.Valid(); it.Next() {
			count++
		}
		writeRESPInt(w, count)

	case "INFO":
		st := s.db.Stats()
		info := fmt.Sprintf(
			"# Server\r\nvernkv_version:1.0.0\r\n# Stats\r\ntotal_puts:%d\r\ntotal_gets:%d\r\ntotal_deletes:%d\r\ntotal_scans:%d\r\nmemtable_entries:%d\r\nmemtable_bytes:%d\r\ntotal_sstables:%d\r\ntotal_disk_bytes:%d\r\nwal_segments:%d\r\n",
			st.PutCount, st.GetCount, st.DeleteCount, st.ScanCount,
			st.MemtableEntries, st.MemtableSize, st.TotalSSTables, st.TotalDiskSize, st.WALSegmentCount,
		)
		writeRESPBulk(w, []byte(info))

	case "COMPACT":
		s.db.TriggerCompactionAsync()
		writeRESPSimple(w, "Background compaction started")

	case "VADD":
		s.handleRESPVAdd(w, args)

	case "VSEARCH":
		s.handleRESPVSearch(w, args)

	case "VDEL":
		s.handleRESPVDel(w, args)

	case "VINFO":
		s.handleRESPVInfo(w, args)

	default:
		writeRESPError(w, fmt.Sprintf("ERR unknown command '%s'", cmd))
	}
}

func parseRESPVector(raw []byte) ([]float32, error) {
	if len(raw) > 0 && raw[0] == '[' {
		var vec []float32
		if err := json.Unmarshal(raw, &vec); err == nil && len(vec) > 0 {
			return vec, nil
		}
	}
	return vector.DecodeFloat32LE(raw)
}

// VADD <index> <id> <vec_bytes_or_json> [METRIC cosine|dot|l2] [TYPE flat|hnsw] [META <json>] [DOC <text>] [EX <sec>]
func (s *Server) handleRESPVAdd(w *bufio.Writer, args [][]byte) {
	if len(args) < 4 {
		writeRESPError(w, "ERR wrong number of arguments for 'vadd' command")
		return
	}
	store, err := s.vectors()
	if err != nil {
		writeRESPError(w, "ERR "+err.Error())
		return
	}

	index := string(args[1])
	id := string(args[2])
	vec, err := parseRESPVector(args[3])
	if err != nil {
		writeRESPError(w, "ERR "+err.Error())
		return
	}

	item := vector.Item{ID: id, Vector: vec}
	var opts vector.IndexOptions

	for i := 4; i < len(args); i += 2 {
		if i+1 >= len(args) {
			writeRESPError(w, "ERR syntax error in 'vadd' command")
			return
		}
		opt := strings.ToUpper(string(args[i]))
		val := args[i+1]
		switch opt {
		case "METRIC":
			m, err := vector.ParseMetric(string(val))
			if err != nil {
				writeRESPError(w, "ERR "+err.Error())
				return
			}
			opts.Metric = m
			opts.MetricSet = true
		case "TYPE":
			t, err := vector.ParseIndexType(string(val))
			if err != nil {
				writeRESPError(w, "ERR "+err.Error())
				return
			}
			opts.IndexType = t
			opts.TypeSet = true
		case "META":
			var meta map[string]any
			if err := json.Unmarshal(val, &meta); err != nil {
				writeRESPError(w, "ERR invalid META JSON")
				return
			}
			item.Meta = meta
		case "DOC":
			item.Doc = string(val)
		case "EX":
			secs, err := strconv.ParseInt(string(val), 10, 64)
			if err != nil || secs <= 0 || secs > maxTTLSeconds {
				writeRESPError(w, "ERR invalid expire time in 'vadd' command")
				return
			}
			item.TTLSeconds = secs
		default:
			writeRESPError(w, "ERR syntax error in 'vadd' command")
			return
		}
	}

	if err := store.Upsert(index, opts, []vector.Item{item}); err != nil {
		writeRESPError(w, "ERR "+err.Error())
		return
	}
	writeRESPSimple(w, "OK")
}

// VSEARCH <index> <vec_bytes_or_json> [TOP <k>] [FILTER <json>] [WITHMETA] [WITHDOC]
func (s *Server) handleRESPVSearch(w *bufio.Writer, args [][]byte) {
	if len(args) < 3 {
		writeRESPError(w, "ERR wrong number of arguments for 'vsearch' command")
		return
	}
	store, err := s.vectors()
	if err != nil {
		writeRESPError(w, "ERR "+err.Error())
		return
	}

	index := string(args[1])
	vec, err := parseRESPVector(args[2])
	if err != nil {
		writeRESPError(w, "ERR "+err.Error())
		return
	}

	req := vector.SearchRequest{
		Vector: vec,
		TopK:   10,
	}
	for i := 3; i < len(args); {
		opt := strings.ToUpper(string(args[i]))
		switch opt {
		case "WITHMETA":
			req.IncludeMeta = true
			i++
		case "WITHDOC":
			req.IncludeDoc = true
			i++
		case "TOP":
			if i+1 >= len(args) {
				writeRESPError(w, "ERR syntax error in 'vsearch' command")
				return
			}
			k, err := strconv.Atoi(string(args[i+1]))
			if err != nil || k <= 0 {
				writeRESPError(w, "ERR invalid TOP count in 'vsearch' command")
				return
			}
			req.TopK = k
			i += 2
		case "FILTER":
			if i+1 >= len(args) {
				writeRESPError(w, "ERR syntax error in 'vsearch' command")
				return
			}
			var flt vector.Filter
			if err := json.Unmarshal(args[i+1], &flt); err != nil {
				writeRESPError(w, "ERR invalid FILTER JSON")
				return
			}
			req.Filter = flt
			i += 2
		default:
			writeRESPError(w, "ERR syntax error in 'vsearch' command")
			return
		}
	}

	results, err := store.Search(index, req)
	if err != nil {
		writeRESPError(w, "ERR "+err.Error())
		return
	}

	writeRESPArrayHeader(w, len(results))
	for _, r := range results {
		elemCount := 2
		if req.IncludeMeta {
			elemCount++
		}
		if req.IncludeDoc {
			elemCount++
		}
		writeRESPArrayHeader(w, elemCount)
		writeRESPBulk(w, []byte(r.ID))
		writeRESPBulk(w, []byte(strconv.FormatFloat(float64(r.Score), 'f', 6, 32)))
		if req.IncludeMeta {
			if len(r.Meta) == 0 {
				writeRESPBulk(w, []byte("{}"))
			} else {
				mBytes, _ := json.Marshal(r.Meta)
				writeRESPBulk(w, mBytes)
			}
		}
		if req.IncludeDoc {
			writeRESPBulk(w, []byte(r.Doc))
		}
	}
}

func (s *Server) handleRESPVDel(w *bufio.Writer, args [][]byte) {
	if len(args) != 3 {
		writeRESPError(w, "ERR wrong number of arguments for 'vdel' command")
		return
	}
	store, err := s.vectors()
	if err != nil {
		writeRESPError(w, "ERR "+err.Error())
		return
	}
	deleted, err := store.Delete(string(args[1]), string(args[2]))
	if err != nil {
		writeRESPError(w, "ERR "+err.Error())
		return
	}
	if deleted {
		writeRESPInt(w, 1)
	} else {
		writeRESPInt(w, 0)
	}
}

func (s *Server) handleRESPVInfo(w *bufio.Writer, args [][]byte) {
	store, err := s.vectors()
	if err != nil {
		writeRESPError(w, "ERR "+err.Error())
		return
	}
	if len(args) == 1 {
		b, _ := json.Marshal(store.ListIndexes())
		writeRESPBulk(w, b)
		return
	}
	if len(args) == 2 {
		info, ok := store.Info(string(args[1]))
		if !ok {
			writeRESPError(w, "ERR "+vector.ErrIndexNotFound.Error())
			return
		}
		b, _ := json.Marshal(info)
		writeRESPBulk(w, b)
		return
	}
	writeRESPError(w, "ERR wrong number of arguments for 'vinfo' command")
}

func readRESPCommand(r *bufio.Reader) ([][]byte, error) {
	line, err := readLineCRLF(r, maxRESPInline)
	if err != nil {
		return nil, err
	}
	if len(line) == 0 {
		return nil, nil
	}

	if line[0] != '*' {
		// Inline command support.
		fields := strings.Fields(string(line))
		args := make([][]byte, len(fields))
		for i, f := range fields {
			args[i] = []byte(f)
		}
		return args, nil
	}

	arrLen, err := strconv.Atoi(string(line[1:]))
	if err != nil || arrLen < 0 || arrLen > maxRESPArrayLen {
		return nil, fmt.Errorf("invalid multibulk length")
	}
	args := make([][]byte, 0, arrLen)
	for i := 0; i < arrLen; i++ {
		hdr, err := readLineCRLF(r, 64)
		if err != nil {
			return nil, err
		}
		if len(hdr) == 0 || hdr[0] != '$' {
			return nil, fmt.Errorf("expected '$' bulk prefix")
		}
		bulkLen, err := strconv.Atoi(string(hdr[1:]))
		if err != nil || bulkLen < 0 || bulkLen > maxRESPBulkLen {
			return nil, fmt.Errorf("invalid bulk length")
		}
		buf := make([]byte, bulkLen+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		if buf[bulkLen] != '\r' || buf[bulkLen+1] != '\n' {
			return nil, fmt.Errorf("expected CRLF after bulk payload")
		}
		args = append(args, buf[:bulkLen])
	}
	return args, nil
}

func readLineCRLF(r *bufio.Reader, maxLen int) ([]byte, error) {
	var out []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		if len(out)+len(frag) > maxLen {
			return nil, fmt.Errorf("line exceeds maximum length")
		}
		out = append(out, frag...)
		if !isPrefix {
			return out, nil
		}
	}
}

func sanitizeRESPLine(msg string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(msg)
}

func writeRESPSimple(w *bufio.Writer, msg string) {
	_, _ = fmt.Fprintf(w, "+%s\r\n", sanitizeRESPLine(msg))
}

func writeRESPError(w *bufio.Writer, msg string) {
	_, _ = fmt.Fprintf(w, "-%s\r\n", sanitizeRESPLine(msg))
}

func writeRESPInt(w *bufio.Writer, n int) {
	_, _ = fmt.Fprintf(w, ":%d\r\n", n)
}

func writeRESPNullBulk(w *bufio.Writer) {
	_, _ = w.WriteString("$-1\r\n")
}

func writeRESPBulk(w *bufio.Writer, b []byte) {
	_, _ = fmt.Fprintf(w, "$%d\r\n", len(b))
	_, _ = w.Write(b)
	_, _ = w.WriteString("\r\n")
}

func writeRESPArrayHeader(w *bufio.Writer, n int) {
	_, _ = fmt.Fprintf(w, "*%d\r\n", n)
}
