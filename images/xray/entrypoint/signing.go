package main

// Signed subscriptions. A dotdash server signs each device's Xray config with
// an Ed25519 key its group's servers share (subscription-sign), and a client
// that pins the public key (XRAY_SUBSCRIPTION_PIN) takes only a config signed
// for the token in its own URL, issued no earlier than the last one it took.
// Whoever serves the body, a relay or a CDN, can then neither change it, nor
// swap in another device's, nor bring back an older one.

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/morzecrew/platform-images/shared/go/envconf"
)

// What a signature covers, before the token and issued: a signature over
// anything else never verifies as a subscription's.
const sigContext = "dotdash-subscription-v1"

// The envelope a signing server serves in place of the bare config. Body is
// kept as its bytes, the ones the signature covers.
type envelope struct {
	Version *int            `json:"dotdash_subscription"`
	Issued  int64           `json:"issued"`
	Body    json.RawMessage `json:"body"`
	Sig     string          `json:"sig"`
}

// The keys in XRAY_SUBSCRIPTION_PIN, set by start. None: a config is taken
// unsigned, or out of its envelope unchecked, so servers can sign before
// their clients pin.
var subPins []ed25519.PublicKey

// When the config each subscription runs on was issued, by the path of the
// file naming its URLs: a pinned client takes none issued earlier. Kept
// beside the cache as <file name>.issued, and in memory alone without one.
var subIssued = map[string]int64{}

var tokenRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

// signedBytes is what a signature is made over: the context, the token and
// issued, a line each, then the body exactly as served.
func signedBytes(token string, issued int64, body []byte) []byte {
	return append([]byte(fmt.Sprintf("%s\n%s\n%d\n", sigContext, token, issued)), body...)
}

// signingKey reads the group's signing key, an Ed25519 seed as 64 hex
// characters. Its errors never show what the file holds.
func signingKey(file string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("could not be read (%v)", envconf.Cause(err))
	}
	seed, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("does not hold an Ed25519 seed: 64 hex characters")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// subscriptionPin is the public half of the signing key, the value a client
// pins, in base64.
func subscriptionPin(file string) (string, error) {
	k, err := signingKey(file)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(k.Public().(ed25519.PublicKey)), nil
}

// signCmd: subscription-sign <key file> <token> <issued>, the envelope of the
// config on stdin, for the server's subscription task. The key is read from
// the file, so it never reaches a command line.
func signCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	const usage = "usage: xray-entrypoint subscription-sign <absolute path of the signing key> <token> <issued, unix seconds> <config.json"
	switch {
	case len(args) != 3:
		fmt.Fprintln(stderr, usage)
		return 2
	case !filepath.IsAbs(args[0]):
		fmt.Fprintln(stderr, usage+"\nThe first argument is not an absolute path, and is not shown in case it is the key itself.")
		return 2
	case !tokenRE.MatchString(args[1]):
		fmt.Fprintln(stderr, usage+"\nThe token is not 32 lowercase hex characters.")
		return 2
	}
	issued, err := strconv.ParseInt(args[2], 10, 64)
	if err != nil || issued < 0 {
		fmt.Fprintln(stderr, usage+"\nissued is not a number of seconds since 1970.")
		return 2
	}
	key, err := signingKey(args[0])
	if err != nil {
		fmt.Fprintf(stderr, "FATAL: %s %v\n", args[0], err)
		return envconf.ExConfig
	}
	body, err := io.ReadAll(io.LimitReader(stdin, subMax+1))
	body = bytes.TrimSpace(body)
	if err != nil || len(body) > subMax || !json.Valid(body) {
		fmt.Fprintf(stderr, "FATAL: the config on stdin is not JSON of at most %d bytes\n", subMax)
		return envconf.ExConfig
	}
	sig := ed25519.Sign(key, signedBytes(args[1], issued, body))
	fmt.Fprintf(stdout, "{\"dotdash_subscription\": 1, \"issued\": %d, \"body\": %s, \"sig\": \"%s\"}\n",
		issued, body, base64.StdEncoding.EncodeToString(sig))
	return 0
}

// parsePins reads XRAY_SUBSCRIPTION_PIN: base64 Ed25519 public keys,
// separated by spaces, commas or newlines. A key is named by its place.
func parsePins(s string) ([]ed25519.PublicKey, error) {
	var out []ed25519.PublicKey
	for i, f := range strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == ',' }) {
		b, err := base64.StdEncoding.DecodeString(f)
		if err != nil || len(b) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("XRAY_SUBSCRIPTION_PIN: key %d is not an Ed25519 public key in base64, 44 characters", i+1)
		}
		out = append(out, b)
	}
	return out, nil
}

// urlToken is the token in a subscription URL, its last path segment, as the
// servers and relays route it; "" when that is not one.
func urlToken(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	if t := strings.TrimSuffix(path.Base(p.Path), ".json"); tokenRE.MatchString(t) {
		return t
	}
	return ""
}

// unwrap takes the config out of what u served: as it is, unsigned, with no
// pin; out of its envelope, unchecked with no pin, and checked against the
// pins and u's token with some. It returns when a checked config was issued,
// and 0 otherwise.
func unwrap(u string, b []byte) ([]byte, int64, error) {
	var e envelope
	if json.Unmarshal(b, &e) != nil || e.Version == nil {
		if len(subPins) > 0 {
			return nil, 0, errors.New("serves a config that is not signed, and XRAY_SUBSCRIPTION_PIN is set")
		}
		return b, 0, nil
	}
	if *e.Version != 1 {
		return nil, 0, fmt.Errorf("serves a dotdash_subscription of version %d, which this image does not read", *e.Version)
	}
	if len(subPins) == 0 {
		return e.Body, 0, nil
	}
	sig, err := base64.StdEncoding.DecodeString(e.Sig)
	if t := urlToken(u); err == nil && t != "" && len(e.Body) > 0 {
		for _, k := range subPins {
			if ed25519.Verify(k, signedBytes(t, e.Issued, e.Body), sig) {
				return e.Body, e.Issued, nil
			}
		}
	}
	return nil, 0, errors.New("serves a config whose signature is not from a key in XRAY_SUBSCRIPTION_PIN for this URL's token")
}

// issuedFile is where the cache keeps when name's config was issued.
func issuedFile(name string) string {
	if p := cacheFile(name); p != "" {
		return strings.TrimSuffix(p, ".json") + ".issued"
	}
	return ""
}

// readIssued is when the config name ran on last was issued, from beside the
// cache; 0 with none.
func readIssued(name string) int64 {
	p := issuedFile(name)
	if p == "" {
		return 0
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		fmt.Fprintf(os.Stderr, "subscription: %s: the issued time beside XRAY_SUBSCRIPTION_CACHE is not a number; any signed config is taken\n", name)
		return 0
	}
	return n
}

// takeIssued records that name runs on a config issued then, when that is
// later than what it ran on: in memory, and beside the cache.
func takeIssued(name string, issued int64) {
	if issued <= subIssued[name] {
		return
	}
	subIssued[name] = issued
	if p := issuedFile(name); p != "" {
		if err := os.WriteFile(p, []byte(strconv.FormatInt(issued, 10)+"\n"), 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "subscription: %s: XRAY_SUBSCRIPTION_CACHE could not be written (%v)\n", name, envconf.Cause(err))
		}
	}
}
