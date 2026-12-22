package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := rootCommand().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "copier:", err)
		os.Exit(1)
	}
}

func rootCommand() *cobra.Command {
	var connect connection
	root := &cobra.Command{
		Use:   "copier",
		Short: "One clipboard for your desktops, servers and agents",
		Long: `One clipboard for your desktops, servers and agents.

One machine runs the relay (copier serve). The others join it once (copier join), then
desktops run copier sync, and shells and agents use copier copy and copier paste.`,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	flags := root.PersistentFlags()
	flags.StringVar(&connect.url, "url", "", "relay `URL` (default: from join, or COPIER_URL)")
	flags.StringVar(&connect.board, "board", "", "board `NAME` (default: from join, or COPIER_BOARD)")
	flags.StringVar(&connect.tokenFile, "token-file", "", "read the token from `FILE` (default: from join, or COPIER_TOKEN)")
	flags.BoolVar(&connect.allowHTTP, "allow-http", false, "plain HTTP to another machine, only on a trusted VPN")
	root.AddCommand(
		copyCommand(&connect), pasteCommand(&connect), historyCommand(&connect), syncCommand(&connect),
		joinCommand(&connect), serveCommand(&connect), tokenCommand(),
		standInCommand("xclip"), standInCommand("wl-copy"), standInCommand("wl-paste"),
		hiddenCommand("agent", func(ctx context.Context, config *Config, ready func()) error {
			c, err := newClient(*config)
			if err != nil {
				return err
			}
			return c.runAgent(ctx, ready)
		}),
		hiddenCommand("mount", func(ctx context.Context, m *Mount, ready func()) error { return m.run(ctx, ready) }),
		hiddenCommand("own", func(ctx context.Context, o *Owner, ready func()) error { return o.run(ctx, ready) }),
	)
	return root
}

// hiddenCommand is a command that only Client.background starts.
func hiddenCommand[T any](name string, run func(ctx context.Context, input *T, ready func()) error) *cobra.Command {
	return &cobra.Command{Use: name, Hidden: true, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		var input T
		return inBackground(&input, func(ready func()) error { return run(cmd.Context(), &input, ready) })
	}}
}

// connection has the flags that every client command understands.
type connection struct {
	url, board, tokenFile string
	allowHTTP             bool
}

func (f *connection) config() (Config, error) {
	config, err := readConfig()
	if err != nil {
		return config, err
	}
	if f.url != "" {
		config.URL = f.url
	}
	if f.board != "" {
		config.Board = f.board
	}
	if f.tokenFile != "" {
		if config.Token, err = readToken(f.tokenFile); err != nil {
			return config, err
		}
	}
	config.AllowHTTP = config.AllowHTTP || f.allowHTTP
	return config, nil
}

func (f *connection) client() (*Client, error) {
	cleanState()
	config, err := f.config()
	if err != nil {
		return nil, err
	}
	return newClient(config)
}
