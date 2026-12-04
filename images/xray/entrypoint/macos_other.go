//go:build !darwin

package main

import "github.com/morzecrew/platform-images/shared/go/envconf"

// In the image Xray finds its geodata itself, and on Linux the tun inbound's
// own autoSystemDnsToGateway takes the system resolver (macos_darwin.go).
func ownGeodata() error                 { return nil }
func linkOwnGeodata(string) error       { return nil }
func systemDNS([]*envconf.Config) error { return nil }
