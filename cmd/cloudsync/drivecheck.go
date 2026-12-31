package main

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"time"

	"github.com/USER1043/cloudsync/internal/gdrive"
	"github.com/USER1043/cloudsync/internal/state"
)

// While it runs, `cloudsync run` asks Drive's change feed every minute
// whether anything changed. The feed is only a signal: if an entry concerns a
// synced folder, the whole Drive folder is compared as at start, with the same
// rules for conflicts and deletes. So nothing depends on having seen every
// entry, and no copy of Drive's tree is kept that could go wrong.

// checkTimeout is how long one request to the feed may take; local uploads
// wait for it.
const checkTimeout = 10 * time.Second

// startFeed notes where the change feed stands now. If that fails, the first
// check does it and compares everything.
func (dm *daemon) startFeed(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	dm.feed, _ = dm.d.StartPageToken(ctx)
}

// checkDrive asks Drive what changed and, if that concerns a root, brings the
// root in sync. synced reports whether it did. Failures are logged and tried
// again at the next check; an error is returned only if the owner has to act.
func (dm *daemon) checkDrive(ctx context.Context) (synced bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	dm.mu.Lock()
	if dm.noChecks {
		dm.mu.Unlock()
		return false, nil
	}
	dm.stopCheck = cancel
	dm.mu.Unlock()
	defer func() {
		dm.mu.Lock()
		dm.stopCheck = nil
		dm.mu.Unlock()
	}()

	if err := dm.readFeed(ctx); err != nil {
		switch {
		case ctx.Err() != nil:
			return false, nil
		case fatal(err):
			return false, err
		case !dm.feedFails: // once, not every minute
			dm.logf("Couldn't check Drive for changes: %s. Trying again every minute.", describe(err))
		}
		dm.feedFails = true
		return false, nil
	}
	if dm.feedFails {
		dm.feedFails = false
		dm.logf("Checking Drive for changes works again.")
	}
	dm.st.checked()

	for i, was := range dm.sessions {
		if !was.behind {
			continue
		}
		s, err := dm.catchUp(ctx, was.root, was)
		if err != nil {
			// It may have changed Drive without recording it.
			was.lookFirst = true
			switch {
			case ctx.Err() != nil:
				return false, nil
			case fatal(err):
				return false, fmt.Errorf("root %q: %w", was.root.Name, err)
			}
			dm.logf("%s: getting changes from Drive failed: %s. Trying again in a minute.", was.root.Name, describe(err))
			dm.trouble(err)
			return false, nil
		}
		dm.mu.Lock()
		dm.sessions[i] = s
		dm.mu.Unlock()
		synced = true
	}
	return synced, nil
}

// readFeed reads the change feed up to now and marks the sessions it concerns
// as behind. They stay so until a catch-up works, so the position can move on.
func (dm *daemon) readFeed(ctx context.Context) error {
	if dm.feed == "" {
		tctx, cancel := context.WithTimeout(ctx, checkTimeout)
		defer cancel()
		token, err := dm.d.StartPageToken(tctx)
		if err != nil {
			return err
		}
		dm.feed = token
		for _, s := range dm.sessions { // what happened before is not known
			s.behind = true
		}
		return nil
	}
	for more := true; more; {
		var list []gdrive.Change
		var next string
		var err error
		tctx, cancel := context.WithTimeout(ctx, checkTimeout)
		list, next, more, err = dm.d.Changes(tctx, dm.feed)
		cancel()
		if err != nil {
			if gdrive.TokenExpired(err) {
				dm.feed = ""
			}
			return err
		}
		if err := dm.markBehind(ctx, list); err != nil {
			return err
		}
		dm.feed = next
	}
	return nil
}

// markBehind marks the sessions that list concerns.
func (dm *daemon) markBehind(ctx context.Context, list []gdrive.Change) error {
	if len(list) == 0 {
		return nil
	}
	db, err := peekState()
	if err != nil {
		return err
	}
	if db == nil {
		return errors.New("the state database is gone")
	}
	defer db.Close()
	for _, s := range dm.sessions {
		if s.behind {
			continue
		}
		base, err := db.Items(ctx, s.root.Name)
		if err != nil {
			return err
		}
		segs := s.root.RemoteSegments()
		s.behind = concerns(list, base, s.rootID, segs[len(segs)-1])
	}
	return nil
}

// concerns reports whether list has a change to the Drive folder rootID,
// called rootName, that base, its last sync, doesn't have. The feed covers the
// whole Drive and also reports CloudSync's own uploads, which base has.
func concerns(list []gdrive.Change, base []state.Item, rootID, rootName string) bool {
	byID := make(map[string]state.Item, len(base))
	dirID := map[string]string{"": rootID}
	folders := map[string]bool{rootID: true}
	for _, it := range base {
		if it.DriveID == "" {
			continue
		}
		byID[it.DriveID] = it
		if it.IsDir {
			dirID[it.Rel] = it.DriveID
			folders[it.DriveID] = true
		}
	}
	return slices.ContainsFunc(list, func(c gdrive.Change) bool {
		if c.ID == rootID {
			return c.Gone || c.Name != rootName
		}
		if it, ok := byID[c.ID]; ok {
			return c.Gone || c.Name != path.Base(it.Rel) || !slices.Contains(c.Parents, dirID[parent(it.Rel)]) ||
				(!it.IsDir && c.MD5 != it.MD5)
		}
		// New here, unless it is somewhere else or nothing CloudSync syncs.
		return !c.Gone && !c.Native && slices.ContainsFunc(c.Parents, func(id string) bool { return folders[id] })
	})
}

// endChecks stops the Drive check in progress and allows no more: the
// computer is shutting down.
func (dm *daemon) endChecks() {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	dm.noChecks = true
	if dm.stopCheck != nil {
		dm.stopCheck()
	}
}

// allSessions is for the shutdown hooks, which run beside the live loop.
func (dm *daemon) allSessions() []*session {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	return slices.Clone(dm.sessions)
}
