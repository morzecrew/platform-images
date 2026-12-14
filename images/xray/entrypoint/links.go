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
	"errors"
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
	u, err := metricsURL()
	if err != nil {
		fmt.Fprintln(w, "links:", err)
		return 1
	}
	obs, err := observatory(u)
	if err != nil {
		fmt.Fprintln(w, "links:", err)
		return 1
	}
	if len(obs) == 0 {
		fmt.Fprintln(w, "links: no outbound probed yet: is an observatory in the config, and has a minute passed since Xray started?")
		return 1
	}
	writeLinks(w, obs)
	return 0
}

// metricsURL is /debug/vars at XRAY_METRICS_URL, Xray's metrics listener.
func metricsURL() (*url.URL, error) {
	base := img.Get("XRAY_METRICS_URL")
	if base == "" {
		return nil, errors.New("XRAY_METRICS_URL is unset: set it to Xray's metrics listener, such as http://127.0.0.1:7893")
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("XRAY_METRICS_URL is not an http:// or https:// URL")
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/debug/vars"
	u.RawPath = ""
	return u, nil
}

// observatory reads the "observatory" of /debug/vars at u. Its errors show u
// with a password and query values masked.
func observatory(u *url.URL) (map[string]linkStatus, error) {
	shown := envconf.Shown(u)
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get(u.String())
	if err != nil {
		return nil, fmt.Errorf("cannot read Xray's metrics at %s (%v): is Xray running, with \"metrics\" listening there?", shown, envconf.Cause(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", shown, resp.Status)
	}
	var vars struct {
		Observatory map[string]linkStatus `json:"observatory"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&vars); err != nil {
		return nil, fmt.Errorf("%s is not Xray's metrics: %v", shown, err)
	}
	return vars.Observatory, nil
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
