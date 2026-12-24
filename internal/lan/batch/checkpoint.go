package batch

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"strconv"
)

// No received ID or path is used as a staging filename. The checkpoint is
// locked for the receiver lifetime and binds the selected output paths, entire
// offer, and file identities. Never truncate or append to an unverified inode.
type fileID struct{ Device, Index uint64 }

func identity(f *os.File) (fileID, error) { return fileIdentity(f, false) }

type checkpoint struct {
	dir     *os.Root
	name    string
	file    *os.File
	info    os.FileInfo
	nonce   [16]byte
	ids     []fileID
	binding [32]byte
	slot    int
	blocks  int64
}

func (p *checkpoint) part(i int) string {
	return hex.EncodeToString(p.nonce[:]) + "-" + strconv.Itoa(i) + ".part"
}

func openRegular(dir *os.Root, name string, flags int) (*os.File, error) {
	st, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errStage
	}
	f, err := dir.OpenFile(name, flags, 0)
	if err != nil {
		return nil, err
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(st, actual) {
		f.Close()
		return nil, errStage
	}
	return f, nil
}

func (p *checkpoint) openPart(i, flags int) (*os.File, error) {
	f, err := openRegular(p.dir, p.part(i), flags)
	if err != nil {
		return nil, err
	}
	id, err := identity(f)
	if err != nil || id != p.ids[i] {
		f.Close()
		return nil, errStage
	}
	return f, nil
}

