package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

// ClipInfo describes a copy without its bytes.
type ClipInfo struct {
	Revision uint64    `json:"revision"`
	Created  time.Time `json:"created"`
	Origin   string    `json:"origin"`
	Note     string    `json:"note,omitempty"`
	Type     string    `json:"type"`
	Size     int64     `json:"size"`
	Files    []string  `json:"files,omitempty"`
}

func describe(c Clip) ClipInfo {
	info := ClipInfo{Revision: c.Revision, Created: c.Created, Origin: c.Origin, Note: c.Note, Type: c.MIME, Size: int64(len(c.Data))}
	offer, err := packetOffer(c.packet())
	if err != nil {
		return info // The copy has its bytes inline.
	}
	if offer.Kind == "files" {
		info.Type, info.Size, info.Files = "files", offer.size(), offer.Roots
		return info
	}
	info.Type = offer.MIME
	for _, e := range offer.Entries {
		if e.Name == offer.MIME {
			info.Size = e.Size
		}
	}
	return info
}

func describeAll(clips []Clip) []ClipInfo {
	infos := make([]ClipInfo, 0, len(clips))
	for _, c := range clips {
		infos = append(infos, describe(c))
	}
	return infos
}

// printHistory lists the newest copy first. Names and notes come from other machines, so
// quoting keeps control characters away from the terminal.
func printHistory(w io.Writer, clips []Clip) error {
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "REV\tTIME\tFROM\tTYPE\tSIZE\tWHAT")
	infos := describeAll(clips)
	for i := len(infos) - 1; i >= 0; i-- {
		info := infos[i]
		what := make([]string, 0, len(info.Files)+1)
		for _, name := range info.Files {
			what = append(what, strconv.Quote(name))
		}
		if info.Note != "" {
			what = append(what, info.Note)
		}
		fmt.Fprintf(table, "%d\t%s\t%s\t%s\t%s\t%s\n", info.Revision, info.Created.Local().Format(time.DateTime),
			printable(info.Origin), printable(info.Type), formatSize(info.Size), printable(strings.Join(what, " ")))
	}
	return table.Flush()
}

func printable(s string) string {
	quoted := strconv.Quote(s)
	if len(quoted) == len(s)+2 {
		return s
	}
	return quoted
}

func formatSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
