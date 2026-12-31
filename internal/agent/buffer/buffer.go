package buffer

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/manprint/pglens/internal/clock"
)

// Options configures the buffer behavior.
type Options struct {
	MaxSize int64         // default 512 MiB
	MaxAge  time.Duration // default 6 hours
	Clock   clock.Clock
}

// Stats exposes buffer metrics.
type Stats struct {
	BytesUsed       int64
	Segments        int64
	SamplesDropped  map[string]int64
	CorruptRecords  int64 // skipped on read: bad CRCs and zero headers (a zero-filled run counts once per header); one per cut on open
	CutBytes        int64 // bytes removed from segment tails on open: torn writes and unplaceable headers
	BufferFull      bool
	LastDropTime    *time.Time
	LastCorruptTime *time.Time
}

// AckFunc acknowledges receipt of an envelope; caller must call it after successful send.
type AckFunc func(ctx context.Context) error

// Buffer is an append-only disk buffer with at-least-once delivery semantics.
type Buffer struct {
	dir         string
	opts        Options
	mu          sync.Mutex
	segments    []*Segment
	nextSegID   uint32
	nextReadSeg int
	nextReadOff uint64
	ackedSegID  uint32 // segment ID of last acked envelope
	ackedOff    uint64 // offset within segment of last acked envelope
	stats       Stats
}

