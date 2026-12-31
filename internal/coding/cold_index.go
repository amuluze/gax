package coding

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

// maxColdTickets bounds the exact cold receipt records a memory-backed session
// (OfflineDemo or explicit journal.NewMemory ports) keeps in process. Once the
// cold budget is full and hot slots cannot be freed, new PromptIDs are rejected
// with queue_full (fail-closed): an accepted PromptID is NEVER forgotten or
// re-executed because of eviction.
const maxColdTickets = 65536

// File-backed sessions keep cold receipts in cold.index, an instance-private
// file beside history.lease (same directory, 0600). Layout: the coldMagic
// line, then append-only frames [u32 payloadLen][u32 crc32][payload JSON].
// Appending is chosen over atomic rewrite because evictions are frequent and
// one record each, so a crash can only tear the tail, which the next open
// revalidates and truncates. Deleting the file at any time merely loses cold
// hits, never correctness.
const (
	coldFileName    = "cold.index"
	coldMagic       = "gax-cold-index-v1\n"
	coldFilePerm    = 0o600
	coldFrameHeader = 8
	coldMaxPayload  = 1 << 20
)

var errColdCorrupt = errors.New("cold receipt index: corrupt record")

// coldRecord is one exact cold receipt: the PromptID, its content identity
// (inputHash) and the result locator. Receipt.InputID names the user entry in
// history (payload.inputId) and any Pending/Staged record in Meta;
// Receipt.Run names the Run whose RunResult holds the outcome.
type coldRecord struct {
	ID      message.PromptID `json:"id"`
	Hash    []byte           `json:"hash"`
	Receipt session.Receipt  `json:"receipt"`
}

// sessionDirHost is implemented by file stores that can host instance-private
// scratch beside the session's lease. Memory backends do not implement it.
type sessionDirHost interface {
	SessionDir(sid message.SessionID) string
}

// coldToken names a cold record: the record itself in memory mode, the frame
// offset in file mode. It is obtained under the gate and resolved off it.
type coldToken struct {
	rec coldRecord
	off int64
}

type coldFrame struct {
	off   int64
	rec   coldRecord
	bytes []byte
}

// coldIndex is the exact cold receipt index of one session instance. Memory
// backends keep a quota-bounded map. File backends keep only a PromptID→offset
// directory in memory; the records live in the append-only file, landed by a
// flusher goroutine and read by caller goroutines. The coordinator never
// performs index I/O.
//
// Lock order: gate may be taken under mu, never the reverse, and no I/O runs
// under the gate.
type coldIndex struct {
	gate *sync.Mutex
	mem  map[message.PromptID]coldRecord // memory mode; guarded by gate
	dir  map[message.PromptID]int64      // file mode: PromptID → frame offset; guarded by gate

	// tail holds evicted records not yet in the file. A frame leaves the tail
	// only in the gate section that advances size past it, so a directory
	// entry always names either a tail frame or file bytes. Guarded by gate.
	tail      []coldFrame
	tailBytes int64
	size      int64 // file bytes holding committed frames, including the magic line
	writeErr  error // sticky append failure (e.g. no space)

	// mu excludes readers from close; it is the only lock held across I/O.
	mu       sync.Mutex
	closed   bool
	file     *os.File
	path     string
	readOnly bool
	wake     chan struct{}
	stop     chan struct{}
	exited   chan struct{}
}

// openColdIndex attaches the session's cold index. OfflineDemo and memory
// stores never touch the disk (G91). A file store's index is reopened and
// revalidated: a torn or corrupt tail is dropped; an unreadable one degrades
// to the bounded memory index, which only costs cold hits.
func (s *Session) openColdIndex() {
	x := &coldIndex{gate: &s.gate, mem: make(map[message.PromptID]coldRecord),
		wake: make(chan struct{}, 1), stop: make(chan struct{}), exited: make(chan struct{})}
	s.cold = x
	if s.cfg.Offline {
		return
	}
	host, ok := s.cfg.Store.(sessionDirHost)
	if !ok || host.SessionDir(s.id) == "" {
		return
	}
	x.path = filepath.Join(host.SessionDir(s.id), coldFileName)
	if s.opts.ReadOnly {
		x.openReadOnly()
		return
	}
	x.openWritable()
}

// openReadOnly keeps whatever valid prefix a crashed instance left behind and
// never creates, truncates or removes the file.
func (x *coldIndex) openReadOnly() {
	f, err := os.Open(x.path)
	if err != nil {
		return
	}
	validEnd, dir, err := scanCold(f)
	if err != nil {
		f.Close()
		return
	}
	x.file, x.dir, x.size, x.readOnly, x.mem = f, dir, validEnd, true, nil
}

