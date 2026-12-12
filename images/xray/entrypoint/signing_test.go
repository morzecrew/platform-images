package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	sigSeed  = "9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60"
	sigToken = "0123456789abcdef0123456789abcdef"
	sigBody  = `{"outbounds": [{"tag": "dotdash-1-reality", "protocol": "vless"}, {"tag": "dns-out", "protocol": "dns"}]}`
)

// signedBody is what subscription-sign prints for body, and the pin of the key
// it signed with.
func signedBody(t *testing.T, token string, issued, body string) (string, string) {
	t.Helper()
	key := write(t, filepath.Join(t.TempDir(), "key"), sigSeed+"\n", 0o600)
	var out, errOut bytes.Buffer
	if rc := signCmd([]string{key, token, issued}, strings.NewReader("\n"+body+"\n"), &out, &errOut); rc != 0 {
		t.Fatalf("subscription-sign: %d %s", rc, errOut.String())
	}
	pin, err := subscriptionPin(key)
	if err != nil {
		t.Fatal(err)
	}
	return out.String(), pin
}

func pinned(t *testing.T, pins ...string) {
	t.Helper()
	keys, err := parsePins(strings.Join(pins, " "))
	if err != nil {
		t.Fatal(err)
	}
	subPins = keys
	t.Cleanup(func() { subPins = nil })
}

func TestSignedSubscriptions(t *testing.T) {
	env, pin := signedBody(t, sigToken, "1700000000", sigBody)
	var e envelope
	if err := json.Unmarshal([]byte(env), &e); err != nil || e.Version == nil || *e.Version != 1 || e.Issued != 1700000000 ||
		string(e.Body) != sigBody {
		t.Fatalf("the envelope: %v %s", err, env)
	}
	u := "https://sub.example.net/" + sigToken
	other := "https://sub.example.net/fedcba9876543210fedcba9876543210"
	tampered := strings.Replace(env, `"vless"`, `"freedom"`, 1)
	future := strings.Replace(env, `"issued": 1700000000`, `"issued": 1800000000`, 1)
	v2 := strings.Replace(env, `"dotdash_subscription": 1`, `"dotdash_subscription": 2`, 1)
	otherFile := write(t, filepath.Join(t.TempDir(), "other"), strings.Repeat("07", 32), 0o600)
	otherKey, err := signingKey(otherFile)
	if err != nil {
		t.Fatal(err)
	}
	otherPin := pinOf(otherKey.public())
	if len(pin) != 44 || pin == otherPin {
		t.Fatalf("pins: %q %q", pin, otherPin)
	}
	// Each half of the signature broken alone, and another key in its place.
	broken := func(at int) string {
		sig, _ := base64.StdEncoding.DecodeString(e.Sig)
		sig[at] ^= 1
		return strings.Replace(env, e.Sig, base64.StdEncoding.EncodeToString(sig), 1)
	}
	brokenEd, brokenML := broken(3), broken(ed25519.SignatureSize+3)
	otherEnv := strings.Replace(env, e.Key, base64.StdEncoding.EncodeToString(otherKey.public()), 1)

	// No pin: a bare config as it is, an envelope unwrapped unchecked.
	for _, c := range []struct{ name, served string }{{"bare", sigBody}, {"signed", env}, {"tampered", tampered}} {
		b, issued, err := unwrap(u, []byte(c.served))
		if err != nil || issued != 0 || !strings.Contains(string(b), `"outbounds"`) {
			t.Errorf("no pin, %s: %s %d %v", c.name, b, issued, err)
		}
	}
	// A pin: only a signature by a pinned key, for this URL's token.
	pinned(t, otherPin, pin)
	if b, issued, err := unwrap(u, []byte(env)); err != nil || issued != 1700000000 || string(b) != sigBody {
		t.Errorf("pinned, signed: %s %d %v", b, issued, err)
	}
	if _, _, err := unwrap(u+".json", []byte(env)); err != nil {
		t.Errorf("pinned, the .json URL: %v", err)
	}
	for _, c := range []struct{ name, u, served, want string }{
		{"bare", u, sigBody, "not signed, and XRAY_SUBSCRIPTION_PIN is set"},
		{"a changed body", u, tampered, "signature is not from a key in XRAY_SUBSCRIPTION_PIN"},
		{"a changed issued", u, future, "signature is not from a key"},
		{"its Ed25519 signature broken", u, brokenEd, "signature is not from a key"},
		{"its ML-DSA signature broken", u, brokenML, "signature is not from a key"},
		{"another key's, pinned, over this one's signature", u, otherEnv, "signature is not from a key"},
		{"another device's", other, env, "signature is not from a key"},
		{"no token in the URL", "https://sub.example.net/sub", env, "signature is not from a key"},
		{"version 2", u, v2, "version 2, which this image does not read"},
		{"issued zero", u, strings.Replace(env, `"issued": 1700000000`, `"issued": 0`, 1), "signature is not from a key"},
	} {
		if _, _, err := unwrap(c.u, []byte(c.served)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("pinned, %s: %v, want %q", c.name, err, c.want)
		}
	}
	pinned(t, otherPin)
	if _, _, err := unwrap(u, []byte(env)); err == nil {
		t.Error("signed by a key not pinned, and taken")
	}
}

