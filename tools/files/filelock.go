/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package files

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// The file tools that change a file read it, work out the new content and
// write it back. Two of them on one file at once (two calls in one model
// response, two agents sharing a folder, a sub-agent beside its parent)
// would each start from the same content and the later write would discard
// the earlier one, with both reporting success. Every such tool therefore
// holds the file's lock from before it reads until after it writes, so the
// second starts from what the first wrote: an anchored edit then matches
// against the new content, or fails saying its text is no longer there.
//
// The lock is per process. It does not cover another program writing the
// file (an editor, a CLI agent, a shell command).

// fileLocks hands out one mutex per file key. An entry lives only while a
// call holds or waits for it.
var fileLocks = struct {
	mu sync.Mutex
	m  map[string]*fileLock
}{m: map[string]*fileLock{}}

type fileLock struct {
	mu   sync.Mutex
	refs int
}

// lockFiles locks each of paths as fsys sees it and returns the function
// that unlocks them. Several paths are locked in one order whatever order
// they are given in, so two calls naming the same files cannot deadlock; a
// path given twice, or two paths naming one file, is locked once.
func lockFiles(fsys fileSystem, paths ...string) (unlock func()) {
	keys := make([]string, 0, len(paths))
	for _, p := range paths {
		if k := fileKey(fsys, p); !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	type heldLock struct {
		key  string
		lock *fileLock
	}
	held := make([]heldLock, 0, len(keys))
	for _, k := range keys {
		fileLocks.mu.Lock()
		l := fileLocks.m[k]
		if l == nil {
			l = &fileLock{}
			fileLocks.m[k] = l
		}
		l.refs++
		fileLocks.mu.Unlock()
		l.mu.Lock()
		held = append(held, heldLock{k, l})
	}
	return func() {
		for _, h := range slices.Backward(held) {
			h.lock.mu.Unlock()
			fileLocks.mu.Lock()
			if h.lock.refs--; h.lock.refs == 0 {
				delete(fileLocks.m, h.key)
			}
			fileLocks.mu.Unlock()
		}
	}
}

// fileKey names the file at path for locking: the identity of the folder it
// is in, as fsys resolves it, with the file's name. The folder is what
// identifies it, not the file, because a write replaces the file (a new
// file is renamed over it), and so that two spellings of one path (relative
// and absolute, through a linked folder) get one lock. Where the folder has
// no identity to read (it does not exist yet, or the platform gives none)
// the key is the cleaned path.
//
// The name is lower-cased: on a file system that ignores case two spellings
// are one file, and on one that does not, sharing a lock between two files
// costs only a moment's waiting. Two hard links to one file, and a link
// named as the file itself, get separate locks.
func fileKey(fsys fileSystem, path string) string {
	clean := filepath.Clean(path)
	name := strings.ToLower(filepath.Base(clean))
	if info, err := fsys.Stat(filepath.Dir(clean)); err == nil && info.IsDir() {
		if id := fileID(info); id != "" {
			return id + "/" + name
		}
	}
	return "path:" + strings.ToLower(clean)
}
