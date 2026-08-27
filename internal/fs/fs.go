package fs

import (
	"bytes"
	"context"
	"log"
	"sync"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"file-system/internal/store"
	"file-system/internal/telegram"
)

func NewRoot(st *store.Store, tg *telegram.Client) fs.InodeEmbedder {
	return &dirNode{store: st, tg: tg, name: ""}
}

type dirNode struct {
	fs.Inode
	store *store.Store
	tg    *telegram.Client
	name  string
}

var (
	_ fs.NodeGetattrer = (*dirNode)(nil)
	_ fs.NodeReaddirer = (*dirNode)(nil)
	_ fs.NodeLookuper  = (*dirNode)(nil)
	_ fs.NodeCreater   = (*dirNode)(nil)
	_ fs.NodeMkdirer   = (*dirNode)(nil)
	_ fs.NodeRmdirer   = (*dirNode)(nil)
	_ fs.NodeUnlinker  = (*dirNode)(nil)
)

func (n *dirNode) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	out.Mode = 0755
	out.SetTimes(nil, nil, nil)
	return 0
}

func (n *dirNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	var entries []fuse.DirEntry

	if n.name == "" {
		for _, d := range n.store.ListDirs() {
			entries = append(entries, fuse.DirEntry{Name: d, Mode: fuse.S_IFDIR})
		}
	}

	for _, f := range n.store.ListDir(n.name) {
		entries = append(entries, fuse.DirEntry{Name: f.Name, Mode: fuse.S_IFREG})
	}

	return fs.NewListDirStream(entries), 0
}

func (n *dirNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if n.name == "" && n.store.DirExists(name) {
		child := &dirNode{store: n.store, tg: n.tg, name: name}
		out.Mode = fuse.S_IFDIR | 0755
		return n.NewInode(ctx, child, fs.StableAttr{Mode: fuse.S_IFDIR}), 0
	}

	if e, ok := n.store.Get(n.name, name); ok {
		child := &fileNode{store: n.store, tg: n.tg, dir: n.name, name: name, entry: e}
		fillAttr(&out.Attr, e)
		return n.NewInode(ctx, child, fs.StableAttr{Mode: fuse.S_IFREG}), 0
	}

	return nil, syscall.ENOENT
}

func (n *dirNode) Create(ctx context.Context, name string, flags uint32, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	existing, _ := n.store.Get(n.name, name)

	child := &fileNode{store: n.store, tg: n.tg, dir: n.name, name: name, entry: existing}
	inode := n.NewInode(ctx, child, fs.StableAttr{Mode: fuse.S_IFREG})

	handle := &fileHandle{node: child, dirty: true}
	if existing != nil {
		fillAttr(&out.Attr, existing)
	} else {
		out.Attr.Mode = 0644
	}
	return inode, handle, 0, 0
}

func (n *dirNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if n.name != "" {
		return nil, syscall.ENOTSUP
	}
	if err := n.store.MakeDir(name); err != nil {
		log.Printf("mkdir %q: %v", name, err)
		return nil, syscall.EIO
	}
	child := &dirNode{store: n.store, tg: n.tg, name: name}
	out.Mode = fuse.S_IFDIR | 0755
	return n.NewInode(ctx, child, fs.StableAttr{Mode: fuse.S_IFDIR}), 0
}

func (n *dirNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	if n.name != "" {
		return syscall.ENOTSUP
	}

	removed, err := n.store.RemoveDir(name)
	if err != nil {
		log.Printf("rmdir %q: %v", name, err)
		return syscall.EIO
	}

	var wg sync.WaitGroup
	for _, e := range removed {
		wg.Add(1)
		go func(msgID int) {
			defer wg.Done()
			if err := n.tg.Delete(context.Background(), msgID); err != nil {
				log.Printf("rmdir %q: failed to delete message %d: %v", name, msgID, err)
			}
		}(e.MessageID)
	}
	wg.Wait()

	return 0
}

func (n *dirNode) Unlink(ctx context.Context, name string) syscall.Errno {
	e, err := n.store.Delete(n.name, name)
	if err != nil {
		return syscall.ENOENT
	}
	if err := n.tg.Delete(ctx, e.MessageID); err != nil {
		log.Printf("unlink %q: failed to delete message %d: %v", name, e.MessageID, err)
	}
	return 0
}