func (x *coldIndex) openWritable() {
	f, err := os.OpenFile(x.path, os.O_RDWR|os.O_CREATE|os.O_APPEND, coldFilePerm)
	if err != nil {
		return
	}
	validEnd, dir, err := scanCold(f)
	if err != nil {
		f.Close()
		return
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return
	}
	switch {
	case validEnd == 0:
		// New, empty or foreign file: start a fresh index.
		dir = make(map[message.PromptID]int64)
		if err := f.Truncate(0); err != nil {
			f.Close()
			return
		}
		if _, err := f.Write([]byte(coldMagic)); err != nil {
			f.Close()
			return
		}
		validEnd = int64(len(coldMagic))
	case st.Size() > validEnd:
		// Torn tail of a crash: drop it so later appends stay contiguous.
		if err := f.Truncate(validEnd); err != nil {
			f.Close()
			return
		}
	}
	x.file, x.dir, x.size, x.mem = f, dir, validEnd, nil
	go x.flushLoop()
}

// known reports whether id is in the cold index and returns a token for it.
// Caller holds the gate. It never does I/O, so Submit and LookupInput can
// decide hot/cold/new without blocking the coordinator.
func (x *coldIndex) known(id message.PromptID) (coldToken, bool) {
	if x.file == nil {
		rec, ok := x.mem[id]
		return coldToken{rec: rec}, ok
	}
	off, ok := x.dir[id]
	return coldToken{off: off}, ok
}

// full reports whether the index takes no more records: the memory quota is
// reached, or a file append failed. Caller holds the gate.
func (x *coldIndex) full() bool {
	if x.file == nil {
		return len(x.mem) >= maxColdTickets
	}
	return x.writeErr != nil
}

// put files rec under id. Caller holds the gate. Memory mode applies the cold
// quota; file mode appends the frame to the unflushed tail, which lookups
// resolve from memory until the flusher lands it in the file.
func (x *coldIndex) put(id message.PromptID, rec coldRecord) {
	if x.file == nil {
		x.mem[id] = rec
		return
	}
	fr := coldFrame{off: x.size + x.tailBytes, rec: rec, bytes: encodeColdFrame(rec)}
	x.tail = append(x.tail, fr)
	x.tailBytes += int64(len(fr.bytes))
	x.dir[id] = fr.off
	select {
	case x.wake <- struct{}{}:
	default:
	}
}

// resolve verifies that in is exactly the content the cold record was accepted
// for and returns its receipt. Different content is ErrConflict, as for a hot
// ticket; an unreadable record is an error, never a miss, because the identity
// is known and must not execute again. Runs on the caller goroutine.
func (x *coldIndex) resolve(ctx context.Context, tok coldToken, in session.Input) (session.Receipt, error) {
	rec, err := x.record(ctx, tok)
	if err != nil {
		return session.Receipt{}, err
	}
	h := inputHash(in)
	if !bytes.Equal(rec.Hash, h[:]) {
		return session.Receipt{}, session.ErrConflict
	}
	return rec.Receipt, nil
}

// receipt returns the record's receipt without content verification
// (LookupInput has no content to check). Runs on the caller goroutine.
func (x *coldIndex) receipt(ctx context.Context, tok coldToken) (session.Receipt, error) {
	rec, err := x.record(ctx, tok)
	return rec.Receipt, err
}

