package main

// xray-entrypoint links prints what Xray's observatory reports of each
// outbound it probes, read from Xray's metrics listener (XRAY_METRICS_URL,
// its config's "metrics"), fastest first: up or down, and the probe's time.
// An observatory reports its last probe; a burstObservatory the average of
// the samples it keeps, up while any of them got through, and no probe's
// time or error. The fastest live one is what a leastPing balancer over them
// all picks for a new connection, unless another ties with it.

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/morzecrew/platform-images/shared/go/envconf"
)

// linkStatus is one outbound in /debug/vars' "observatory", as Xray marshals
// app/observatory's OutboundStatus: zero values are left out.
type linkStatus struct {
	Tag       string `json:"outbound_tag"`
	Alive     bool   `json:"alive"`
	Delay     int64  `json:"delay"`
	LastError string `json:"last_error_reason"`
}

func linksCmd(w io.Writer) int {
	base := img.Get("XRAY_METRICS_URL")
	if base == "" {
		fmt.Fprintln(w, "links: XRAY_METRICS_URL is unset: set it to Xray's metrics listener, such as http://127.0.0.1:7893")
		return 1
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		fmt.Fprintln(w, "links: XRAY_METRICS_URL is not an http:// or https:// URL")
		return 1
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/debug/vars"
	u.RawPath = ""
	// Shown masks a password and query values in what is printed.
	shown := envconf.Shown(u)
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get(u.String())
	if err != nil {
		fmt.Fprintf(w, "links: cannot read Xray's metrics at %s (%v): is Xray running, with \"metrics\" listening there?\n", shown, envconf.Cause(err))
		return 1
	}
	defer resp.Body.Close()
	var vars struct {
		Observatory map[string]linkStatus `json:"observatory"`
	}
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(w, "links: %s answered %s\n", shown, resp.Status)
		return 1
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&vars); err != nil {
		fmt.Fprintf(w, "links: %s is not Xray's metrics: %v\n", shown, err)
		return 1
	}
	if len(vars.Observatory) == 0 {
		fmt.Fprintln(w, "links: no outbound probed yet: is an observatory in the config, and has a minute passed since Xray started?")
		return 1
	}
	writeLinks(w, vars.Observatory)
	return 0
}

func writeLinks(w io.Writer, obs map[string]linkStatus) {
	links := make([]linkStatus, 0, len(obs))
	for tag, s := range obs {
		s.Tag = cmp.Or(s.Tag, tag)
		links = append(links, s)
	}
	// Live ones first, fastest first, ties and the rest by name.
	slices.SortFunc(links, func(a, b linkStatus) int {
		if a.Alive != b.Alive {
			if a.Alive {
				return -1
			}
			return 1
		}
		if a.Alive {
			if c := cmp.Compare(a.Delay, b.Delay); c != 0 {
				return c
			}
		}
		return cmp.Compare(a.Tag, b.Tag)
	})
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "LINK\tSTATE\tPROBE\t")
	for i, s := range links {
		state, probe, note := "down", "-", s.LastError
		if s.Alive {
			state, probe, note = "up", fmt.Sprintf("%d ms", s.Delay), ""
			if i == 0 {
				note = "fastest"
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", s.Tag, state, probe, note)
	}
	tw.Flush()
}