// A pinned client takes no config issued before the one it runs on, from any
// of its URLs, and the next URL is tried; through the proxy, a refused one is
// not fetched again directly.
func TestSignedSubscriptionsGoForward(t *testing.T) {
	older, pin := signedBody(t, sigToken, "1700000000", sigBody)
	newer, _ := signedBody(t, sigToken, "1700000600", sigBody)
	pinned(t, pin)
	subIssued = map[string]int64{"f": 1700000300}
	t.Cleanup(func() { subIssued = map[string]int64{} })
	tokenServer := func(body string) (string, *int) {
		_, u, n := subServer(t, 200, body)
		return strings.TrimSuffix(u, "/0123456789abcdef0123456789abcdef") + "/" + sigToken, n
	}
	oldURL, _ := tokenServer(older)
	newURL, _ := tokenServer(newer)
	if _, _, err := get("f", []subURL{{1, oldURL}}, nil); err == nil ||
		!strings.Contains(err.Error(), "issued at 1700000000, before the one it runs on (1700000300)") {
		t.Fatalf("an older config: %v", err)
	}
	b, issued, err := get("f", []subURL{{1, oldURL}, {2, newURL}}, nil)
	if err != nil || issued != 1700000600 || !strings.Contains(string(b), "dotdash-1-reality") {
		t.Fatalf("the next URL's newer config: %s %d %v", b, issued, err)
	}
	// Unsigned through the proxy: refused, and not fetched directly.
	bare, direct := tokenServer(sigBody)
	proxy, _, _ := subServer(t, 200, sigBody)
	p, _ := url.Parse(proxy.URL)
	if _, _, err := getURL("f", bare, p); err == nil || *direct != 0 {
		t.Fatalf("an unsigned config through the proxy: %v, %d direct fetch(es)", err, *direct)
	}
}

// The cache keeps when its config was issued, with the config, and only a
// later time; with a pin, a copy that was not signed is not used.
func TestTheCacheKeepsWhenItsConfigWasIssued(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XRAY_SUBSCRIPTION_CACHE", dir)
	name := "/run/secrets/subscription_url"
	t.Cleanup(func() { subIssued, subs = map[string]int64{}, map[string][]byte{} })
	subIssued, subs = map[string]int64{}, map[string][]byte{name: []byte(`[{"protocol": "vless", "tag": "dotdash-1"}]`)}
	if !takeIssued(name, 1700000600) || takeIssued(name, 1700000000) || takeIssued(name, 1700000600) {
		t.Fatal("takeIssued took a time not later than the one it had")
	}
	writeCaches()
	if b, _ := os.ReadFile(filepath.Join(dir, "subscription_url.json")); !strings.HasPrefix(string(b), `{"issued": 1700000600, "outbounds": [`) {
		t.Fatalf("the cache: %s", b)
	}
	pinned(t, pinOf(bytes.Repeat([]byte{1}, keySize)))
	if b, issued, err := readCache(name); err != nil || issued != 1700000600 || !strings.Contains(string(b), "dotdash-1") {
		t.Fatalf("pinned, a signed copy: %s %d %v", b, issued, err)
	}
	write(t, filepath.Join(dir, "subscription_url.json"), `[{"protocol": "vless", "tag": "dotdash-1"}]`, 0o600)
	if b, _, err := readCache(name); b != nil || err == nil || !strings.Contains(err.Error(), "not signed, and XRAY_SUBSCRIPTION_PIN is set") {
		t.Fatalf("pinned, an unsigned copy: %s %v", b, err)
	}
	subPins = nil
	if b, issued, err := readCache(name); err != nil || issued != 0 || b == nil {
		t.Fatalf("unpinned, an unsigned copy: %s %d %v", b, issued, err)
	}
}

