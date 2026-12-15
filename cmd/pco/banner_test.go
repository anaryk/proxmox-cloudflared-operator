package main

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// onTerminal makes stdout a terminal, with the environment vars and a UTF-8
// locale unless vars name one.
func (r *runner) onTerminal(vars map[string]string) *runner {
	r.env.stdoutTerminal = func(io.Writer) bool { return true }
	r.env.getenv = func(name string) string {
		if v, ok := vars[name]; ok || name != "LANG" {
			return v
		}
		return "C.UTF-8"
	}
	return r
}

func TestTheBannerIsColouredOnATerminal(t *testing.T) {
	r := newRunner(t, "/nonexistent/pco/pco.sock").onTerminal(nil)

	res := r.run("", "version")

	require.NoError(t, res.err)
	require.Equal(t, ansiTeal+"╭───╮"+ansiReset+"\n"+
		ansiTeal+"│ ● │"+ansiReset+"  "+ansiBold+"pco"+ansiReset+"\n"+
		ansiTeal+"│   │"+ansiReset+"  Cloudflare Tunnel operator for Proxmox VE\n"+
		"pco dev (none, unknown)\n", res.out)
}

func TestNoColourLeavesTheBannerPlain(t *testing.T) {
	r := newRunner(t, "/nonexistent/pco/pco.sock").onTerminal(map[string]string{"NO_COLOR": "1"})

	res := r.run("", "version")

	require.NoError(t, res.err)
	require.Equal(t, "╭───╮\n│ ● │  pco\n│   │  Cloudflare Tunnel operator for Proxmox VE\npco dev (none, unknown)\n", res.out)
	require.NotContains(t, res.out, "\x1b")
}

func TestNoBannerOffATerminal(t *testing.T) {
	for name, r := range map[string]*runner{
		"a pipe":          newRunner(t, "/nonexistent/pco/pco.sock"),
		"a dumb terminal": newRunner(t, "/nonexistent/pco/pco.sock").onTerminal(map[string]string{"TERM": "dumb"}),
		"LANG=C":          newRunner(t, "/nonexistent/pco/pco.sock").onTerminal(map[string]string{"LANG": "C"}),
		"LC_ALL=C":        newRunner(t, "/nonexistent/pco/pco.sock").onTerminal(map[string]string{"LC_ALL": "C", "LANG": "en_US.UTF-8"}),
	} {
		t.Run(name, func(t *testing.T) {
			res := r.run("", "version")

			require.NoError(t, res.err)
			require.Equal(t, "pco dev (none, unknown)\n", res.out)

			res = r.run("", "--help")
			require.NoError(t, res.err)
			require.True(t, strings.HasPrefix(res.out, "Cloudflare Tunnel operator for Proxmox VE. pco publishes"), res.out)
		})
	}
}

func TestTheBannerTopsTheHelpOfPcoAlone(t *testing.T) {
	r := newRunner(t, "/nonexistent/pco/pco.sock").onTerminal(map[string]string{"NO_COLOR": "1"})

	res := r.run("", "--help")
	require.NoError(t, res.err)
	require.True(t, strings.HasPrefix(res.out, "╭───╮\n│ ● │  pco\n"), res.out)

	res = r.run("", "version", "--help")
	require.NoError(t, res.err)
	require.True(t, strings.HasPrefix(res.out, "Print the build version."), res.out)
}

func TestTheJSONOfTheVersionHasNoBanner(t *testing.T) {
	r := newRunner(t, "/nonexistent/pco/pco.sock").onTerminal(nil)

	res := r.run("", "version", "--json")

	require.NoError(t, res.err)
	require.True(t, strings.HasPrefix(res.out, "{"), res.out)
}
