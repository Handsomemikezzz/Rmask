// Package filestore is the local service's durable mapping store: the
// semantics of rmask/llm/store's MemoryStore, made durable by an append-only
// journal of its mutations (store.Mutation) in one directory.
//
// Files (all 0600):
//
//	mappings.journal  "RMASKJ1\n", then records: uint32 BE payload length,
//	                  uint32 BE CRC-32C of the payload, payload (JSON of one
//	                  store.Mutation: ciphertext, blind indices, ids, times)
//	sent.bin          "RMASKS1\n", 12-byte nonce, AES-256-GCM of the JSON
//	                  sent-text memo (store.SentState list), AAD = the magic
//
// A commit that adds or evicts mappings is fsynced before Commit returns
// (commit-before-forward); other mutations are written at once and reach
// the disk with the next fsync. On open the journal is replayed; a torn tail
// (a last record cut short, or garbage followed only by zero bytes) is
// truncated, any other damage refuses to open and leaves the file as it is.
// When the journal outgrows its threshold it is rewritten from the current
// state (temp file, fsync, rename, directory fsync). The memo is not
// authoritative: it is saved periodically and on Close, and an unreadable
// memo file is ignored and later replaced.
//
// The caller must hold the directory's single-instance lock.
package filestore

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"rmask/llm/store"
	"rmask/local/internal/fsutil"
)

const (
	JournalFile = "mappings.journal"
	SentFile    = "sent.bin"

	journalMagic = "RMASKJ1\n"
	sentMagic    = "RMASKS1\n"
	// maxRecord bounds one journal record; a longer length is damage.
	maxRecord = 256 << 20
	maxSent   = 256 << 20
)

var (
	// ErrCorrupt means the journal is damaged other than at its tail; the
	// file is left untouched.
	ErrCorrupt = errors.New("filestore: mapping journal is damaged")
	errClosed  = errors.New("filestore: closed")
	castagnoli = crc32.MakeTable(crc32.Castagnoli)
)

type Options struct {
	Store store.Options
	// SentKey encrypts the saved sent-text memo; nil keeps the memo in
	// memory only.
	SentKey *[32]byte
	// CompactBytes is the journal size that triggers a rewrite (default
	// 32 MiB); after a rewrite the threshold is at least twice the new size.
	CompactBytes int64
	// SentInterval is how often a changed memo is saved (default 30s).
	SentInterval time.Duration
	// Logger receives operational messages without values (nil: discard).
	Logger *slog.Logger
}

type Store struct {
	mem  *store.MemoryStore
	dir  string
	opts Options
	log  *slog.Logger

	// gate is held shared by every write and exclusively by compaction and
	// Close, so a rewrite never interleaves with a mutation.
	gate sync.RWMutex
	mu   sync.Mutex // file, size, compactAt, failed, closed
	file *os.File
	size int64
	// compactAt is the size that triggers the next rewrite.
	compactAt int64
	failed    bool
	closed    bool

	sentDirty atomic.Bool
	stop      chan struct{}
	done      chan struct{}
}

var (
	_ store.Store         = (*Store)(nil)
	_ store.SentStore     = (*Store)(nil)
	_ store.LeaseReleaser = (*Store)(nil)
)

