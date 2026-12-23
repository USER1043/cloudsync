package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// The window passes the owner's choices to `run` through a named pipe that
// only the owner's account can open. The named events that carry the tray's
// requests can't hold data or an answer.

// choice is one request on the pipe; the answer is an answer.
type choice struct {
	Kind string        `json:"kind"`
	Root string        `json:"root"`
	Rel  string        `json:"rel"`
	Keep string        `json:"keep"`
	Seen []fileVersion `json:"seen"`
}

type answer struct {
	Error string `json:"error,omitempty"`
}

const (
	maxChoice   = 1 << 20 // bytes in one request
	pipeTimeout = 5 * time.Second
)

func ownerSID() (*windows.SID, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("finding out which account this is: %w", err)
	}
	return u.User.Sid, nil
}

// decidePipe is p's pipe. Pipe names are shared by all accounts on the
// computer, so it has the account in it.
func decidePipe(p placement, sid *windows.SID) string {
	return `\\.\pipe\` + p.name + "-decide-" + sid.String()
}

// serveDecide answers choices with decide until ctx ends.
func serveDecide(ctx context.Context, p placement, decide decider) error {
	sid, err := ownerSID()
	if err != nil {
		return err
	}
	l, err := winio.ListenPipe(decidePipe(p, sid), &winio.PipeConfig{
		SecurityDescriptor: fmt.Sprintf("O:%[1]sD:P(A;;GA;;;%[1]s)", sid),
	})
	if err != nil {
		return err
	}
	context.AfterFunc(ctx, func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				if ctx.Err() != nil || errors.Is(err, net.ErrClosed) || errors.Is(err, winio.ErrPipeListenerClosed) {
					return
				}
				time.Sleep(100 * time.Millisecond)
				continue
			}
			go answerChoice(conn, decide)
		}
	}()
	return nil
}

func answerChoice(conn net.Conn, decide decider) {
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(pipeTimeout))
	var c choice
	err := json.NewDecoder(io.LimitReader(conn, maxChoice)).Decode(&c)
	if err == nil {
		err = decide(c.Kind, c.Root, c.Rel, c.Keep, c.Seen)
	}
	var a answer
	if err != nil {
		a.Error = describe(err)
	}
	conn.SetWriteDeadline(time.Now().Add(pipeTimeout))
	json.NewEncoder(conn).Encode(a)
}

// decide passes the owner's choice to the running sync.
func (s *startupEntry) decide(kind, root, rel, keep string, seen []fileVersion) error {
	sid, err := ownerSID()
	if err != nil {
		return err
	}
	timeout := pipeTimeout
	conn, err := winio.DialPipe(decidePipe(s.p, sid), &timeout)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return errors.New("CloudSync isn't syncing now; start the sync and choose again")
	}
	if err != nil {
		return fmt.Errorf("reaching the running sync: %w", err)
	}
	defer conn.Close()
	if err := ownedBy(conn, sid); err != nil {
		return err
	}
	conn.SetWriteDeadline(time.Now().Add(pipeTimeout))
	if err := json.NewEncoder(conn).Encode(choice{kind, root, rel, keep, seen}); err != nil {
		return fmt.Errorf("reaching the running sync: %w", err)
	}
	// No deadline: Windows may be asking the owner about a file that is too
	// large for the Recycle Bin.
	var a answer
	if err := json.NewDecoder(conn).Decode(&a); err != nil {
		return fmt.Errorf("the sync stopped before it answered: %w", err)
	}
	if a.Error != "" {
		return errors.New(a.Error)
	}
	return nil
}

// ownedBy checks that the pipe was made by this account, not by another one
// that took its name first.
func ownedBy(conn net.Conn, sid *windows.SID) error {
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return errors.New("can't check who answers for CloudSync")
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("checking who answers for CloudSync: %w", err)
	}
	if owner, _, err := sd.Owner(); err != nil || owner == nil || !owner.Equals(sid) {
		return errors.New("another account on this computer answers for CloudSync, so your choice was not sent")
	}
	return nil
}
