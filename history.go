package main

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

// Description says what a copy is, for people and scripts.
type Description struct {
	Revision uint64    `json:"revision"`
	Created  time.Time `json:"created"`
	Origin   string    `json:"origin"`
	Note     string    `json:"note,omitempty"`
	Type     string    `json:"type"`
	Size     int64     `json:"size"`
	Files    []string  `json:"files,omitempty"`
}

func describe(clips []Clip) []Description {
	list := []Description{}
	for _, c := range clips {
		d := Description{Revision: c.Revision, Created: c.Created, Origin: c.Origin, Note: c.Note}
		if c.Offer.Kind == kindFiles {
			d.Type, d.Size, d.Files = "files", c.Offer.size(), c.Offer.names()
		} else {
			d.Type, d.Size = c.Offer.Entries[0].Name, c.Offer.Entries[0].Size
		}
		list = append(list, d)
	}
	return list
}

func printHistory(w io.Writer, list []Description) error {
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "REV\tTIME\tFROM\tTYPE\tSIZE\tWHAT")
	for _, d := range slices.Backward(list) {
		what := strings.Join(append(d.Files, d.Note), " ")
		fmt.Fprintf(table, "%d\t%s\t%s\t%s\t%s\t%s\n", d.Revision, d.Created.Local().Format(time.DateTime),
			printable(d.Origin), printable(d.Type), formatSize(d.Size), printable(strings.TrimSpace(what)))
	}
	return table.Flush()
}

// printable quotes text from another machine that could control the terminal.
func printable(s string) string {
	if quoted := strconv.Quote(s); strings.Contains(quoted, `\`) {
		return quoted
	}
	return s
}

func formatSize(n int64) string {
	unit := "B"
	size := float64(n)
	for _, next := range []string{"KiB", "MiB", "GiB"} {
		if size < 1024 {
			break
		}
		size, unit = size/1024, next
	}
	if unit == "B" {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", size, unit)
}
