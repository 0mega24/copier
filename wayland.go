package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/xogas/wayland"
	datacontrol "github.com/xogas/wayland/protocols/staging/ext-data-control"
	"golang.org/x/sys/unix"
)

var errNoDataControl = errors.New("this Wayland desktop does not let programs without a window use the clipboard (ext-data-control)")

var errRefused = errors.New("the desktop does not take a copy now; is it locked?")

// waylandDisplay uses ext-data-control: the protocol for clipboard programs without a window.
// Its fields change only while Roundtrip or Dispatch runs.
type waylandDisplay struct {
	conn    *wayland.Display
	manager *datacontrol.ManagerV1
	device  *datacontrol.DeviceV1
	primary bool

	globals map[string]wayland.Global
	offers  map[*wayland.Proxy]*waylandOffer
	current *waylandOffer // The copy on the clipboard, or nil.
	serial  int           // Counts selections. The first one says what is there already.
	ended   bool          // The compositor removed our device or our copy.
}

// waylandOffer is a copy of some program, as the compositor describes it.
type waylandOffer struct {
	proxy *datacontrol.OfferV1
	types []string
}

func (o *waylandOffer) Offer(name string) { o.types = append(o.types, name) }

func openWayland(primary bool) (*waylandDisplay, error) {
	conn, err := wayland.Connect()
	if err != nil {
		return nil, err
	}
	w := &waylandDisplay{
		conn: conn, primary: primary,
		globals: map[string]wayland.Global{}, offers: map[*wayland.Proxy]*waylandOffer{},
	}
	if err = w.bind(); err != nil {
		w.close()
		return nil, err
	}
	return w, nil
}

func (w *waylandDisplay) bind() error {
	registry, err := w.conn.GetRegistry(w)
	if err != nil {
		return err
	}
	if err = w.roundtrip(context.Background()); err != nil {
		return err
	}
	manager, ok := w.globals["ext_data_control_manager_v1"]
	if !ok {
		return errNoDataControl
	}
	seat, err := wayland.BindSeat(registry, w.globals["wl_seat"], waylandSeat{})
	if err != nil {
		return err
	}
	if w.manager, err = datacontrol.BindManagerV1(registry, manager); err != nil {
		return err
	}
	w.device, err = w.manager.GetDataDevice(seat, w)
	return err
}

func (w *waylandDisplay) close() { _ = w.conn.Close() }

func (w *waylandDisplay) roundtrip(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	return w.conn.Roundtrip(ctx)
}

// The compositor calls the methods from here to Cancelled.

type waylandSeat struct{}

func (waylandSeat) Capabilities(uint32) {}
func (waylandSeat) Name(string)         {}

func (w *waylandDisplay) Global(g wayland.Global) {
	if _, ok := w.globals[g.Interface]; !ok {
		w.globals[g.Interface] = g
	}
}
func (w *waylandDisplay) GlobalRemove(uint32) {}

func (w *waylandDisplay) DataOffer(proxy *wayland.Proxy) {
	offer := &waylandOffer{}
	offer.proxy = datacontrol.NewOfferV1(proxy, offer)
	w.offers[proxy] = offer
}

func (w *waylandDisplay) Selection(proxy *wayland.Proxy)        { w.selected(proxy, !w.primary) }
func (w *waylandDisplay) PrimarySelection(proxy *wayland.Proxy) { w.selected(proxy, w.primary) }

// selected does not destroy the old offer. The compositor would use its number again, and the
// library takes that for an error (seen with v0.0.0-20261213170019). Closing the connection frees all.
func (w *waylandDisplay) selected(proxy *wayland.Proxy, ours bool) {
	if ours {
		w.current = w.offers[proxy]
		w.serial++
	}
}

func (w *waylandDisplay) Finished() { w.ended = true }

func (w *waylandDisplay) types(ctx context.Context) ([]string, int, error) {
	if err := w.roundtrip(ctx); err != nil {
		return nil, 0, err
	}
	if w.current == nil {
		return nil, w.serial, nil
	}
	return w.current.types, w.serial, nil
}

// read gets the data through a pipe, straight from the program that copied it.
func (w *waylandDisplay) read(name string, limit int) ([]byte, error) {
	var pipe [2]int
	if err := unix.Pipe2(pipe[:], unix.O_CLOEXEC); err != nil {
		return nil, err
	}
	// Only our side does not block, so that the deadline works. The other program expects a normal pipe.
	err := errors.Join(unix.SetNonblock(pipe[0], true), w.current.proxy.Receive(name, pipe[1]), unix.Close(pipe[1]))
	r := os.NewFile(uintptr(pipe[0]), "clipboard")
	defer r.Close()
	if err = errors.Join(err, r.SetReadDeadline(time.Now().Add(readTimeout))); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if len(data) > limit {
		return nil, errTooLarge
	}
	return data, err
}

// watch uses a new connection for each copy, see selected. No copy gets lost in between: a new
// connection starts with the current one.
func (w *waylandDisplay) watch(ctx context.Context, changed func()) error {
	screen := w
	for {
		changed()
		err := screen.dispatch(ctx, func() bool { return screen.serial > 1 || len(screen.offers) > 100 })
		if err != nil || ctx.Err() != nil {
			return err
		}
		next, err := openWayland(w.primary)
		if err != nil {
			return err
		}
		screen.close()
		screen = next
	}
}

// dispatch handles events until done, or until the desktop or ctx ends.
func (w *waylandDisplay) dispatch(ctx context.Context, done func() bool) error {
	stop := context.AfterFunc(ctx, w.close)
	defer stop()
	for !w.ended && !done() {
		if err := w.conn.Dispatch(); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("the desktop is gone: %w", err)
		}
	}
	return nil
}

// waylandSource is our copy, as the compositor sees it.
type waylandSource struct {
	display *waylandDisplay
	data    func(name string) ([]byte, error)
}

func (s waylandSource) Send(name string, fd int) {
	go func() { // A download can take long. Other programs must be able to paste meanwhile.
		f := os.NewFile(uintptr(fd), "clipboard")
		defer f.Close()
		data, err := s.data(name)
		if err != nil {
			fmt.Fprintln(os.Stderr, "copier: paste failed:", err)
			return
		}
		_, _ = f.Write(data) // The other program may stop to read when it has enough.
	}()
}

func (s waylandSource) Cancelled() { s.display.ended = true }

func (w *waylandDisplay) own(ctx context.Context, names []string, data func(string) ([]byte, error), ready func()) error {
	source, err := w.manager.CreateDataSource(waylandSource{w, data})
	if err != nil {
		return err
	}
	for _, name := range names {
		if err = source.Offer(name); err != nil {
			return err
		}
	}
	// This gets the copy that is there already. The next one is ours.
	if err = w.roundtrip(ctx); err != nil {
		return err
	}
	before := w.serial
	if w.primary {
		err = w.device.SetPrimarySelection(source)
	} else {
		err = w.device.SetSelection(source)
	}
	if err = errors.Join(err, w.roundtrip(ctx)); err != nil {
		return err
	}
	// Some desktops ignore a copy while they are locked, and do not say so.
	if w.serial == before {
		return errRefused
	}
	ready()
	return w.dispatch(ctx, func() bool { return false })
}