// Open replays dir's journal (creating it if missing) and loads the memo.
func Open(dir string, o Options) (*Store, error) {
	if o.CompactBytes <= 0 {
		o.CompactBytes = 32 << 20
	}
	if o.SentInterval <= 0 {
		o.SentInterval = 30 * time.Second
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s := &Store{mem: store.NewMemory(o.Store), dir: dir, opts: o, log: o.Logger,
		stop: make(chan struct{}), done: make(chan struct{})}
	path := filepath.Join(dir, JournalFile)
	if !fsutil.Exists(path) {
		if err := fsutil.WriteFile(path, []byte(journalMagic), false); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		return nil, err
	}
	size, err := s.replay(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	s.file, s.size, s.compactAt = f, size, o.CompactBytes
	s.mem.SetMutationHook(s.append)
	if size > o.CompactBytes {
		s.gate.Lock()
		s.compact()
		s.gate.Unlock()
	}
	s.loadSent()
	go s.saveLoop()
	return s, nil
}

// replay applies every record and truncates a torn tail. It returns the
// journal's valid size.
//
// A bad record (cut short, impossible length, or checksum mismatch) is a
// torn tail when nothing but zero bytes follows it: a write cut off by a
// crash, possibly into space the file system had already allocated.
// Anything else, including a record that checks out but cannot be applied,
// is damage: Open refuses and the file is left as it is.
func (s *Store) replay(f *os.File) (int64, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	total := info.Size()
	r := bufio.NewReaderSize(f, 1<<20)
	magic := make([]byte, len(journalMagic))
	if _, err := io.ReadFull(r, magic); err != nil || string(magic) != journalMagic {
		return 0, ErrCorrupt
	}
	offset := int64(len(journalMagic))
	head := make([]byte, 8)
	var payload []byte
	for offset < total {
		end := total
		good := false
		if total-offset >= 8 {
			if _, err := io.ReadFull(r, head); err != nil {
				return 0, err
			}
			length := int64(binary.BigEndian.Uint32(head))
			end = offset + 8 + length
			if length > 0 && length <= maxRecord && end <= total {
				if int64(cap(payload)) < length {
					payload = make([]byte, length)
				}
				payload = payload[:length]
				if _, err := io.ReadFull(r, payload); err != nil {
					return 0, err
				}
				good = crc32.Checksum(payload, castagnoli) == binary.BigEndian.Uint32(head[4:])
			}
		}
		if !good {
			zero, err := zeroFrom(f, end, total)
			if err != nil {
				return 0, err
			}
			if !zero {
				return 0, ErrCorrupt
			}
			s.log.Warn("mapping journal: discarding a torn tail", "bytes", total-offset)
			if err := f.Truncate(offset); err != nil {
				return 0, err
			}
			if err := f.Sync(); err != nil {
				return 0, err
			}
			return offset, nil
		}
		var m store.Mutation
		if json.Unmarshal(payload, &m) != nil || s.mem.Apply(m) != nil {
			return 0, ErrCorrupt
		}
		offset = end
	}
	return offset, nil
}

// zeroFrom reports whether f holds only zero bytes in [from, to).
func zeroFrom(f *os.File, from, to int64) (bool, error) {
	if from >= to {
		return true, nil
	}
	rest := io.NewSectionReader(f, from, to-from)
	buf := make([]byte, 64<<10)
	for {
		n, err := rest.Read(buf)
		for _, b := range buf[:n] {
			if b != 0 {
				return false, nil
			}
		}
		if err == io.EOF {
			return true, nil
		}
		if err != nil {
			return false, err
		}
	}
}

func encodeRecord(m store.Mutation) ([]byte, error) {
	payload, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	if len(payload) > maxRecord {
		return nil, store.ErrInvalid
	}
	out := make([]byte, 8, 8+len(payload))
	binary.BigEndian.PutUint32(out, uint32(len(payload)))
	binary.BigEndian.PutUint32(out[4:], crc32.Checksum(payload, castagnoli))
	return append(out, payload...), nil
}

// append is the MemoryStore's mutation hook: it runs with the memory store
// locked, so records are written in the order the changes happened.
func (s *Store) append(m store.Mutation) error {
	record, err := encodeRecord(m)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed || s.closed {
		return errClosed
	}
	n, err := s.file.Write(record)
	s.size += int64(n)
	if err == nil && m.Sync {
		err = s.file.Sync()
	}
	if err != nil {
		s.failed = true
		s.log.Error("mapping journal: write failed; refusing new mappings until restart")
		return err
	}
	return nil
}

// write runs one memory-store write under the shared gate, then compacts
// if the journal has outgrown its threshold.
func write[T any](s *Store, f func() (T, error)) (T, error) {
	s.gate.RLock()
	out, err := f()
	s.gate.RUnlock()
	s.mu.Lock()
	grown := !s.failed && !s.closed && s.size > s.compactAt
	s.mu.Unlock()
	if grown {
		s.gate.Lock()
		s.mu.Lock()
		grown = !s.failed && !s.closed && s.size > s.compactAt
		s.mu.Unlock()
		if grown {
			s.compact()
		}
		s.gate.Unlock()
	}
	return out, err
}

// compact rewrites the journal from the current state. The caller holds the
// gate exclusively. A failure before the rename keeps the old journal and
// backs off; a failure after it stops further writes.
func (s *Store) compact() {
	path := filepath.Join(s.dir, JournalFile)
	tmp := path + ".compact"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0o600)
	if err != nil {
		s.backOff()
		return
	}
	size := int64(len(journalMagic))
	w := bufio.NewWriterSize(f, 1<<20)
	_, err = w.WriteString(journalMagic)
	if err == nil {
		err = s.mem.Dump(func(m store.Mutation) error {
			record, err := encodeRecord(m)
			if err == nil {
				_, err = w.Write(record)
				size += int64(len(record))
			}
			return err
		})
	}
	if err == nil {
		err = w.Flush()
	}
	if err == nil {
		err = f.Sync()
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		f.Close()
		_ = os.Remove(tmp)
		s.backOff()
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.file
	s.file, s.size, s.compactAt = f, size, max(s.opts.CompactBytes, 2*size)
	_ = old.Close()
	if err := fsutil.SyncDir(s.dir); err != nil {
		// The rename may not be durable, so later appends may be lost.
		s.failed = true
		s.log.Error("mapping journal: rewrite could not be made durable; refusing new mappings until restart")
		return
	}
	s.log.Info("mapping journal: rewritten", "bytes", size)
}

func (s *Store) backOff() {
	s.mu.Lock()
	s.compactAt = max(s.compactAt, 2*s.size)
	s.mu.Unlock()
	s.log.Warn("mapping journal: rewrite failed; keeping the current journal")
}

// Close saves the memo and closes the journal. The store must not be used
// afterwards (writes fail with ErrUnavailable).
func (s *Store) Close() error {
	s.gate.Lock()
	defer s.gate.Unlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	close(s.stop)
	<-s.done
	s.saveSent()
	return s.file.Close()
}

func (s *Store) Meta(ctx context.Context, sc store.Scope) (store.ScopeMeta, bool, error) {
	return s.mem.Meta(ctx, sc)
}
func (s *Store) Snapshot(ctx context.Context, sc store.Scope, v uint64, cursor string, limit int) (store.SnapshotPage, error) {
	return s.mem.Snapshot(ctx, sc, v, cursor, limit)
}
func (s *Store) Changes(ctx context.Context, sc store.Scope, since uint64, limit int) (store.ChangeBatch, error) {
	return s.mem.Changes(ctx, sc, since, limit)
}
func (s *Store) Get(ctx context.Context, sc store.Scope, ids []string) (map[string]store.Record, error) {
	return s.mem.Get(ctx, sc, ids)
}
func (s *Store) GetByValueIndex(ctx context.Context, sc store.Scope, indices []string) (map[string]string, error) {
	return s.mem.GetByValueIndex(ctx, sc, indices)
}
func (s *Store) CheckCommit(ctx context.Context, sc store.Scope, key []byte) (store.CommitResult, bool, error) {
	return s.mem.CheckCommit(ctx, sc, key)
}
func (s *Store) GetResponseOwner(ctx context.Context, tenant, index string) (store.Owner, bool, error) {
	return s.mem.GetResponseOwner(ctx, tenant, index)
}
func (s *Store) ReleaseLease(ctx context.Context, sc store.Scope, id string) error {
	return s.mem.ReleaseLease(ctx, sc, id)
}
func (s *Store) Commit(ctx context.Context, sc store.Scope, c store.CommitRequest) (store.CommitResult, error) {
	return write(s, func() (store.CommitResult, error) { return s.mem.Commit(ctx, sc, c) })
}
func (s *Store) RenewLease(ctx context.Context, sc store.Scope, id string, ttl time.Duration) error {
	_, err := write(s, func() (struct{}, error) { return struct{}{}, s.mem.RenewLease(ctx, sc, id, ttl) })
	return err
}
func (s *Store) MarkRestored(ctx context.Context, sc store.Scope, ids []string) error {
	_, err := write(s, func() (struct{}, error) { return struct{}{}, s.mem.MarkRestored(ctx, sc, ids) })
	return err
}
func (s *Store) PutResponseOwner(ctx context.Context, tenant, index string, o store.Owner, ttl time.Duration) error {
	_, err := write(s, func() (struct{}, error) { return struct{}{}, s.mem.PutResponseOwner(ctx, tenant, index, o, ttl) })
	return err
}
func (s *Store) GetSent(ctx context.Context, sc store.Scope, keys []string) (map[string]store.SentEntry, error) {
	return s.mem.GetSent(ctx, sc, keys)
}
func (s *Store) PutSent(ctx context.Context, sc store.Scope, entries map[string][]byte) error {
	err := s.mem.PutSent(ctx, sc, entries)
	if err == nil {
		s.sentDirty.Store(true)
	}
	return err
}

func (s *Store) saveLoop() {
	defer close(s.done)
	tick := time.NewTicker(s.opts.SentInterval)
	defer tick.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-tick.C:
			s.saveSent()
		}
	}
}