// Open opens or creates a buffer in the given directory.
//
// A directory has exactly one writer. Nothing locks it, and Append cuts the
// active segment back to the size this buffer tracks, which would cut the
// records of a second writer.
func Open(dir string, opts Options) (*Buffer, error) {
	if opts.Clock == nil {
		opts.Clock = clock.System()
	}
	if opts.MaxSize == 0 {
		opts.MaxSize = 512 * 1024 * 1024 // 512 MiB
	}
	if opts.MaxAge == 0 {
		opts.MaxAge = 6 * time.Hour
	}

	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("mkdir buffer dir: %w", err)
	}

	b := &Buffer{
		dir:         dir,
		opts:        opts,
		stats:       Stats{SamplesDropped: make(map[string]int64)},
		segments:    make([]*Segment, 0),
		nextReadSeg: 0,
		nextReadOff: 0,
	}

	// Scan existing segment files and load them.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read dir: %w", err)
	}

	var segFiles []string
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".seg" {
			segFiles = append(segFiles, e.Name())
		}
	}
	sort.Strings(segFiles)

	// Load the acked position before the segments are walked: the walk of the
	// segment that holds the checkpoint starts there.
	haveCheckpoint := true
	if err := b.loadAckedPosition(); err != nil {
		// Without a checkpoint nothing is known to be acked, so start from the
		// beginning. A checkpoint that exists but cannot be read gets the same
		// fallback, which replays the retained buffer. That is safe, since
		// delivery is at least once, but it is reported rather than silent.
		if !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "warning: buffer: unreadable acked checkpoint in %s, replaying the retained buffer: %v\n", dir, err)
		}
		haveCheckpoint = false
		b.ackedSegID = 0
		b.ackedOff = 0
	}

	// closeLoaded releases every descriptor opened so far. Open returns a nil
	// Buffer on error, so nothing else can ever close them: without this an
	// agent that fails to start (one unreadable segment, one unparsable name)
	// leaked one file descriptor per segment already loaded, every retry.
	closeLoaded := func() {
		for _, seg := range b.segments {
			_ = seg.Close()
		}
	}

	// Load each segment and recover the next segment ID.
	for _, fname := range segFiles {
		fpath := filepath.Join(dir, fname)

		// Extract segment ID and update nextSegID.
		var segID uint32
		if _, err := fmt.Sscanf(fname, "%08x.seg", &segID); err != nil {
			closeLoaded()
			return nil, fmt.Errorf("parse segment filename %s: %w", fname, err)
		}

		// Only the segment that holds the checkpoint is walked from it. See
		// openSegment for why the bytes before the checkpoint are not walked.
		var keep uint64
		if segID == b.ackedSegID {
			keep = b.ackedOff
		}
		seg, cut, err := openSegment(fpath, keep)
		if err != nil {
			closeLoaded()
			return nil, fmt.Errorf("open segment %s: %w", fname, err)
		}
		seg.id = segID
		seg.maxSize = segmentSize(opts.MaxSize)
		if segID >= b.nextSegID {
			b.nextSegID = segID + 1
		}
		if cut > 0 {
			// The cut bytes were never readable, so they were never deliverable.
			// Counting them, with the warning, keeps the loss visible in Stats and
			// on stderr, though nothing exports the counters yet. One record is
			// counted per cut: the records behind a header that cannot be placed
			// cannot be counted from the bytes, so the warning names the size as
			// well.
			b.stats.CorruptRecords++
			b.stats.CutBytes += cut
			tornAt := opts.Clock.Now()
			b.stats.LastCorruptTime = &tornAt
			fmt.Fprintf(os.Stderr, "warning: buffer: cut %d unreadable bytes from %s in %s\n", cut, fname, dir)
		}

		b.segments = append(b.segments, seg)

		// Update stats.
		b.stats.Segments++
		b.stats.BytesUsed += seg.FileSize()
	}

	// Recalculate stats (recovered from disk).
	b.recalculateStats()

	// The retention policies below run after the checkpoint is known, so that
	// they count as dropped only the records that were never delivered.
	//
	// The checkpoint can point past every segment on disk: the segment files
	// were removed (an operator clearing the directory, or every segment aging
	// out) while .acked survived. New segments are numbered from the files
	// alone, so they would land below the checkpoint, look acknowledged, and
	// dropAckedSegments would delete them unread on the next start. Nothing on
	// disk is acknowledged in that case, so the checkpoint restarts at the
	// first segment that exists.
	checkpointSegID, checkpointOff := b.ackedSegID, b.ackedOff
	// The checkpoint is a segment ID too. The files alone do not show the IDs
	// the checkpoint has used, so new segments are numbered above it and never
	// take its ID.
	if haveCheckpoint && b.ackedSegID >= b.nextSegID {
		b.nextSegID = b.ackedSegID + 1
	}
	if n := len(b.segments); n == 0 || b.ackedSegID > b.segments[n-1].id {
		b.ackedSegID = 0
		b.ackedOff = 0
		if n > 0 {
			b.ackedSegID = b.segments[0].id
		}
	}

	// The checkpoint can also point past the end of its own segment. A power
	// loss can persist the rename of .acked without the data it refers to, so
	// the segment is shorter than the checkpoint. Appends land at the end of the
	// file, below the checkpoint, and the reader would never offer them. The
	// checkpoint moves to the end of the file, where nothing is unacknowledged.
	for _, seg := range b.segments {
		if seg.id == b.ackedSegID && b.ackedOff > uint64(seg.fileSize) {
			fmt.Fprintf(os.Stderr, "warning: buffer: acked checkpoint in %s is past the end of %08x.seg, restarting it at byte %d\n", dir, seg.id, seg.fileSize)
			b.ackedOff = uint64(seg.fileSize)
		}
	}

	// A corrected checkpoint is written now, before the buffer takes an append:
	// kept only in memory, it would come back after an unclean exit. If the write
	// fails, the stale checkpoint on disk must not stay. Left in place, the next
	// Open would take the segments below it for acknowledged and delete them
	// unread, once new segments exist above it. It is removed instead, so the next
	// Open replays the buffer from its first segment. That repeats delivered
	// records, which at-least-once delivery allows, but deletes nothing. If the
	// removal fails too, Open fails rather than leave the stale checkpoint behind.
	if b.ackedSegID != checkpointSegID || b.ackedOff != checkpointOff {
		if err := b.saveAckedPosition(); err != nil {
			if rmErr := os.Remove(filepath.Join(dir, ".acked")); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				closeLoaded()
				return nil, fmt.Errorf("remove stale acked checkpoint in %s after failed save (%w): %w", dir, err, rmErr)
			}
			fmt.Fprintf(os.Stderr, "warning: buffer: cannot save the corrected acked checkpoint in %s, removed the stale one: %v\n", dir, err)
		}
	}

	b.dropAckedSegments()
	b.enforceMaxAge()
	// A buffer recovered from disk can already exceed the budget — most often
	// because MaxSize was lowered between restarts, but also after a crash
	// that skipped the usual post-Append trim. Enforcing only on the next
	// Append left the volume over budget for as long as the agent had nothing
	// to queue, which is exactly the situation (a dead target) where it will
	// have nothing to queue for a long time.
	b.enforceMaxSize()

	// Start reading from just after the last acked position.
	b.nextReadSeg = 0
	b.nextReadOff = 0
	b.findSegmentAfterAcked()

	return b, nil
}

