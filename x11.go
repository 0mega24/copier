package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xfixes"
	"github.com/jezek/xgb/xproto"
)

var (
	errTooLarge = errors.New("the copy is larger than 32 MiB; copy it as a file")

	// errOtherType is for X11 formats that are not bytes, for example window numbers. They mean
	// nothing on another machine.
	errOtherType = errors.New("not a data format")
)

// x11Part is how much goes in one property. Larger data goes in parts: X11 calls that INCR.
const x11Part = 64 << 10

type x11Display struct {
	conn      *xgb.Conn
	window    xproto.Window // Never visible. X11 needs one to send us data.
	selection xproto.Atom
	inbox     xproto.Atom // The property where other programs put data for us.
	incr      xproto.Atom
	targets   xproto.Atom
	events    chan xgb.Event // Closed when the desktop ends.
	serial    int
	names     map[string]xproto.Atom
}

var (
	x11Opening  sync.Mutex
	xfixesKnown bool
)

// connectX11 opens a connection with xfixes. xfixes.Init writes to maps that all connections read
// without a lock, so only the first connection may call it.
func connectX11() (*xgb.Conn, error) {
	x11Opening.Lock()
	defer x11Opening.Unlock()
	conn, err := xgb.NewConn()
	if err != nil {
		return nil, err
	}
	if !xfixesKnown {
		if err = xfixes.Init(conn); err != nil {
			conn.Close()
			return nil, err
		}
		xfixesKnown = true
		return conn, nil
	}
	reply, err := xproto.QueryExtension(conn, 6, "XFIXES").Reply()
	if err != nil {
		conn.Close()
		return nil, err
	}
	conn.ExtLock.Lock()
	conn.Extensions["XFIXES"] = reply.MajorOpcode
	conn.ExtLock.Unlock()
	return conn, nil
}

func openX11(selection string) (display, error) {
	conn, err := connectX11()
	if err != nil {
		return nil, err
	}
	x := &x11Display{conn: conn, events: make(chan xgb.Event, 64), names: map[string]xproto.Atom{}}
	if err = x.setUp(selection); err != nil {
		conn.Close()
		return nil, err
	}
	go func() {
		defer close(x.events)
		for {
			event, err := conn.WaitForEvent()
			if event == nil && err == nil {
				return
			}
			if event != nil {
				x.events <- event
			}
		}
	}()
	return x, nil
}

func (x *x11Display) setUp(selection string) (err error) {
	if x.window, err = xproto.NewWindowId(x.conn); err != nil {
		return err
	}
	root := xproto.Setup(x.conn).DefaultScreen(x.conn).Root
	err = xproto.CreateWindowChecked(x.conn, 0, x.window, root, 0, 0, 1, 1, 0, xproto.WindowClassInputOnly, 0,
		xproto.CwEventMask, []uint32{xproto.EventMaskPropertyChange}).Check()
	if err != nil {
		return err
	}
	for name, atom := range map[string]*xproto.Atom{
		strings.ToUpper(selection): &x.selection, "COPIER_INBOX": &x.inbox, "INCR": &x.incr, "TARGETS": &x.targets,
	} {
		if *atom, err = x.atom(name); err != nil {
			return err
		}
	}
	if _, err = xfixes.QueryVersion(x.conn, 5, 0).Reply(); err != nil {
		return err
	}
	return xfixes.SelectSelectionInputChecked(x.conn, x.window, x.selection, xfixes.SelectionEventMaskSetSelectionOwner|
		xfixes.SelectionEventMaskSelectionWindowDestroy|xfixes.SelectionEventMaskSelectionClientClose).Check()
}

func (x *x11Display) atom(name string) (xproto.Atom, error) {
	if atom, ok := x.names[name]; ok {
		return atom, nil
	}
	reply, err := xproto.InternAtom(x.conn, false, uint16(len(name)), name).Reply()
	if err != nil {
		return 0, err
	}
	x.names[name] = reply.Atom
	return reply.Atom, nil
}

