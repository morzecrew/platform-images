package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"time"
)

// dialCmd is `xray-entrypoint dial`: a plain TCP connect to host:port, closed
// at once, -tries times one after another, for a probe that times the hop to
// an entry machine. It prints the milliseconds of the fastest connect on
// stdout, or exits 1 with the reason on stderr when none succeeds. A name is
// resolved once, before the timing. It dials directly: no proxy setting is
// read.
func dialCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dial", flag.ContinueOnError)
	fs.SetOutput(stderr)
	timeout := fs.Duration("timeout", 3*time.Second, "the most each connect, and the name's lookup, may take")
	tries := fs.Int("tries", 3, "connects, one after another; the fastest is printed")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: xray-entrypoint dial [-timeout 3s] [-tries 3] <host>:<port>")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	usage := func(msg string) int {
		fmt.Fprintln(stderr, "dial:", msg)
		fs.Usage()
		return 2
	}
	if fs.NArg() != 1 {
		return usage("one <host>:<port>, after the flags")
	}
	host, p, err := net.SplitHostPort(fs.Arg(0))
	port, perr := strconv.ParseUint(p, 10, 16)
	if err != nil || host == "" || perr != nil || port == 0 {
		return usage("the target must be <host>:<port>, an IPv6 address in brackets, the port 1 to 65535")
	}
	if *timeout <= 0 || *tries < 1 {
		return usage("-timeout must be above 0 and -tries 1 or more")
	}

	// An address is taken as it is, its IPv6 zone with it, which the
	// resolver's answer would drop.
	var ips []netip.Addr
	if ip, perr := netip.ParseAddr(host); perr == nil {
		ips = []netip.Addr{ip}
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), *timeout)
		ips, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		cancel()
	}
	if err == nil && len(ips) == 0 {
		err = errors.New("no address")
	}
	if err != nil {
		fmt.Fprintf(stderr, "dial: %s: %v\n", host, err)
		return 1
	}
	// Each try takes the addresses in Go's RFC 6724 order, which puts a
	// family with no route last, and times only the connect that succeeds;
	// the address that took it is where the next try starts.
	d := net.Dialer{Timeout: *timeout}
	best := int64(-1)
	var last error
	for range *tries {
		for i, ip := range ips {
			start := time.Now()
			c, err := d.Dial("tcp", netip.AddrPortFrom(ip.Unmap(), uint16(port)).String())
			if err != nil {
				last = err
				continue
			}
			ms := time.Since(start).Milliseconds()
			c.Close()
			if best < 0 || ms < best {
				best = ms
			}
			ips = ips[i:]
			break
		}
	}
	if best < 0 {
		why := last.Error()
		var ne net.Error
		var oe *net.OpError
		switch {
		case errors.As(last, &ne) && ne.Timeout():
			why = fmt.Sprintf("no answer within %s", *timeout)
		case errors.As(last, &oe):
			why = oe.Err.Error()
		}
		fmt.Fprintf(stderr, "dial: %s: %s, %d tries\n", fs.Arg(0), why, *tries)
		return 1
	}
	fmt.Fprintln(stdout, best)
	return 0
}