// Append appends an envelope to the buffer.
func (b *Buffer) Append(env []byte) error {
	// A zero-length record is never written. The reader and the reopen scan both
	// treat a zero-length header as no record, so one written here would vanish.
	if len(env) == 0 {
		return errors.New("buffer: empty record")
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	err := b.write(env)
	if isSyscallErrno(err) && b.reclaimAcked() {
		err = b.write(env)
	}
	if err != nil {
		b.handleWriteError(err)
		return err
	}

	b.stats.BytesUsed += int64(len(env)) + 8 // 4-byte length + 4-byte CRC32C

	// Check if we need to drop old segments.
	b.enforceMaxSize()
	b.enforceMaxAge()

	// Clear buffer_full if write succeeded.
	if b.stats.BufferFull {
		b.stats.BufferFull = false
	}

	return nil
}

// write puts env at the end of the active segment, creating or rolling the
// segment first when needed.
func (b *Buffer) write(env []byte) error {
	// Create a new segment if needed.
	if len(b.segments) == 0 {
		seg, err := b.newSegment()
		if err != nil {
			return err
		}
		b.segments = append(b.segments, seg)
	}

	// Try to append to the last segment; if it would roll, create a new one.
	// A segment also rolls once its first record is a quarter of MaxAge old:
	// age retention works on whole segments, so a segment that stayed open
	// for hours (a quiet agent fills 8 MiB slowly) could otherwise only be
	// dropped together with the record just appended to it.
	lastSeg := b.segments[len(b.segments)-1]
	if lastSeg.WouldRoll(len(env)) || b.segmentAgedOut(lastSeg) {
		if err := lastSeg.Sync(); err != nil {
			return err
		}

		seg, err := b.newSegment()
		if err != nil {
			return err
		}
		b.segments = append(b.segments, seg)
		lastSeg = seg
	}

	// Append to the current segment.
	if err := lastSeg.Append(env); err != nil {
		return err
	}
	lastSeg.touch(b.opts.Clock.Now())
	return nil
}

// Next returns the next unacknowledged envelope and an AckFunc to mark it as sent.
// Each call advances through the buffer; call ackFunc after successfully sending.
func (b *Buffer) Next() ([]byte, AckFunc, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	// Loop to skip corrupt records.
scan:
	for {
		// Start from nextReadSeg/nextReadOff (or after the last ack).
		for si := b.nextReadSeg; si < len(b.segments); si++ {
			seg := b.segments[si]
			env, nextOff, err := seg.ReadAt(b.nextReadOff)
			if err != nil && !errors.Is(err, io.EOF) {
				return nil, nil, err
			}

			// If we got an envelope (nextOff advanced), return it with an ack function.
			if nextOff > b.nextReadOff {
				// We have a record (possibly after skipping corrupt ones).
				if env != nil {
					// Capture the segment and offset for the ack.
					segID := seg.id
					nextOffCopy := nextOff
					ackFunc := func(ctx context.Context) error {
						b.mu.Lock()
						defer b.mu.Unlock()
						// Mark this envelope as acked, and persist the
						// checkpoint now: it used to be written only by
						// Close, so any unclean exit replayed up to six
						// hours of already-delivered envelopes.
						b.ackedSegID = segID
						b.ackedOff = nextOffCopy
						b.dropAckedSegments()
						return b.saveAckedPosition()
					}
					// Advance read position for the next call.
					b.nextReadOff = nextOff
					return env, ackFunc, nil
				}
				// Corrupted record (env == nil but we have an offset); keep
				// advancing. This is the one place corruption is detected, and
				// it is where CorruptRecords has to be counted: the counter
				// used to be bumped by the size/age retention policies
				// instead, so a buffer that was simply doing its job — rolling
				// off old segments under a bounded volume — reported hundreds
				// of "corrupt" records, while a genuinely unreadable record
				// (torn write, bad CRC) reported none.
				b.stats.CorruptRecords++
				corruptAt := b.opts.Clock.Now()
				b.stats.LastCorruptTime = &corruptAt
				b.nextReadOff = nextOff
				// The inner loop is the one that reads the segments; continuing it
				// would probe the next segment at this segment's offset. Re-read this
				// segment after the corrupt record instead.
				b.nextReadSeg = si
				continue scan
			}

			// Segment caught up to its current end. Only advance past it
			// when a later segment already exists — proof this one is
			// closed and will never receive another Append. Advancing past
			// the last (still-active) segment here would permanently orphan
			// every record appended to it after this point: with a single
			// never-rolled segment (below the 8 MiB roll threshold), a
			// producer and consumer racing on the same live Buffer would
			// otherwise catch EOF once and then never see new data again.
			if si < len(b.segments)-1 {
				b.nextReadOff = 0
				b.nextReadSeg = si + 1
				continue
			}
			break
		}

		// No more records (yet) in the currently active segment.
		return nil, nil, io.EOF
	}
}

// Rewind moves the read cursor back to the last acked position, so every
// record that was handed out by Next() but never acked is offered again.
//
// Next() advances the cursor as soon as it returns a record, independently of
// the ack — which is what makes a *skipped* ack silently lossy: the record
// stays on disk and keeps counting against the size budget, but nothing ever
// offers it again for the rest of the process's life, so the documented
// at-least-once delivery degrades to at-most-once until the next restart.
// Callers that stop a drain without acking (the pusher, when the server
// answers 401, or when the push context is cancelled) call this to keep the
// guarantee.
func (b *Buffer) Rewind() {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.nextReadSeg = 0
	b.nextReadOff = 0
	b.findSegmentAfterAcked()
}

// Stats returns current buffer statistics.
func (b *Buffer) Stats() Stats {
	b.mu.Lock()
	defer b.mu.Unlock()

	stats := b.stats
	stats.Segments = int64(len(b.segments))
	// SamplesDropped is a map: copying the struct copies the header, not the
	// buckets, so the caller ended up holding a live reference to state this
	// buffer keeps mutating under its own lock. Pusher.DroppedSamples ranges
	// over it on the push goroutine while Queue -> Append -> enforceMaxSize
	// writes to it on the collection goroutine: a genuine concurrent map
	// read/write, which the Go runtime turns into a hard, unrecoverable
	// "concurrent map read and map write" crash of the whole agent.
	stats.SamplesDropped = make(map[string]int64, len(b.stats.SamplesDropped))
	for k, v := range b.stats.SamplesDropped {
		stats.SamplesDropped[k] = v
	}
	if b.stats.LastDropTime != nil {
		t := *b.stats.LastDropTime
		stats.LastDropTime = &t
	}
	if b.stats.LastCorruptTime != nil {
		t := *b.stats.LastCorruptTime
		stats.LastCorruptTime = &t
	}
	return stats
}

// Close closes all segments and persists acked position.
func (b *Buffer) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()

	// Every segment is closed and the checkpoint is persisted even when one
	// close fails. Returning at the first error skipped saveAckedPosition,
	// so a single bad descriptor at shutdown discarded the ack checkpoint and
	// the agent re-delivered its entire retained buffer on the next start.
	var errs []error
	for _, seg := range b.segments {
		if err := seg.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if err := b.saveAckedPosition(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// --- private helpers ---

func (b *Buffer) newSegment() (*Segment, error) {
	segID := b.nextSegID
	fname := filepath.Join(b.dir, fmt.Sprintf("%08x.seg", segID))
	b.nextSegID++

	// O_APPEND is mandatory, not a convenience: Append and ReadAt share one
	// *os.File, and a plain os.Create (O_RDWR|O_CREATE|O_TRUNC) leaves writes
	// bound to the descriptor's shared file offset. Next() -> ReadAt seeks
	// that offset to just past the record it returned, so the very next
	// Append landed *inside* the file, overwriting records that were already
	// durably written — silent buffer corruption, reachable on every drain
	// that stops early (a 401 rewind, a cancelled push) and then queues again.
	// With O_APPEND every write goes to the end regardless of the offset, and
	// ReadAt below uses pread, which does not touch the offset at all.
	f, err := os.OpenFile(fname, os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("create segment: %w", err)
	}

	now := b.opts.Clock.Now()
	seg := &Segment{
		file:      f,
		path:      fname,
		id:        segID,
		createdAt: now,
		lastWrite: now,
		maxSize:   segmentSize(b.opts.MaxSize),
	}
	b.stats.Segments++
	return seg, nil
}

func (b *Buffer) handleWriteError(err error) {
	if isSyscallErrno(err) {
		b.stats.BufferFull = true
	}
}

func isSyscallErrno(err error) bool {
	// Check if error is a syscall error with ENOSPC
	var se *os.SyscallError
	if errors.As(err, &se) {
		return errors.Is(se.Err, syscall.ENOSPC)
	}
	return errors.Is(err, syscall.ENOSPC)
}

func (b *Buffer) recalculateStats() {
	b.stats.BytesUsed = 0
	for _, seg := range b.segments {
		b.stats.BytesUsed += seg.FileSize()
	}
}

func (b *Buffer) enforceMaxSize() {
	for b.stats.BytesUsed > b.opts.MaxSize && len(b.segments) > 0 {
		b.removeOldestSegment("size_limit")
	}
}

// enforceMaxAge drops segments whose newest record is older than MaxAge. It
// used to compare the segment's creation time, so the active segment — still
// receiving appends — was deleted together with the envelope appended a
// moment earlier, before it had ever been sent.
func (b *Buffer) enforceMaxAge() {
	now := b.opts.Clock.Now()
	for len(b.segments) > 0 && now.Sub(b.segments[0].LastWrite()) > b.opts.MaxAge {
		b.removeOldestSegment("age_limit")
	}
}

// segmentAgedOut reports whether the active segment should roll so that age
// retention can later drop it as a whole.
func (b *Buffer) segmentAgedOut(seg *Segment) bool {
	return seg.RecordCount() > 0 && b.opts.Clock.Now().Sub(seg.CreatedAt()) >= b.opts.MaxAge/4
}

// dropAckedSegments deletes closed segments whose every record has been
// delivered. They used to stay on disk until the size or age policy removed
// them, and were then counted as dropped samples although the server had
// stored every one of them. The active segment is kept: it still receives
// appends.
func (b *Buffer) dropAckedSegments() {
	for len(b.segments) > 1 && b.unackedRecords(b.segments[0]) == 0 {
		b.removeOldestSegment("")
	}
}

// reclaimAcked deletes every delivered segment, the active one included, and
// reports whether it deleted any. It is for a full volume only. There the space
// the delivered records hold is the space the next record needs, and nothing
// else gives it back: the active segment cannot roll without room for a record,
// and once everything is delivered no further ack comes to drop it. A volume
// smaller than one segment would otherwise refuse every record from the first
// ENOSPC until the agent restarts.
func (b *Buffer) reclaimAcked() bool {
	reclaimed := false
	for len(b.segments) > 0 {
		seg := b.segments[0]
		if (seg.FileSize() == 0 && seg.RecordCount() == 0) || b.unackedRecords(seg) > 0 {
			break
		}
		b.removeOldestSegment("")
		reclaimed = true
	}
	return reclaimed
}

// unackedRecords counts the records of seg that were never acknowledged.
func (b *Buffer) unackedRecords(seg *Segment) int64 {
	switch {
	case seg.id < b.ackedSegID:
		return 0
	case seg.id > b.ackedSegID:
		return seg.RecordCount()
	default:
		return seg.recordsFrom(b.ackedOff)
	}
}

// removeOldestSegment deletes the oldest segment. reason names the retention
// policy responsible; only records that were never delivered count as
// dropped. An empty reason is for the segments the checkpoint passes. Open
// settles the checkpoint before any segment is dropped: a checkpoint past the
// files moves back to the first one, and a stale checkpoint that cannot be
// saved is removed, or Open fails. So those segments hold only delivered
// records, with two residuals. A checkpoint from a pre-fix binary can pass
// unacked records, which Open cannot detect, and .acked has no checksum
// (AB-11), so a corrupted checkpoint of the right size is trusted.
func (b *Buffer) removeOldestSegment(reason string) {
	oldestSeg := b.segments[0]
	var dropped int64
	if reason != "" {
		dropped = b.unackedRecords(oldestSeg)
	}
	_ = oldestSeg.Close()
	_ = os.Remove(oldestSeg.path) // best-effort: a leftover file here costs disk, not correctness

	b.segments = b.segments[1:]
	b.stats.Segments--
	b.stats.BytesUsed -= oldestSeg.FileSize()
	if dropped > 0 {
		b.stats.SamplesDropped[reason] += dropped
		now := b.opts.Clock.Now()
		b.stats.LastDropTime = &now
	}

	// Adjust read position if we dropped the segment being read.
	if b.nextReadSeg > 0 {
		b.nextReadSeg--
	} else {
		b.nextReadOff = 0
	}
}

// loadAckedPosition loads the acked position from metadata file.
func (b *Buffer) loadAckedPosition() error {
	metaPath := filepath.Join(b.dir, ".acked")
	data, err := os.ReadFile(metaPath)
	if err != nil {
		return err
	}

	if len(data) < 12 {
		return errors.New("invalid metadata file")
	}

	b.ackedSegID = binary.LittleEndian.Uint32(data[0:4])
	b.ackedOff = binary.LittleEndian.Uint64(data[4:12])
	return nil
}

// saveAckedPosition saves the acked position to metadata file. It writes a
// temporary file and renames it over the checkpoint, so a crash of the process
// mid-write leaves the previous checkpoint rather than a truncated one (which
// Open reads as "nothing acked" and replays the whole buffer).
//
// The file is not fsynced. This runs on every ack, and a flush here would be
// paid per record. A power loss can therefore persist the rename before the
// data and leave a short checkpoint, which Open reports and replays.
func (b *Buffer) saveAckedPosition() error {
	metaPath := filepath.Join(b.dir, ".acked")
	data := make([]byte, 12)
	binary.LittleEndian.PutUint32(data[0:4], b.ackedSegID)
	binary.LittleEndian.PutUint64(data[4:12], b.ackedOff)
	tmp := metaPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, metaPath)
}

// findSegmentAfterAcked sets nextReadSeg and nextReadOff to point just after the acked position.
func (b *Buffer) findSegmentAfterAcked() {
	for i, seg := range b.segments {
		if seg.id < b.ackedSegID {
			// This segment is entirely before the acked position; skip it.
			continue
		}
		if seg.id == b.ackedSegID {
			// Start reading from just after the acked offset.
			b.nextReadSeg = i
			b.nextReadOff = b.ackedOff
			return
		}
		// seg.id > b.ackedSegID; start from the beginning of this segment.
		b.nextReadSeg = i
		b.nextReadOff = 0
		return
	}
}

// computeCRC32C computes the CRC32-Castagnoli checksum.
func computeCRC32C(data []byte) uint32 {
	table := crc32.MakeTable(crc32.Castagnoli)
	return crc32.Checksum(data, table)
}

// Segment represents one append-only segment file.
type Segment struct {
	file        *os.File
	path        string
	id          uint32
	createdAt   time.Time
	lastWrite   time.Time
	maxSize     int64
	recordCount int64
	fileSize    int64
	mu          sync.Mutex
}

// openSegment opens an existing segment file. keep is the checkpoint's offset
// within it, or 0 when the checkpoint is elsewhere. It returns the number of
// bytes it cut from the end of the file, which is non-zero only after a torn
// write or a length header the walk cannot place.
func openSegment(fpath string, keep uint64) (*Segment, int64, error) {
	f, err := os.OpenFile(fpath, os.O_RDWR|os.O_APPEND, 0644)
	if err != nil {
		return nil, 0, err
	}

	stat, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}

	seg := &Segment{
		file:      f,
		path:      fpath,
		createdAt: stat.ModTime(),
		lastWrite: stat.ModTime(),
	}

	// Walk the records by their length headers, as recordsFrom does, starting at
	// the checkpoint. The bytes before it were acknowledged and the reader never
	// reads them again, so a corrupt length header there must not stop the walk
	// and cut the records after it. A checkpoint past the end of the file leaves
	// nothing to walk, and Open moves it back to the end of the file.
	//
	// This holds for the checkpoint's own segment only. A segment that Open deletes
	// as acknowledged is walked from byte 0 first, so a corrupt header there can
	// add a cut and a warning but loses nothing. A checkpoint past every segment is
	// the exception: Open moves it to the first segment, which then stays and holds
	// the unacked records, so a corrupt header there cuts the records behind it,
	// as it would with no checkpoint. The checkpoint itself is trusted as a record
	// boundary, since .acked has no checksum. A corrupt offset there starts the
	// walk mid-record, and the cut then removes the unacked bytes behind it. That
	// residual is accepted until .acked is checksummed.
	//
	// A record that runs past the end of the file is a torn write, and the reader
	// cannot get past it: an append landing after the torn bytes would be read as
	// part of their payload, and the reader would never realign. The file is cut
	// back to the end of the last complete record. A length header past the
	// checkpoint that is corrupt takes the same course, since the reader cannot
	// get past it either, so the records behind it are cut too. A complete record
	// with a bad CRC is kept. Its length is sound, so the reader skips it and the
	// records after it stay reachable.
	//
	// A zero-length header is not a record: the writer never produces one, and a
	// zero-filled tail, which some filesystems leave after a crash, is made of
	// them. The zeros after the last record with a payload are cut with the torn
	// bytes. Left in place they would never be acked, so their segment could not
	// be dropped as acked, and they would be counted as dropped when it was
	// retired. Zeros between records are left for the reader to skip.
	size := stat.Size()
	start := min(keep, uint64(size))
	offset, end := int64(start), int64(start)
	for offset+8 <= size {
		var header [8]byte
		if _, err := f.ReadAt(header[:], offset); err != nil {
			_ = f.Close()
			return nil, 0, err
		}
		length := binary.LittleEndian.Uint32(header[0:4])
		next := offset + 8 + int64(length)
		if next > size {
			break
		}
		offset = next
		if length > 0 {
			end = offset
			seg.recordCount++
		}
	}

	cut := size - end
	if cut > 0 {
		if err := f.Truncate(end); err != nil {
			_ = f.Close()
			return nil, 0, err
		}
	}
	seg.fileSize = end

	return seg, cut, nil
}

// Append appends a record to this segment.
func (s *Segment) Append(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Bytes past fileSize are left by a write that failed part-way. They are not
	// a record, and a record written after them would be read as part of their
	// payload. They are cut off before anything is written.
	info, err := s.file.Stat()
	if err != nil {
		return err
	}
	if info.Size() != s.fileSize {
		if err := s.file.Truncate(s.fileSize); err != nil {
			return err
		}
	}

	// The header and the payload go out in one write, so a failure leaves at
	// most one partial record, and that is cut off by the next append.
	buf := make([]byte, 8+len(data))
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(data)))
	binary.LittleEndian.PutUint32(buf[4:8], computeCRC32C(data))
	copy(buf[8:], data)

	if _, err := s.file.Write(buf); err != nil {
		// Best effort: the next append cuts the same bytes off if this fails.
		_ = s.file.Truncate(s.fileSize)
		return err
	}

	s.recordCount++
	s.fileSize += int64(len(buf))

	return nil
}