func sentAEAD(key *[32]byte) cipher.AEAD {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		panic("filestore: invalid AES key size")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		panic("filestore: invalid GCM block size")
	}
	return gcm
}

// saveSent writes the memo if it changed since the last save.
func (s *Store) saveSent() {
	if s.opts.SentKey == nil || !s.sentDirty.Swap(false) {
		return
	}
	plain, err := json.Marshal(s.mem.ExportSent())
	if err == nil && len(plain) > maxSent {
		err = store.ErrCapacity
	}
	if err == nil {
		gcm := sentAEAD(s.opts.SentKey)
		out := make([]byte, len(sentMagic)+gcm.NonceSize(), len(sentMagic)+gcm.NonceSize()+len(plain)+gcm.Overhead())
		copy(out, sentMagic)
		nonce := out[len(sentMagic):]
		if _, err = rand.Read(nonce); err == nil {
			out = gcm.Seal(out, nonce, plain, []byte(sentMagic))
			err = fsutil.WriteFile(filepath.Join(s.dir, SentFile), out, true)
		}
	}
	clear(plain)
	if err != nil {
		s.sentDirty.Store(true)
		s.log.Warn("sent-text memo: save failed; it will be retried")
	}
}

func (s *Store) loadSent() {
	if s.opts.SentKey == nil {
		return
	}
	path := filepath.Join(s.dir, SentFile)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	gcm := sentAEAD(s.opts.SentKey)
	var states []store.SentState
	head := len(sentMagic) + gcm.NonceSize()
	if err == nil && (len(raw) < head+gcm.Overhead() || len(raw) > maxSent || !bytes.HasPrefix(raw, []byte(sentMagic))) {
		err = ErrCorrupt
	}
	var plain []byte
	if err == nil {
		plain, err = gcm.Open(nil, raw[len(sentMagic):head], raw[head:], []byte(sentMagic))
	}
	if err == nil {
		err = json.Unmarshal(plain, &states)
	}
	clear(plain)
	if err == nil {
		err = s.mem.ImportSent(states)
	}
	if err != nil {
		// Not authoritative: start without it; the next save replaces it.
		s.log.Warn("sent-text memo: unreadable; starting without it")
	}
}