// record returns the record named by tok. The caller released the gate; the
// disk read runs under mu so close never pulls the file from under a reader.
func (x *coldIndex) record(ctx context.Context, tok coldToken) (coldRecord, error) {
	if x.file == nil {
		return tok.rec, nil
	}
	if err := ctx.Err(); err != nil {
		return coldRecord{}, err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.closed {
		return coldRecord{}, session.ErrClosed
	}
	x.gate.Lock()
	for i := range x.tail {
		if x.tail[i].off == tok.off {
			rec := x.tail[i].rec
			x.gate.Unlock()
			return rec, nil
		}
	}
	x.gate.Unlock()
	return readColdRecord(x.file, tok.off)
}

func (x *coldIndex) flushLoop() {
	defer close(x.exited)
	for {
		select {
		case <-x.wake:
			x.flush()
		case <-x.stop:
			return
		}
	}
}

// flush appends the current tail prefix to the file. Only the frames written
// leave the tail: records evicted meanwhile keep their offsets, which assume
// exactly this prefix at that file position. A failed append is sticky: the
// frames stay resolvable in memory and full() stops further eviction.
func (x *coldIndex) flush() {
	x.gate.Lock()
	if len(x.tail) == 0 || x.writeErr != nil {
		x.gate.Unlock()
		return
	}
	n := len(x.tail)
	buf := make([]byte, 0, x.tailBytes)
	for _, fr := range x.tail {
		buf = append(buf, fr.bytes...)
	}
	x.gate.Unlock()
	written, err := x.file.Write(buf)
	x.gate.Lock()
	defer x.gate.Unlock()
	if err != nil {
		x.writeErr = err
		return
	}
	x.size += int64(written)
	x.tail = append(x.tail[:0], x.tail[n:]...)
	x.tailBytes -= int64(len(buf))
}

// close stops the flusher and, for a writable instance, removes its index
// file: nothing is flushed first because the file is discardable. Read-only
// handles only drop their descriptor.
func (x *coldIndex) close() error {
	if x.file == nil {
		return nil
	}
	if !x.readOnly {
		close(x.stop)
		<-x.exited
	}
	x.mu.Lock()
	x.closed = true
	x.mu.Unlock()
	err := x.file.Close()
	if !x.readOnly {
		if rm := os.Remove(x.path); !errors.Is(rm, fs.ErrNotExist) {
			err = errors.Join(err, rm)
		}
	}
	return err
}

func encodeColdFrame(rec coldRecord) []byte {
	payload, _ := json.Marshal(rec) // strings and []byte only: cannot fail
	frame := make([]byte, coldFrameHeader+len(payload))
	binary.LittleEndian.PutUint32(frame[0:4], uint32(len(payload)))
	binary.LittleEndian.PutUint32(frame[4:coldFrameHeader], crc32.ChecksumIEEE(payload))
	copy(frame[coldFrameHeader:], payload)
	return frame
}

// coldPayloadLen returns the payload length a frame header announces, or 0
// when the header cannot be a frame.
func coldPayloadLen(hdr []byte) int64 {
	n := int64(binary.LittleEndian.Uint32(hdr[:4]))
	if n == 0 || n > coldMaxPayload {
		return 0
	}
	return n
}

// decodeColdFrame parses a payload announced by hdr; ok is false for any
// corruption.
func decodeColdFrame(hdr, payload []byte) (rec coldRecord, ok bool) {
	if crc32.ChecksumIEEE(payload) != binary.LittleEndian.Uint32(hdr[4:coldFrameHeader]) {
		return coldRecord{}, false
	}
	if json.Unmarshal(payload, &rec) != nil || rec.ID == "" {
		return coldRecord{}, false
	}
	return rec, true
}

func readColdRecord(f *os.File, off int64) (coldRecord, error) {
	var hdr [coldFrameHeader]byte
	if _, err := f.ReadAt(hdr[:], off); err != nil {
		return coldRecord{}, err
	}
	n := coldPayloadLen(hdr[:])
	if n == 0 {
		return coldRecord{}, errColdCorrupt
	}
	payload := make([]byte, n)
	if _, err := f.ReadAt(payload, off+coldFrameHeader); err != nil {
		return coldRecord{}, err
	}
	rec, ok := decodeColdFrame(hdr[:], payload)
	if !ok {
		return coldRecord{}, errColdCorrupt
	}
	return rec, nil
}

// scanCold validates the index from the start and returns the end of its valid
// prefix and the directory of records in it. Scanning stops at the first torn
// or corrupt frame; what follows is discarded, which only costs cold hits. A
// read error other than a short read is reported.
func scanCold(r io.Reader) (int64, map[message.PromptID]int64, error) {
	br := bufio.NewReader(r)
	magic := make([]byte, len(coldMagic))
	if _, err := io.ReadFull(br, magic); err != nil && shortRead(err) != nil {
		return 0, nil, err
	}
	dir := make(map[message.PromptID]int64)
	off := int64(0)
	if string(magic) != coldMagic {
		return off, dir, nil
	}
	off = int64(len(coldMagic))
	for {
		var hdr [coldFrameHeader]byte
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			return off, dir, shortRead(err)
		}
		n := coldPayloadLen(hdr[:])
		if n == 0 {
			return off, dir, nil
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(br, payload); err != nil {
			return off, dir, shortRead(err)
		}
		rec, ok := decodeColdFrame(hdr[:], payload)
		if !ok {
			return off, dir, nil
		}
		dir[rec.ID] = off
		off += int64(coldFrameHeader) + n
	}
}

// shortRead maps a torn tail (EOF before a complete frame) to nil so callers
// tolerate it, and reports any other read error.
func shortRead(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil
	}
	return err
}
