package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/spf13/cobra"
)

func copyCommand(connect *connection) *cobra.Command {
	var file, mime, note, selection string
	var fromClipboard, local, localOnly bool
	cmd := &cobra.Command{
		Use:   "copy [FILE|FOLDER...]",
		Short: "Copy standard input, files, or the desktop's clipboard",
		Example: `  make test 2>&1 | copier copy --note "42 tests passed"
  copier copy report.pdf photos/        copy files and folders
  copier copy --file shot.png           copy the picture itself, not the file`,
		RunE: func(cmd *cobra.Command, paths []string) error {
			ctx := cmd.Context()
			c, err := connect.client()
			if err != nil {
				if !localOnly {
					return err
				}
				c = &Client{}
			}
			desktop := Desktop{client: c, selection: selection}
			var offer Offer
			switch {
			case len(paths) > 0:
				offer, err = offerFiles(paths)
			case fromClipboard:
				offer, err = desktop.read(ctx, true)
			case file != "":
				var f *os.File
				if f, err = os.Open(file); err == nil {
					defer f.Close()
					offer, err = offerStream(f, mime)
				}
			default:
				offer, err = offerStream(os.Stdin, mime)
			}
			if errors.Is(err, errNotShared) {
				return fmt.Errorf("there is nothing to copy")
			}
			if err != nil {
				return err
			}
			if local || localOnly {
				if err = desktop.write(offer, localOnly); err != nil || localOnly {
					return err
				}
			}
			clip, err := c.publish(ctx, offer, note)
			if clip.Revision > 0 {
				fmt.Fprintln(os.Stderr, "copied as revision", clip.Revision)
			}
			return err
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&file, "file", "", "copy the content of `FILE`, not the file")
	flags.StringVar(&mime, "type", "", "MIME `TYPE` of the content (default: found from the bytes)")
	flags.StringVar(&note, "note", "", "one `LINE` that says what this copy is")
	flags.BoolVar(&fromClipboard, "from-clipboard", false, "copy what is on the desktop's clipboard, also when it is marked private")
	flags.BoolVar(&local, "local", false, "put it on this desktop's clipboard too")
	flags.BoolVar(&localOnly, "local-only", false, "put it only on this desktop's clipboard, marked private")
	flags.StringVar(&selection, "selection", "clipboard", "desktop selection: clipboard or primary")
	cmd.MarkFlagsMutuallyExclusive("file", "from-clipboard")
	cmd.MarkFlagsMutuallyExclusive("type", "from-clipboard")
	return cmd
}

func offerStream(r io.Reader, mime string) (Offer, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxClip+1))
	if err != nil {
		return Offer{}, err
	}
	if mime == "" {
		mime = http.DetectContentType(data)
	}
	return offerFormats(map[string][]byte{mime: data})
}

func pasteCommand(connect *connection) *cobra.Command {
	var filesTo, mime, selection, mountDir string
	var revision, after uint64
	var wait, listTypes, local bool
	cmd := &cobra.Command{
		Use:   "paste",
		Short: "Write the newest copy to standard output, a folder, or the desktop",
		Example: `  copier paste --after 7 > shot.png     wait for a copy newer than revision 7
  copier paste --files ./received       download copied files`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			c, err := connect.client()
			if err != nil {
				return err
			}
			clip, err := c.latest(ctx)
			switch {
			case err != nil:
			case cmd.Flags().Changed("after"):
				clip, err = c.next(ctx, Clip{Revision: after})
			case wait:
				clip, err = c.next(ctx, clip)
			case revision > 0:
				clip, err = c.find(ctx, revision)
			}
			if err != nil {
				return err
			}
			if clip.Revision == 0 {
				return fmt.Errorf("board %s is empty", c.Board)
			}
			switch {
			case listTypes:
				for _, name := range clip.Offer.formats() {
					fmt.Println(name)
				}
				return nil
			case filesTo != "":
				if err = c.download(ctx, clip.Offer, filesTo); err != nil {
					return err
				}
				for _, name := range clip.Offer.names() {
					fmt.Println(filepath.Join(filesTo, name))
				}
				return nil
			case local:
				return Desktop{c, selection, mountDir}.write(clip.Offer, false)
			}
			return c.writeFormat(ctx, os.Stdout, clip.Offer, mime)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&filesTo, "files", "", "download copied files to the new folder `DIR`")
	flags.StringVar(&mime, "type", "", "write this MIME `TYPE` (default: the first of --list-types)")
	flags.BoolVar(&listTypes, "list-types", false, "list the formats of the copy")
	flags.Uint64Var(&revision, "revision", 0, "paste the older copy `N` (see copier history)")
	flags.BoolVar(&wait, "wait", false, "wait for the next copy")
	flags.Uint64Var(&after, "after", 0, "wait until there is a copy newer than revision `N`")
	flags.BoolVar(&local, "local", false, "put the copy on this desktop's clipboard")
	flags.StringVar(&selection, "selection", "clipboard", "desktop selection: clipboard or primary")
	flags.StringVar(&mountDir, "file-dir", "", "`DIR` where files from other machines appear")
	cmd.MarkFlagsMutuallyExclusive("revision", "wait", "after")
	cmd.MarkFlagsMutuallyExclusive("files", "type", "list-types", "local")
	return cmd
}

func (c *Client) find(ctx context.Context, revision uint64) (Clip, error) {
	clips, err := c.history(ctx)
	if err != nil {
		return Clip{}, err
	}
	i := slices.IndexFunc(clips, func(clip Clip) bool { return clip.Revision == revision })
	if i < 0 {
		return Clip{}, fmt.Errorf("the relay does not have revision %d any more", revision)
	}
	return clips[i], nil
}

