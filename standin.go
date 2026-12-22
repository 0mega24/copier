package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

// standIn has the options of xclip, wl-copy and wl-paste that scripts use. An alias or a link with
// that name lets such a script use the shared clipboard, also on a server without a desktop.
type standIn struct {
	name                   string
	paste, list, noNewline bool
	mime                   string
	selection              string
	words                  []string
}

func standInCommand(name string) *cobra.Command {
	return &cobra.Command{
		Use: name + " [ARGS...]", Short: "Stand-in for " + name + ", with the shared clipboard",
		DisableFlagParsing: true, // Their options are not like ours: xclip has -selection.
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
				return cmd.Help()
			}
			s := standIn{name: name, paste: name == "wl-paste", selection: "clipboard"}
			if err := s.parse(args); err != nil {
				return err
			}
			c, err := new(connection).client()
			if err != nil {
				return err
			}
			if s.paste {
				return s.runPaste(cmd.Context(), c)
			}
			return s.runCopy(cmd.Context(), c)
		},
	}
}

// parse refuses an option that it does not know. To ignore it could change what a script does.
func (s *standIn) parse(args []string) error {
	xclip := s.name == "xclip"
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		var value *string
		switch {
		case arg == "--":
			s.words = append(s.words, args...)
			return nil
		case xclip && (arg == "-o" || arg == "-out"):
			s.paste = true
		case xclip && (arg == "-i" || arg == "-in"):
			s.paste = false
		case xclip && (arg == "-selection" || arg == "-sel"):
			value = &s.selection
		case arg == "-t" || (xclip && arg == "-target") || (!xclip && arg == "--type"):
			value = &s.mime
		case !xclip && (arg == "-p" || arg == "--primary"):
			s.selection = "primary"
		case s.name == "wl-paste" && (arg == "-l" || arg == "--list-types"):
			s.list = true
		case s.name == "wl-paste" && (arg == "-n" || arg == "--no-newline"):
			s.noNewline = true
		case strings.HasPrefix(arg, "-"):
			return fmt.Errorf("%s option %s is not supported", s.name, arg)
		default:
			s.words = append(s.words, arg)
		}
		if value != nil {
			if len(args) == 0 {
				return fmt.Errorf("%s needs a value", arg)
			}
			*value, args = args[0], args[1:]
		}
	}
	return nil
}

func (s *standIn) runPaste(ctx context.Context, c *Client) error {
	clip, err := c.latest(ctx)
	if err != nil {
		return err
	}
	if clip.Revision == 0 {
		return fmt.Errorf("nothing is copied")
	}
	if s.list {
		fmt.Println(strings.Join(clip.Offer.formats(), "\n"))
		return nil
	}
	var data bytes.Buffer
	if err = c.writeFormat(ctx, &data, clip.Offer, s.mime); err != nil {
		return err
	}
	isText := strings.HasPrefix(s.mime+clip.Offer.formats()[0], "text/")
	if s.name == "wl-paste" && isText && !s.noNewline && !bytes.HasSuffix(data.Bytes(), []byte("\n")) {
		data.WriteByte('\n')
	}
	_, err = data.WriteTo(os.Stdout)
	return err
}

func (s *standIn) runCopy(ctx context.Context, c *Client) error {
	input := os.Stdin
	if s.name == "xclip" && len(s.words) == 1 {
		f, err := os.Open(s.words[0])
		if err != nil {
			return err
		}
		defer f.Close()
		input = f
	} else if s.name == "xclip" && len(s.words) > 1 {
		return fmt.Errorf("xclip takes one file")
	}
	var offer Offer
	var err error
	if s.name == "wl-copy" && len(s.words) > 0 {
		offer, err = offerStream(strings.NewReader(strings.Join(s.words, " ")), s.mime)
	} else {
		offer, err = offerStream(input, s.mime)
	}
	if err != nil {
		return err
	}
	if _, err = c.publish(ctx, offer, ""); err != nil {
		return err
	}
	if os.Getenv("WAYLAND_DISPLAY") == "" && os.Getenv("DISPLAY") == "" {
		return nil
	}
	return Desktop{client: c, selection: s.selection}.write(offer, false)
}
