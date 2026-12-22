package engine

import (
	"os"
	"path/filepath"
)

// dateChanges works out when the files a scan found changed got their present
// content. It returns those that certainly did before after or later than until
// apart from the others. A later one can hide an earlier change of the same
// file, but not from the watcher.
func (e *Engine) dateChanges(changes []preparedFileChange, after, until int64) (earlier, during, later []preparedFileChange) {
	for _, ch := range changes {
		ch.at, ch.undated = until, true // a deleted file has no time
		if ch.newHash != "" || ch.unstored != "" {
			p := filepath.Join(e.Root, filepath.FromSlash(ch.path))
			switch at := lastChanged(p); {
			case at >= after && at <= until:
				ch.at, ch.undated = at, false
			case at < after && e.stayedInPlace(p, after):
				ch.at, ch.undated = at, false
				earlier = append(earlier, ch)
				continue
			case e.watched && at > until+settleTime:
				ch.at, ch.undated = at, false
				later = append(later, ch)
				continue
			}
		}
		during = append(during, ch)
	}
	return earlier, during, later
}

// stayedInPlace reports whether no directory above p was moved or replaced
// since after. Moving a directory does not touch the files in it.
func (e *Engine) stayedInPlace(p string, after int64) bool {
	if !renameSetsChangeTime {
		return false
	}
	for dir := filepath.Dir(p); dir != e.Root && len(dir) > len(e.Root); dir = filepath.Dir(dir) {
		if lastChanged(dir) >= after {
			return false
		}
	}
	return true
}

// seenAt is when a file that the watcher reported at the given time changed.
// The report can come late, but not by more than a few seconds.
func (e *Engine) seenAt(rel string, reported int64) int64 {
	if at := e.changedAt(rel); at <= reported && at >= reported-reportDelay {
		return at
	}
	return reported
}

// changedAt is lastChanged for a path relative to the repository.
func (e *Engine) changedAt(rel string) int64 {
	return lastChanged(filepath.Join(e.Root, filepath.FromSlash(rel)))
}

// lastChanged is 0 when p does not exist.
func lastChanged(p string) int64 {
	info, err := os.Lstat(p)
	if err != nil {
		return 0
	}
	return changeTime(info).UnixMilli()
}