// formats are the types that a program can paste.
func (o Offer) formats() []string {
	if o.Kind == kindFiles {
		return []string{"text/uri-list"}
	}
	return o.names()
}

func (c *Client) writeFormat(ctx context.Context, w io.Writer, o Offer, mime string) error {
	if o.Kind == kindFiles {
		return fmt.Errorf("the copy has files; use copier paste --files DIR")
	}
	entry := 0
	if mime != "" {
		if entry = slices.Index(o.names(), mime); entry < 0 {
			return fmt.Errorf("the copy has no format %q; see copier paste --list-types", mime)
		}
	}
	return c.write(ctx, w, o, entry)
}

func historyCommand(connect *connection) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use: "history", Short: "List the last 100 copies of the board", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := connect.client()
			if err != nil {
				return err
			}
			clips, err := c.history(cmd.Context())
			if err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(os.Stdout).Encode(describe(clips))
			}
			return printHistory(os.Stdout, describe(clips))
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "one JSON list, oldest first")
	return cmd
}

func syncCommand(connect *connection) *cobra.Command {
	var selection, mountDir string
	cmd := &cobra.Command{
		Use: "sync", Short: "Keep this desktop's clipboard and the board the same", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := connect.client()
			if err != nil {
				return err
			}
			screen, err := openDisplay(selection)
			if err != nil {
				return err
			}
			defer screen.close()
			syncer, err := newSyncer(c, Desktop{c, selection, mountDir}, selection)
			if err != nil {
				return err
			}
			ctx, stop := context.WithCancelCause(cmd.Context())
			defer stop(nil)
			changed := make(chan struct{}, 1)
			go func() {
				stop(screen.watch(ctx, func() {
					select {
					case changed <- struct{}{}:
					default: // Sync has not looked at the last change yet. It will see both.
					}
				}))
			}()
			if err = syncer.run(ctx, changed); err != nil {
				return err
			}
			if cmd.Context().Err() == nil {
				return context.Cause(ctx)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&selection, "selection", "clipboard", "desktop selection: clipboard or primary")
	cmd.Flags().StringVar(&mountDir, "file-dir", "", "`DIR` where files from other machines appear")
	return cmd
}

func joinCommand(connect *connection) *cobra.Command {
	return &cobra.Command{
		Use: "join URL", Short: "Save the relay, token and board for this machine", Args: cobra.ExactArgs(1),
		Example: "  copier join https://clip.example.com --token-file token --board agents",
		RunE: func(_ *cobra.Command, args []string) error {
			connect.url = args[0]
			config, err := connect.config()
			if err != nil {
				return err
			}
			c, err := newClient(config)
			if err != nil {
				return err
			}
			fmt.Fprintln(os.Stderr, "saved", configPath())
			return saveJSON(configPath(), c.Config)
		},
	}
}

func tokenCommand() *cobra.Command {
	return &cobra.Command{Use: "token", Short: "Print a new random token", Args: cobra.NoArgs, Run: func(*cobra.Command, []string) {
		fmt.Println(newID() + newID())
	}}
}

func serveCommand(connect *connection) *cobra.Command {
	var listen, data, cert, key string
	var quota int64
	cmd := &cobra.Command{
		Use: "serve", Short: "Run the relay", Args: cobra.NoArgs,
		Long: `Run the relay. The token file has one "TOKEN [BOARD,BOARD...]" on each line.
A token without boards opens all of them.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			tokens := os.Getenv("COPIER_TOKEN")
			if connect.tokenFile != "" {
				b, err := os.ReadFile(connect.tokenFile)
				if err != nil {
					return err
				}
				tokens = string(b)
			}
			host, _, err := net.SplitHostPort(listen)
			if err != nil {
				return err
			}
			if cert == "" && !connect.allowHTTP && !isLoopback(host) {
				return fmt.Errorf("other machines need TLS; use --tls-cert and --tls-key, or --allow-http on a trusted VPN")
			}
			lock, err := lockFile(data + ".lock")
			if err != nil {
				return err
			}
			defer lock.Close()
			relay, err := newRelay(data, tokens, quota)
			if err != nil {
				return err
			}
			go relay.cleanForever()
			return relay.serve(cmd.Context(), listen, cert, key)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&listen, "listen", "127.0.0.1:2587", "`ADDRESS` to listen on")
	flags.StringVar(&data, "data", filepath.Join(stateDir(), "relay.json"), "database `FILE`")
	flags.StringVar(&cert, "tls-cert", "", "TLS certificate `FILE`")
	flags.StringVar(&key, "tls-key", "", "TLS key `FILE`")
	flags.Int64Var(&quota, "cache-quota", 20<<30, "most `BYTES` of copied data on disk")
	cmd.MarkFlagsRequiredTogether("tls-cert", "tls-key")
	return cmd
}

func (s *Relay) serve(ctx context.Context, listen, cert, key string) error {
	server := &http.Server{
		Addr: listen, Handler: s, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: chunkTimeout, WriteTimeout: chunkTimeout, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10,
	}
	context.AfterFunc(ctx, func() { _ = server.Close() })
	fmt.Fprintln(os.Stderr, "copier: relay on", listen)
	var err error
	if cert != "" {
		err = server.ListenAndServeTLS(cert, key)
	} else {
		err = server.ListenAndServe()
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