func (p *checkpoint) acquire(ctx context.Context, m, plan Manifest, resume bool) (int64, error) {
	p.name = sum([]byte(m.ID)) + ".state"
	p.ids = make([]fileID, len(plan.Entries))
	var err error
	if resume {
		p.file, err = openRegular(p.dir, p.name, os.O_RDWR)
	} else {
		p.file, err = p.dir.OpenFile(p.name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	}
	if err != nil {
		return 0, err
	}
	if err = lock(p.file); err != nil {
		return 0, err
	}
	p.info, err = p.file.Stat()
	if err != nil {
		return 0, err
	}
	stateID, err := identity(p.file)
	if err != nil {
		return 0, err
	}
	prefix := sha256.Sum256([]byte("batch-v1:" + m.Digest() + plan.Digest()))
	if resume {
		return p.restore(plan, stateID, prefix)
	}
	rand.Read(p.nonce[:])
	for i, e := range plan.Entries {
		if e.Directory {
			continue
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		f, err := p.dir.OpenFile(p.part(i), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return 0, err
		}
		p.ids[i], err = identity(f)
		if err == nil {
			err = f.Sync()
		}
		closeErr := f.Close()
		if err != nil {
			return 0, err
		}
		if closeErr != nil {
			return 0, closeErr
		}
	}
	var header bytes.Buffer
	for _, v := range []any{prefix, stateID, p.nonce, p.ids} {
		if err := binary.Write(&header, binary.LittleEndian, v); err != nil {
			return 0, err
		}
	}
	p.binding = sha256.Sum256(header.Bytes())
	header.Write(p.record(0))
	header.Write(p.record(0))
	if _, err := p.file.Write(header.Bytes()); err != nil {
		return 0, err
	}
	return 0, p.file.Sync()
}

// Alternate two checksummed slots. If the process dies during a checkpoint,
// the prior committed offset stays usable; an uncommitted tail is rewritten.
const recordSize = 8 + sha256.Size

func (p *checkpoint) headerSize() int64 { return int64(32 + 16 + 16 + len(p.ids)*16) }
func (p *checkpoint) record(done int64) []byte {
	b := binary.LittleEndian.AppendUint64(nil, uint64(done))
	h := sha256.New()
	h.Write(p.binding[:])
	h.Write(b)
	return h.Sum(b)
}

// Block hashes follow the two slots. A torn append cannot advance the
// committed offset, and the next write reuses that same hash position.
func (p *checkpoint) hashOffset(block int64) int64 {
	return p.headerSize() + 2*recordSize + block*sha256.Size
}

func (p *checkpoint) commit(done int64, digest [sha256.Size]byte) error {
	if _, err := p.file.WriteAt(digest[:], p.hashOffset(p.blocks)); err != nil {
		return err
	}
	// Persist the digest before making its offset recoverable. A crash must
	// not leave a valid newer slot pointing at an unwritten digest.
	if err := p.file.Sync(); err != nil {
		return err
	}
	if _, err := p.file.WriteAt(p.record(done), p.headerSize()+int64(1-p.slot)*recordSize); err != nil {
		return err
	}
	if err := p.file.Sync(); err != nil {
		return err
	}
	p.slot = 1 - p.slot
	p.blocks++
	return nil
}

func (p *checkpoint) restore(plan Manifest, stateID fileID, prefix [32]byte) (int64, error) {
	// Never size a buffer from the file. Only read the fixed header and slots;
	// hash records are streamed separately, and need not be intact to discard.
	var capacity int64
	for _, e := range plan.Entries {
		capacity += (e.Size + BlockSize - 1) / BlockSize
	}
	if p.info.Size() < p.hashOffset(0) || p.info.Size() > p.hashOffset(capacity) {
		return 0, errStage
	}
	b := make([]byte, p.hashOffset(0))
	if _, err := p.file.ReadAt(b, 0); err != nil {
		return 0, err
	}
	header := b[:p.headerSize()]
	p.binding = sha256.Sum256(header)
	var saved [32]byte
	var id fileID
	reader := bytes.NewReader(header)
	for _, v := range []any{&saved, &id, &p.nonce, p.ids} {
		if err := binary.Read(reader, binary.LittleEndian, v); err != nil {
			return 0, err
		}
	}
	if saved != prefix || id != stateID {
		return 0, errStage
	}
	done := int64(-1)
	for i := 0; i < 2; i++ {
		start := p.headerSize() + int64(i)*recordSize
		slot := b[start : start+recordSize]
		n := int64(binary.LittleEndian.Uint64(slot))
		if n > done && bytes.Equal(slot, p.record(n)) {
			done = n
			p.slot = i
		}
	}
	if done < 0 || done > plan.Total() {
		return 0, errStage
	}
	return done, nil
}

func (p *checkpoint) checkParts(ctx context.Context, plan Manifest, remaining int64) error {
	for i, e := range plan.Entries {
		if e.Directory {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		written := min(e.Size, remaining)
		remaining -= written
		if written != e.Size && written%BlockSize != 0 {
			return errStage
		}
		p.blocks += (written + BlockSize - 1) / BlockSize
		f, err := p.openPart(i, os.O_RDONLY)
		if err != nil {
			return err
		}
		info, err := f.Stat()
		f.Close()
		if err != nil {
			return err
		}
		if info.Size() < written || info.Size() > min(written+BlockSize, e.Size) {
			return errStage
		}
	}
	return nil
}

// Verify only committed bytes. One uncommitted tail may be present after a
// crash; the writer will replace it. Discard never needs to scan file data.
func (p *checkpoint) verifyPrefix(ctx context.Context, plan Manifest, remaining int64) error {
	buf := make([]byte, BlockSize)
	var block int64
	for i, e := range plan.Entries {
		if remaining == 0 {
			break
		}
		if e.Size == 0 {
			continue
		}
		f, err := p.openPart(i, os.O_RDONLY)
		if err != nil {
			return err
		}
		written := min(remaining, e.Size)
		for at := int64(0); at < written; at += BlockSize {
			if err = ctx.Err(); err != nil {
				break
			}
			var want [sha256.Size]byte
			if _, err = p.file.ReadAt(want[:], p.hashOffset(block)); err != nil {
				break
			}
			data := buf[:min(int64(BlockSize), written-at)]
			if _, err = f.ReadAt(data, at); err != nil {
				break
			}
			if sha256.Sum256(data) != want {
				err = errIntegrity
				break
			}
			block++
		}
		f.Close()
		if err != nil {
			return err
		}
		remaining -= written
	}
	if block != p.blocks || remaining != 0 {
		return errStage
	}
	return ctx.Err()
}

// Only unlink recognized staging files, never whole trees or published names.
func (p *checkpoint) release(remove bool) error {
	if p.file == nil {
		return nil
	}
	var result error
	if remove && p.info != nil {
		for i, id := range p.ids {
			if id == (fileID{}) {
				continue
			}
			f, err := openRegular(p.dir, p.part(i), os.O_RDONLY)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				result = errors.Join(result, err)
				continue
			}
			current, err := fileIdentity(f, true)
			f.Close()
			if err != nil || current != id {
				result = errors.Join(result, errStage)
				continue
			}
			result = errors.Join(result, p.dir.Remove(p.part(i)))
		}
	}
	result = errors.Join(result, p.file.Close())
	if result == nil && remove && p.info != nil {
		st, err := p.dir.Lstat(p.name)
		if err != nil {
			return err
		}
		if !os.SameFile(st, p.info) {
			return errStage
		}
		return p.dir.Remove(p.name)
	}
	return result
}