func (x *x11Display) close() { x.conn.Close() }

// wait returns the next event that fits.
func (x *x11Display) wait(fits func(xgb.Event) bool) error {
	timeout := time.After(readTimeout)
	for {
		select {
		case event, ok := <-x.events:
			if !ok {
				return fmt.Errorf("the desktop is gone")
			}
			if _, ok := event.(xfixes.SelectionNotifyEvent); ok {
				x.serial++
			}
			if fits(event) {
				return nil
			}
		case <-timeout:
			return fmt.Errorf("the program that copied it does not answer")
		}
	}
}

// ask lets the owner of the clipboard put one format in our inbox, and takes it out.
func (x *x11Display) ask(target xproto.Atom, limit int) (*xproto.GetPropertyReply, error) {
	xproto.ConvertSelection(x.conn, x.window, x.selection, target, x.inbox, xproto.TimeCurrentTime)
	var answer xproto.SelectionNotifyEvent
	err := x.wait(func(event xgb.Event) (ok bool) {
		answer, ok = event.(xproto.SelectionNotifyEvent)
		return ok && answer.Target == target
	})
	if err != nil {
		return nil, err
	}
	if answer.Property == xproto.AtomNone {
		return nil, errOtherType
	}
	reply, err := x.takeInbox(limit)
	if err != nil || reply.Type != x.incr {
		return reply, err
	}
	var data []byte
	for {
		err = x.wait(func(event xgb.Event) bool {
			change, ok := event.(xproto.PropertyNotifyEvent)
			return ok && change.Atom == x.inbox && change.State == xproto.PropertyNewValue
		})
		if err != nil {
			return nil, err
		}
		if reply, err = x.takeInbox(limit - len(data)); err != nil {
			return nil, err
		}
		if reply.Type == xproto.AtomNone {
			continue // An old event: that part is taken already.
		}
		if len(reply.Value) == 0 {
			reply.Value = data
			return reply, nil
		}
		data = append(data, reply.Value...)
	}
}

func (x *x11Display) takeInbox(limit int) (*xproto.GetPropertyReply, error) {
	reply, err := xproto.GetProperty(x.conn, true, x.window, x.inbox, xproto.GetPropertyTypeAny, 0, uint32(limit/4+1)).Reply()
	if err == nil && (reply.BytesAfter > 0 || len(reply.Value) > limit) {
		return nil, errTooLarge
	}
	return reply, err
}

func (x *x11Display) types(context.Context) ([]string, int, error) {
	owner, err := xproto.GetSelectionOwner(x.conn, x.selection).Reply()
	if err != nil || owner.Owner == xproto.WindowNone {
		return nil, x.serial, err
	}
	reply, err := x.ask(x.targets, 1<<20)
	if err != nil {
		return nil, 0, err
	}
	var names []string
	for i := 0; i+4 <= len(reply.Value); i += 4 {
		atom := xproto.Atom(xgb.Get32(reply.Value[i:]))
		name, err := xproto.GetAtomName(x.conn, atom).Reply()
		if err != nil {
			return nil, 0, err
		}
		x.names[name.Name] = atom
		names = append(names, name.Name)
	}
	return names, x.serial, nil
}

func (x *x11Display) read(name string, limit int) ([]byte, error) {
	atom, err := x.atom(name)
	if err != nil {
		return nil, err
	}
	reply, err := x.ask(atom, limit)
	if err != nil {
		return nil, err
	}
	if reply.Format != 8 && len(reply.Value) > 0 {
		return nil, errOtherType
	}
	return reply.Value, nil
}

func (x *x11Display) watch(ctx context.Context, changed func()) error {
	changed()
	for {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-x.events:
			if !ok {
				return fmt.Errorf("the desktop is gone")
			}
			if _, ok := event.(xfixes.SelectionNotifyEvent); ok {
				changed()
			}
		}
	}
}

// x11Paste is one program that pastes from us.
type x11Paste struct {
	request xproto.SelectionRequestEvent
	data    []byte
	err     error
}

