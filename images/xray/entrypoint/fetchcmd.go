package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"sync/atomic"
	"time"

	"github.com/morzecrew/platform-images/shared/go/envconf"
)

// The exit codes of `xray-entrypoint fetch`, beside 2 for a usage error.
const (
	fetchWhole   = 0 // a 2xx whose body came whole
	fetchNothing = 1 // no byte of a body: no answer, an error, or a status other than 2xx
	fetchPartial = 3 // some bytes of the body, then cut short, nothing for -read-timeout, or -timeout
)

// fetchCmd is `xray-entrypoint fetch`: one request through a proxy, timed and
// counted, for a probe in another image that runs this binary from a
// read-only mount of this one. It prints "<bytes> <milliseconds>" on stdout
// whatever the outcome, the body's bytes and the time since the request
// began, and says on stderr what ended it. With -again, a whole body is
// followed by the same GET on the connection kept open, and its milliseconds
// follow as a third figure: a round trip through the proxy with no
// handshake, what a client that keeps its connections waits. It is left off,
// with a word on stderr, when that request fails or needs a new connection.
func fetchCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("fetch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	proxyFlag := fs.String("proxy", "", "the proxy to go through, such as http://127.0.0.1:10809 (required)")
	readTimeout := fs.Duration("read-timeout", 10*time.Second, "nothing either way for this long ends it")
	timeout := fs.Duration("timeout", time.Minute, "the most the whole request may take")
	upload := fs.Int64("upload", 0, "send this many bytes as a POST body; 0, the default, sends a GET")
	again := fs.Bool("again", false, "after a whole body, the same GET again on the connection kept open, its milliseconds a third figure")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: xray-entrypoint fetch -proxy <url> [-read-timeout 10s] [-timeout 1m] [-upload <bytes> | -again] <http or https URL>")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	usage := func(msg string) int {
		fmt.Fprintln(stderr, "fetch:", msg)
		fs.Usage()
		return 2
	}
	if fs.NArg() != 1 {
		return usage("one URL, after the flags")
	}
	target, err := url.Parse(fs.Arg(0))
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return usage("the URL must be http or https")
	}
	// Required: without it the request would leave by this machine's own
	// network, which is what a probe of the tunnel must never measure.
	proxy, err := url.Parse(*proxyFlag)
	if err != nil || proxy.Host == "" || !slices.Contains([]string{"http", "https", "socks5", "socks5h"}, proxy.Scheme) {
		return usage("-proxy must be a proxy URL such as http://127.0.0.1:10809 or socks5://127.0.0.1:10808")
	}
	if *readTimeout <= 0 || *timeout <= 0 || *upload < 0 {
		return usage("the timeouts must be above 0 and -upload 0 or more")
	}
	if *again && *upload > 0 {
		return usage("-again repeats a GET, not an upload")
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	var stalled atomic.Bool
	idle := time.AfterFunc(*readTimeout, func() { stalled.Store(true); cancel() })
	defer idle.Stop()
	method, body := http.MethodGet, io.Reader(nil)
	if *upload > 0 {
		// Each read of the body is a write about to happen: a write that
		// blocks stalls it as a read that waits does.
		method, body = http.MethodPost, idleReader{io.LimitReader(zeros{}, *upload), idle, *readTimeout}
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return usage("the URL is not one Go can request")
	}
	if *upload > 0 {
		req.ContentLength = *upload
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	client := &http.Client{
		// No compression asked for, so the bytes counted are the bytes sent.
		Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableCompression: true},
		// As the healthcheck: a redirect is the answer, not a step towards it.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	start := time.Now()
	var n int64
	why := func(err error) string {
		switch {
		case stalled.Load():
			return fmt.Sprintf("nothing came for %s", *readTimeout)
		case errors.Is(err, context.DeadlineExceeded):
			return fmt.Sprintf("not done within %s", *timeout)
		}
		// A *url.Error repeats the whole URL, which may hold a token.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return err.Error()
	}
	code := func() int {
		resp, err := client.Do(req)
		if err != nil {
			fmt.Fprintf(stderr, "fetch: %s %s through %s: %s\n", method, envconf.Shown(target), envconf.Shown(proxy), why(err))
			return fetchNothing
		}
		defer resp.Body.Close()
		idle.Reset(*readTimeout) // the headers came
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			fmt.Fprintf(stderr, "fetch: %s %s through %s: %s\n", method, envconf.Shown(target), envconf.Shown(proxy), resp.Status)
			return fetchNothing
		}
		n, err = io.Copy(io.Discard, idleReader{resp.Body, idle, *readTimeout})
		switch {
		case err == nil:
			return fetchWhole
		case n == 0:
			fmt.Fprintf(stderr, "fetch: %s: no byte of the body: %s\n", resp.Status, why(err))
			return fetchNothing
		}
		fmt.Fprintf(stderr, "fetch: %s: cut short after %d bytes: %s\n", resp.Status, n, why(err))
		return fetchPartial
	}()
	out := fmt.Sprintf("%d %d", n, time.Since(start).Milliseconds())
	if *again && code == fetchWhole {
		if ms, err := fetchAgain(ctx, client, target, idle, *readTimeout); err != nil {
			fmt.Fprintf(stderr, "fetch: again: %s\n", why(err))
		} else {
			out += fmt.Sprintf(" %d", ms)
		}
	}
	fmt.Fprintln(stdout, out)
	return code
}

// fetchAgain is -again's GET, timed until its body is whole, on the
// connection the first request left open. One that needed a new connection
// is no round trip without a handshake, so it is an error.
func fetchAgain(ctx context.Context, client *http.Client, target *url.URL, idle *time.Timer, readTimeout time.Duration) (int64, error) {
	reused := false
	trace := &httptrace.ClientTrace{GotConn: func(c httptrace.GotConnInfo) { reused = c.Reused }}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, target.String(), nil)
	if err != nil {
		return 0, err
	}
	idle.Reset(readTimeout)
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	idle.Reset(readTimeout) // the headers came
	// A status other than 2xx is no measurement: its body is not waited for.
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return 0, errors.New(resp.Status)
	}
	if _, err := io.Copy(io.Discard, idleReader{resp.Body, idle, readTimeout}); err != nil {
		return 0, err
	}
	ms := time.Since(start).Milliseconds()
	if !reused {
		return 0, errors.New("it took a new connection, the first one closed")
	}
	return ms, nil
}

// zeros is an endless body of zero bytes, held in no buffer of its own.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}
