package main

// Signed subscriptions. A dotdash server signs each device's Xray config with
// a key its group's servers share (subscription-sign), and a client that pins
// it (XRAY_SUBSCRIPTION_PIN) takes only a config signed for the token in its
// own URL, issued no earlier than the last one it took. Whoever serves the
// body, a relay or a CDN, can then neither change it, nor swap in another
// device's, nor bring back an older one.
//
// The signature is hybrid, Ed25519 and ML-DSA-65 (FIPS 204), and both must
// verify: a config stays unforgeable while either scheme holds, against a
// quantum computer too. The pin is the SHA-256 of the two public keys, which
// each envelope carries, so it stays 44 characters.

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/mldsa"
	"crypto/sha256"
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
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/morzecrew/platform-images/shared/go/envconf"
)

// What a signature covers, before the token and issued: a signature over
// anything else never verifies as a subscription's.
const sigContext = "dotdash-subscription-v1"

// The envelope a signing server serves in place of the bare config. Body is
// kept as its bytes, the ones the signature covers. Key is the Ed25519 public
// key then the ML-DSA-65 one, Sig the Ed25519 signature then the ML-DSA-65
// one, each in base64.
type envelope struct {
	Version *int            `json:"dotdash_subscription"`
	Issued  int64           `json:"issued"`
	Body    json.RawMessage `json:"body"`
	Key     string          `json:"key"`
	Sig     string          `json:"sig"`
}

const (
	keySize = ed25519.PublicKeySize + mldsa.MLDSA65PublicKeySize
	sigSize = ed25519.SignatureSize + mldsa.MLDSA65SignatureSize
)

// The pins in XRAY_SUBSCRIPTION_PIN, each the SHA-256 of an envelope's key,
// set by start. None: a config is taken unsigned, or out of its envelope
// unchecked, so servers can sign before their clients pin.
var subPins [][]byte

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

// signer is the two keys the group's secret makes.
type signer struct {
	ed ed25519.PrivateKey
	ml *mldsa.PrivateKey
}

// signingKey reads the group's signing key, 32 random bytes as 64 hex
// characters, and makes each scheme's key from its own HKDF output, so
// neither sees the other's seed. Its errors never show what the file holds.
func signingKey(file string) (signer, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return signer{}, fmt.Errorf("could not be read (%v)", envconf.Cause(err))
	}
	secret, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(secret) != 32 {
		return signer{}, errors.New("does not hold a signing key: 64 hex characters")
	}
	edSeed, err := hkdf.Key(sha256.New, secret, nil, sigContext+" ed25519", ed25519.SeedSize)
	if err != nil {
		return signer{}, err
	}
	mlSeed, err := hkdf.Key(sha256.New, secret, nil, sigContext+" ml-dsa-65", mldsa.PrivateKeySize)
	if err != nil {
		return signer{}, err
	}
	ml, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), mlSeed)
	return signer{ed25519.NewKeyFromSeed(edSeed), ml}, err
}

// public is what an envelope carries as its key.
func (s signer) public() []byte {
	return append(slices.Clone(s.ed.Public().(ed25519.PublicKey)), s.ml.PublicKey().Bytes()...)
}

func (s signer) sign(msg []byte) ([]byte, error) {
	ml, err := s.ml.Sign(nil, msg, &mldsa.Options{})
	return append(ed25519.Sign(s.ed, msg), ml...), err
}

// pinOf is the pin of an envelope's key, in base64.
func pinOf(key []byte) string {
	h := sha256.Sum256(key)
	return base64.StdEncoding.EncodeToString(h[:])
}

// subscriptionPin is the value a client pins for the signing key.
func subscriptionPin(file string) (string, error) {
	k, err := signingKey(file)
	if err != nil {
		return "", err
	}
	return pinOf(k.public()), nil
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
	sig, err := key.sign(signedBytes(args[1], issued, body))
	if err != nil {
		fmt.Fprintf(stderr, "FATAL: signing failed (%v)\n", err)
		return envconf.ExConfig
	}
	out := fmt.Sprintf("{\"dotdash_subscription\": 1, \"issued\": %d, \"body\": %s, \"key\": \"%s\", \"sig\": \"%s\"}\n",
		issued, body, base64.StdEncoding.EncodeToString(key.public()), base64.StdEncoding.EncodeToString(sig))
	// A client takes no answer over subMax, the envelope included.
	if len(out) > subMax {
		fmt.Fprintf(stderr, "FATAL: the signed config would be %d bytes, over the %d a client takes\n", len(out), subMax)
		return envconf.ExConfig
	}
	fmt.Fprint(stdout, out)
	return 0
}

// parsePins reads XRAY_SUBSCRIPTION_PIN: pins as subscription-pin prints
// them, separated by spaces, commas or newlines. A pin is named by its place.
func parsePins(s string) ([][]byte, error) {
	var out [][]byte
	for i, f := range strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == ',' }) {
		b, err := base64.StdEncoding.DecodeString(f)
		if err != nil || len(b) != sha256.Size {
			return nil, fmt.Errorf("XRAY_SUBSCRIPTION_PIN: pin %d is not one subscription-pin prints, 44 base64 characters", i+1)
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
	if !verified(urlToken(u), e) {
		return nil, 0, errors.New("serves a config whose signature is not from a key in XRAY_SUBSCRIPTION_PIN for this URL's token")
	}
	return e.Body, e.Issued, nil
}

// verified: e carries a pinned key, and both its signatures over token and
// issued and its body verify under it.
func verified(token string, e envelope) bool {
	key, err := base64.StdEncoding.DecodeString(e.Key)
	if err != nil || len(key) != keySize || token == "" || len(e.Body) == 0 {
		return false
	}
	h := sha256.Sum256(key)
	if !slices.ContainsFunc(subPins, func(p []byte) bool { return bytes.Equal(p, h[:]) }) {
		return false
	}
	sig, err := base64.StdEncoding.DecodeString(e.Sig)
	if err != nil || len(sig) != sigSize {
		return false
	}
	ml, err := mldsa.NewPublicKey(mldsa.MLDSA65(), key[ed25519.PublicKeySize:])
	msg := signedBytes(token, e.Issued, e.Body)
	return err == nil && ed25519.Verify(key[:ed25519.PublicKeySize], msg, sig[:ed25519.SignatureSize]) &&
		mldsa.Verify(ml, msg, sig[ed25519.SignatureSize:], &mldsa.Options{}) == nil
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
		if err := replaceFile(p, []byte(strconv.FormatInt(issued, 10)+"\n")); err != nil {
			fmt.Fprintf(os.Stderr, "subscription: %s: XRAY_SUBSCRIPTION_CACHE could not be written (%v)\n", name, envconf.Cause(err))
		}
	}
}
