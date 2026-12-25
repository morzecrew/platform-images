//go:build !darwin

package main

import (
	"time"

	"github.com/morzecrew/platform-images/shared/go/envconf"
)

// In the Linux image, and beside xray.exe on Windows, Xray finds its geodata
// itself. The tun inbound's own autoSystemDnsToGateway takes the system
// resolver on Linux, and its dns field on Windows (macos_darwin.go).
func ownGeodata() error                 { return nil }
func systemDNS([]*envconf.Config) error { return nil }

// Never ready: Xray is not restarted on a wake (macos_darwin.go).
func wakes() <-chan time.Duration { return nil }