// WouldRoll reports if appending this many bytes would cause a segment roll.
func (s *Segment) WouldRoll(size int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	maxSize := s.maxSize
	if maxSize <= 0 {
		maxSize = 8 * 1024 * 1024
	}
	return s.fileSize+int64(size+8) > maxSize
}

func segmentSize(maxSize int64) int64 {
	const defaultSize = 8 * 1024 * 1024
	if maxSize > 0 && maxSize < defaultSize {
		return maxSize
	}
	return defaultSize
}

// Sync flushes the segment to disk.
func (s *Segment) Sync() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.file.Sync()
}

// ReadAt reads a record at the given offset; returns (data, nextOffset, error).
func (s *Segment) ReadAt(offset uint64) ([]byte, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// pread, deliberately: this segment's *os.File is shared with Append, and
	// a Seek-based read would move the descriptor's offset out from under it.
	// See newSegment's own comment on O_APPEND.
	var header [8]byte
	n, err := s.file.ReadAt(header[:], int64(offset))
	if n < len(header) {
		// Fewer than 8 bytes past this offset: either genuine end of file or
		// a torn header. Both mean "nothing (more) to read here yet".
		return nil, offset, io.EOF
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, offset, err
	}

	length := binary.LittleEndian.Uint32(header[0:4])
	crcBuf := header[4:8]

	// No record is empty, so a zero length is never a record. It is what a
	// zero-filled region reads as, and the CRC of empty input is 0, so the check
	// below would accept it and hand the reader an empty envelope to ack.
	if length == 0 {
		return nil, offset + 8, nil
	}

	// A corrupt length field must not turn into a multi-gigabyte allocation.
	// No record can be larger than the segment budget itself, and a record
	// claiming to run past the current end of file is a torn write.
	if size := s.fileSize; size > 0 && int64(length) > size-int64(offset)-8 {
		return nil, offset, io.EOF
	}

	data := make([]byte, length)
	n, err = s.file.ReadAt(data, int64(offset)+8)
	if int64(n) < int64(length) {
		// Truncated tail (a torn write, e.g. ENOSPC partway through this
		// record's data): unlike a corrupt/CRC-mismatched record, the file
		// genuinely does not contain `length` more bytes here, so the next
		// record does NOT start at offset+8+length — that position doesn't
		// exist yet. Treating it as a skippable record (as an earlier
		// version of this code did) advanced the read cursor past the true
		// end of file; every future ReadAt then hit an immediate premature
		// EOF at that unreachable offset, permanently stranding every
		// record already durably appended before the torn one. Matches
		// openSegment's own recovery-scan precedent: a truncated trailing
		// record just means "nothing (more) to read here yet", not "skip
		// forward" — the caller's own offset is still valid and will see
		// this record once the rest of it is actually written.
		return nil, offset, io.EOF
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, offset, err
	}

	expected := binary.LittleEndian.Uint32(crcBuf[:])
	actual := computeCRC32C(data)
	if expected != actual {
		// Corrupt; skip this record
		nextOffset := offset + uint64(8+length)
		return nil, nextOffset, nil
	}

	nextOffset := offset + uint64(8+length)
	return data, nextOffset, nil
}

// FileSize returns the current file size.
func (s *Segment) FileSize() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fileSize
}

// RecordCount returns the number of records in this segment.
func (s *Segment) RecordCount() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recordCount
}

// CreatedAt returns the segment creation time.
func (s *Segment) CreatedAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.createdAt
}

// LastWrite returns when the newest record was appended.
func (s *Segment) LastWrite() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastWrite
}

func (s *Segment) touch(t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastWrite = t
}

// recordsFrom counts the complete records at or after offset.
func (s *Segment) recordsFrom(offset uint64) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for int64(offset)+8 <= s.fileSize {
		var header [8]byte
		if _, err := s.file.ReadAt(header[:], int64(offset)); err != nil {
			break
		}
		next := offset + 8 + uint64(binary.LittleEndian.Uint32(header[0:4]))
		if int64(next) > s.fileSize {
			break
		}
		n++
		offset = next
	}
	return n
}

// Close closes the segment file.
func (s *Segment) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file != nil {
		return s.file.Close()
	}
	return nil
}