func TestSubscriptionSignRefusals(t *testing.T) {
	dir := t.TempDir()
	good := write(t, filepath.Join(dir, "good"), sigSeed, 0o600)
	short := write(t, filepath.Join(dir, "short"), "secretvalue", 0o600)
	for _, c := range []struct {
		name string
		args []string
		in   string
		want string
	}{
		{"a key in place of its path", []string{sigSeed, sigToken, "1"}, "{}", "not shown in case it is the key itself"},
		{"a token that is not one", []string{good, "xyz", "1"}, "{}", "not 32 lowercase hex"},
		{"issued not a number", []string{good, sigToken, "soon"}, "{}", "seconds since 1970"},
		{"issued zero", []string{good, sigToken, "0"}, "{}", "positive number of seconds"},
		{"a key that is not one", []string{short, sigToken, "1"}, "{}", "does not hold a signing key"},
		{"a body that is not JSON", []string{good, sigToken, "1"}, "{", "not JSON"},
	} {
		var out, errOut bytes.Buffer
		rc := signCmd(c.args, strings.NewReader(c.in), &out, &errOut)
		if rc == 0 || !strings.Contains(errOut.String(), c.want) || strings.Contains(errOut.String(), "secretvalue") ||
			strings.Contains(errOut.String(), sigSeed[8:]) || out.Len() != 0 {
			t.Errorf("%s: %d %q", c.name, rc, errOut.String())
		}
	}
	if _, err := parsePins("AAAA"); err == nil || !strings.Contains(err.Error(), "pin 1 is not one subscription-pin prints") {
		t.Errorf("a short pin: %v", err)
	}
	if _, err := parsePins(" , "); err == nil || !strings.Contains(err.Error(), "holds no pin") {
		t.Errorf("a pin setting with no pin: %v", err)
	}
	if p, err := parsePins(""); err != nil || p != nil {
		t.Errorf("no pin setting: %v %v", p, err)
	}
}

// A cached copy is held to the same allowlist as a fetched config.
func TestACachedCopyIsHeldToTheAllowlist(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XRAY_SUBSCRIPTION_CACHE", dir)
	name := "/run/secrets/subscription_url"
	write(t, filepath.Join(dir, "subscription_url.json"), `[{"protocol": "freedom", "tag": "dotdash-x"}]`, 0o600)
	if b, _, err := readCache(name); b != nil || err == nil {
		t.Fatalf("a cached freedom outbound was used: %s", b)
	}
	write(t, filepath.Join(dir, "subscription_url.json"), `[{"protocol": "vless", "tag": "dotdash-1"}]`, 0o600)
	if b, _, err := readCache(name); b == nil || err != nil {
		t.Fatalf("a cached vless outbound was not used: %v", err)
	}
}

// A config that fits alone but not in its envelope is refused, as a client
// would refuse the envelope.
func TestSubscriptionSignFitsAClient(t *testing.T) {
	key := write(t, filepath.Join(t.TempDir(), "key"), sigSeed, 0o600)
	body := `{"outbounds": [], "pad": "` + strings.Repeat("x", subMax-40) + `"}`
	var out, errOut bytes.Buffer
	if rc := signCmd([]string{key, sigToken, "1"}, strings.NewReader(body), &out, &errOut); rc == 0 || out.Len() != 0 ||
		!strings.Contains(errOut.String(), "over the") {
		t.Fatalf("%d %q", rc, errOut.String())
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, os.ErrClosed }

// An envelope that could not be written is a failure, not an empty success.
func TestSubscriptionSignFailsOnAWriteError(t *testing.T) {
	key := write(t, filepath.Join(t.TempDir(), "key"), sigSeed, 0o600)
	var errOut bytes.Buffer
	if rc := signCmd([]string{key, sigToken, "1"}, strings.NewReader(sigBody), failingWriter{}, &errOut); rc == 0 ||
		!strings.Contains(errOut.String(), "could not be written") {
		t.Fatalf("%d %q", rc, errOut.String())
	}
}

// Pinned, then unpinned, then pinned again: the unpinned run takes an
// unchecked config and caches it as the bare array, never with the signed
// one's time, so the pinned run after it does not start on it.
func TestAnUncheckedConfigIsNeverCachedAsSigned(t *testing.T) {
	t.Setenv("XRAY_SUBSCRIPTION_CACHE", t.TempDir())
	t.Cleanup(func() { subIssued, subs, subPins = map[string]int64{}, map[string][]byte{}, nil })
	_, u, _ := subServer(t, 200, sigBody)
	f := urlFile(t, u)
	write(t, cacheFile(f), `{"issued": 1700000000, "outbounds": [{"protocol": "vless", "tag": "dotdash-signed"}]}`, 0o600)

	subIssued, subs, subPins = map[string]int64{}, map[string][]byte{}, nil
	if _, err := subscription(f); err != nil {
		t.Fatal(err)
	}
	writeCaches()
	if b, _ := os.ReadFile(cacheFile(f)); strings.Contains(string(b), "issued") || !strings.Contains(string(b), "dotdash-1-reality") {
		t.Fatalf("unpinned, the cache: %s", b)
	}

	pinned(t, pinOf(bytes.Repeat([]byte{1}, keySize)))
	subIssued, subs = map[string]int64{}, map[string][]byte{}
	write(t, f, "http://127.0.0.1:9/"+sigToken, 0o600)
	res, err := subscription(f)
	if outs, ok := res.Value.([]any); err != nil || !ok || len(outs) != 0 {
		t.Fatalf("pinned again, offline: %v, %v", res.Value, err)
	}
}