// x11Inbox is where the program wants its data.
type x11Inbox struct {
	window   xproto.Window
	property xproto.Atom
}

func (x *x11Display) own(ctx context.Context, names []string, data func(string) ([]byte, error), ready func()) error {
	formats := map[xproto.Atom]string{}
	list := make([]byte, 4*len(names))
	for i, name := range names {
		atom, err := x.atom(name)
		if err != nil {
			return err
		}
		formats[atom] = name
		xgb.Put32(list[4*i:], uint32(atom))
	}
	if err := xproto.SetSelectionOwnerChecked(x.conn, x.window, x.selection, xproto.TimeCurrentTime).Check(); err != nil {
		return err
	}
	ready()
	loaded := make(chan x11Paste)
	parts := map[x11Inbox]x11Paste{} // Pastes that get their data in parts.
	for {
		select {
		case <-ctx.Done():
			return nil
		case paste := <-loaded:
			x.answer(paste, parts)
		case event, ok := <-x.events:
			if !ok {
				return nil
			}
			switch event := event.(type) {
			case xproto.SelectionClearEvent:
				return nil // Another program copied something.
			case xproto.SelectionRequestEvent:
				if event.Property == xproto.AtomNone {
					event.Property = event.Target // Old programs leave it out.
				}
				name, known := formats[event.Target]
				switch {
				case event.Target == x.targets:
					xproto.ChangeProperty(x.conn, xproto.PropModeReplace, event.Requestor, event.Property,
						xproto.AtomAtom, 32, uint32(len(names)), list)
					x.notify(event)
				case !known:
					x.answer(x11Paste{request: event, err: errOtherType}, parts)
				default:
					go func() { // A download can take long. Other programs must be able to paste meanwhile.
						b, err := data(name)
						loaded <- x11Paste{event, b, err}
					}()
				}
			case xproto.PropertyNotifyEvent:
				inbox := x11Inbox{event.Window, event.Atom}
				if paste, ok := parts[inbox]; ok && event.State == xproto.PropertyDelete {
					// The program took a part. An empty part tells it that this was the last one.
					n := min(len(paste.data), x11Part)
					x.put(paste.request, paste.data[:n])
					paste.data = paste.data[n:]
					parts[inbox] = paste
					if n == 0 {
						delete(parts, inbox)
					}
				}
			}
		}
	}
}

func (x *x11Display) put(request xproto.SelectionRequestEvent, data []byte) {
	xproto.ChangeProperty(x.conn, xproto.PropModeReplace, request.Requestor, request.Property,
		request.Target, 8, uint32(len(data)), data)
}

func (x *x11Display) answer(paste x11Paste, parts map[x11Inbox]x11Paste) {
	request := paste.request
	switch {
	case paste.err != nil:
		if !errors.Is(paste.err, errOtherType) {
			fmt.Fprintln(os.Stderr, "copier: paste failed:", paste.err)
		}
		request.Property = xproto.AtomNone // This is how X11 says no.
	case len(paste.data) <= x11Part:
		x.put(request, paste.data)
	default:
		xproto.ChangeWindowAttributes(x.conn, request.Requestor, xproto.CwEventMask, []uint32{xproto.EventMaskPropertyChange})
		size := make([]byte, 4)
		xgb.Put32(size, uint32(len(paste.data)))
		xproto.ChangeProperty(x.conn, xproto.PropModeReplace, request.Requestor, request.Property, x.incr, 32, 1, size)
		parts[x11Inbox{request.Requestor, request.Property}] = paste
	}
	x.notify(request)
}

func (x *x11Display) notify(request xproto.SelectionRequestEvent) {
	xproto.SendEvent(x.conn, false, request.Requestor, 0, string(xproto.SelectionNotifyEvent{
		Time: request.Time, Requestor: request.Requestor, Selection: request.Selection,
		Target: request.Target, Property: request.Property,
	}.Bytes()))
}
