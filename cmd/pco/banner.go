package main

import (
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// bannerArt is the mark of pco drawn in a terminal: the portal of a tunnel
// with a node in its mouth, as in web/src/brand/mark.svg.
var bannerArt = [3]string{"╭───╮", "│ ● │", "│   │"}

// The colours of the banner, in the 256 colours every terminal of a node
// has: a teal near that of the mark for the portal, bold for the name.
const (
	ansiTeal  = "\x1b[38;5;30m"
	ansiBold  = "\x1b[1m"
	ansiReset = "\x1b[0m"
)

// banner is the mark, the name and what pco is, in three lines, coloured
// unless colour is false.
func banner(colour bool) string {
	paint := func(code, s string) string {
		if !colour {
			return s
		}
		return code + s + ansiReset
	}
	text := [3]string{"", paint(ansiBold, "pco"), "Cloudflare Tunnel operator for Proxmox VE"}
	var b strings.Builder
	for i, art := range bannerArt {
		line := paint(ansiTeal, art)
		if text[i] != "" {
			line += "  " + text[i]
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// showBanner says whether the banner goes to w, and in colour: only to a
// terminal that is not dumb and reads UTF-8, so that a pipe, a file or a
// script reads the output as it always was and the console of a node with
// LANG=C shows no broken box; NO_COLOR, set to anything, leaves the colour
// out (https://no-color.org).
func (a *app) showBanner(w io.Writer) (show, colour bool) {
	if a.stdoutTerminal == nil || !a.stdoutTerminal(w) || a.getenv("TERM") == "dumb" || !a.utf8Locale() {
		return false, false
	}
	return true, a.getenv("NO_COLOR") == ""
}

// utf8Locale says whether the locale's character set is UTF-8: the first
// of LC_ALL, LC_CTYPE and LANG that is set decides, as for setlocale.
func (a *app) utf8Locale() bool {
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := a.getenv(name); v != "" {
			v = strings.ToLower(v)
			return strings.Contains(v, "utf-8") || strings.Contains(v, "utf8")
		}
	}
	return false
}

// bannerFor is the banner for w, or nothing when showBanner leaves it out.
func (a *app) bannerFor(w io.Writer) string {
	if show, colour := a.showBanner(w); show {
		return banner(colour)
	}
	return ""
}

// withBanner puts the banner above the help of pco itself, the page of
// pco and pco --help; the help of a command stays as it is.
func (a *app) withBanner(root *cobra.Command) {
	help := root.HelpFunc()
	root.SetHelpFunc(func(c *cobra.Command, args []string) {
		if c == root {
			// The help itself is written as cobra writes it, which does not
			// say whether a write failed either.
			_, _ = io.WriteString(c.OutOrStdout(), a.bannerFor(c.OutOrStdout()))
		}
		help(c, args)
	})
}

// isTerminal says whether w is a terminal.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}