func fillAttr(a *fuse.Attr, e *store.FileEntry) {
	a.Mode = fuse.S_IFREG | 0644
	a.Size = uint64(e.Size)
	a.SetTimes(&e.MTime, &e.MTime, &e.CTime)
}

type fileNode struct {
	fs.Inode
	store *store.Store
	tg    *telegram.Client
	dir   string
	name  string

	mu    sync.Mutex
	entry *store.FileEntry
}

var (
	_ fs.NodeGetattrer = (*fileNode)(nil)
	_ fs.NodeOpener    = (*fileNode)(nil)
)

func (n *fileNode) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	n.mu.Lock()
	e := n.entry
	n.mu.Unlock()

	if e == nil {
		out.Mode = fuse.S_IFREG | 0644
		return 0
	}
	fillAttr(&out.Attr, e)
	return 0
}

func (n *fileNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	n.mu.Lock()
	e := n.entry
	n.mu.Unlock()

	if e == nil {
		return &fileHandle{node: n}, 0, 0
	}

	data, err := n.tg.Download(ctx, e.FileID)
	if err != nil {
		log.Printf("open %q: download failed: %v", n.name, err)
		return nil, 0, syscall.EIO
	}
	return &fileHandle{node: n, buf: data}, 0, 0
}

type fileHandle struct {
	node *fileNode

	mu    sync.Mutex
	buf   []byte
	dirty bool
}

var (
	_ fs.FileReader   = (*fileHandle)(nil)
	_ fs.FileWriter   = (*fileHandle)(nil)
	_ fs.FileFlusher  = (*fileHandle)(nil)
	_ fs.FileReleaser = (*fileHandle)(nil)
)

func (h *fileHandle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if off >= int64(len(h.buf)) {
		return fuse.ReadResultData(nil), 0
	}
	end := off + int64(len(dest))
	if end > int64(len(h.buf)) {
		end = int64(len(h.buf))
	}
	return fuse.ReadResultData(h.buf[off:end]), 0
}

func (h *fileHandle) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	h.mu.Lock()
	defer h.mu.Unlock()

	end := off + int64(len(data))
	if end > int64(len(h.buf)) {
		grown := make([]byte, end)
		copy(grown, h.buf)
		h.buf = grown
	}
	copy(h.buf[off:end], data)
	h.dirty = true
	return uint32(len(data)), 0
}

func (h *fileHandle) Flush(ctx context.Context) syscall.Errno {
	return h.uploadIfDirty(ctx)
}

func (h *fileHandle) Release(ctx context.Context) syscall.Errno {
	return h.uploadIfDirty(ctx)
}

func (h *fileHandle) uploadIfDirty(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()

	if !h.dirty {
		return 0
	}

	n := h.node
	result, err := n.tg.Upload(ctx, n.name, bytes.Clone(h.buf), n.dir)
	if err != nil {
		log.Printf("upload %q: %v", n.name, err)
		return syscall.EIO
	}

	n.mu.Lock()
	oldEntry := n.entry
	now := time.Now()
	ctime := now
	if oldEntry != nil {
		ctime = oldEntry.CTime
	}
	newEntry := &store.FileEntry{
		Name:      n.name,
		Dir:       n.dir,
		MessageID: result.MessageID,
		FileID:    result.FileID,
		Size:      int64(len(h.buf)),
		CTime:     ctime,
		MTime:     now,
	}
	if err := n.store.Put(newEntry); err != nil {
		n.mu.Unlock()
		log.Printf("upload %q: index update failed: %v", n.name, err)
		return syscall.EIO
	}
	n.entry = newEntry
	n.mu.Unlock()

	h.dirty = false

	if oldEntry != nil && oldEntry.MessageID != newEntry.MessageID {
		go func(msgID int) {
			if err := n.tg.Delete(context.Background(), msgID); err != nil {
				log.Printf("upload %q: failed to delete old message %d: %v", n.name, msgID, err)
			}
		}(oldEntry.MessageID)
	}

	return 0
}
