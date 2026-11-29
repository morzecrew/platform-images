package main

// Hysteria2 for dotdash. {"$selfSigned": {...}} is a certificate derived from
// a seed and a name, byte for byte the same on every machine and every run,
// so its pin can be worked out wherever the seed is (hysteria2-pin), and
// every server of a group can print its siblings' pins. $hysteriaUsers's and
// $gatewayClients's object forms give each device a Hysteria2 password derived
// from its id under a key (hysteria2-auth prints one), so a Hysteria2 login is
// good on the machines holding that key alone and is never a device's VLESS
// id. testdata/hysteria2.json holds the vectors of both.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/morzecrew/platform-images/shared/go/envconf"
)

// The certificate's validity: fixed, so the certificate is, from the start of
// 2026 to RFC 5280's "no well-defined expiration date".
var (
	selfSignedFrom  = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	selfSignedUntil = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
)

// selfSignedCert derives the certificate for name from the 32 bytes of a
// seed, with nothing random in it:
//
//   - the key, ECDSA P-256: d = (HKDF-SHA256(seed, no salt,
//     "selfSigned/1 key:<name>", 40 bytes) mod (n-1)) + 1, FIPS 186-5 A.2.1's
//     way from extra bits to a scalar;
//   - the serial: HKDF-SHA256(seed, no salt, "selfSigned/1 serial:<name>",
//     16 bytes), the first byte's top bit cleared and the next one set;
//   - the name as its subject's CN and its one DNS SAN (Xray matches a hello
//     with no SNI against an empty CN), valid from selfSignedFrom to
//     selfSignedUntil, for server auth, not a CA;
//   - signed with SHA-256 by RFC 6979's deterministic ECDSA, which Go's
//     ecdsa gives a nil rand.
//
// P-256, not Ed25519: Xray's Hysteria2 client parrots Chrome's hello unless
// told not to, and Chrome's offers no Ed25519 signature
// (TestChromeParrotRejectsEd25519Server in apernet/quic-go).
func selfSignedCert(seed []byte, name string) ([]byte, *ecdsa.PrivateKey, error) {
	okm, err := hkdf.Key(sha256.New, seed, nil, "selfSigned/1 key:"+name, 40)
	if err != nil {
		return nil, nil, err
	}
	n1 := new(big.Int).Sub(elliptic.P256().Params().N, big.NewInt(1))
	d := new(big.Int).SetBytes(okm)
	d.Mod(d, n1).Add(d, big.NewInt(1))
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), d.FillBytes(make([]byte, 32)))
	if err != nil {
		return nil, nil, err
	}
	serial, err := hkdf.Key(sha256.New, seed, nil, "selfSigned/1 serial:"+name, 16)
	if err != nil {
		return nil, nil, err
	}
	serial[0] = serial[0]&0x7f | 0x40
	tmpl := &x509.Certificate{
		SerialNumber:          new(big.Int).SetBytes(serial),
		Subject:               pkix.Name{CommonName: name},
		DNSNames:              []string{name},
		NotBefore:             selfSignedFrom,
		NotAfter:              selfSignedUntil,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		SignatureAlgorithm:    x509.ECDSAWithSHA256,
	}
	der, err := x509.CreateCertificate(nil, tmpl, tmpl, &key.PublicKey, key)
	return der, key, err
}

// certPin is a certificate's pin as Xray's pinnedPeerCertSha256 and share
// links' pinSHA256 take it: the SHA-256 of its DER, in lowercase hex.
func certPin(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// certName is name as the certificate is made for it, lowercased, so either
// case gives the one certificate, and whether it is a DNS name.
func certName(name string) (string, bool) {
	name = strings.ToLower(name)
	return name, validHost(name) && !numericRE.MatchString(name)
}

// selfSignedFile derives the certificate from the seed in a file: 64
// lowercase hex characters, as morzer's hex generator writes them.
func selfSignedFile(seedFile, name string) ([]byte, *ecdsa.PrivateKey, error) {
	s, err := readHex64(seedFile, "a seed")
	if err != nil {
		return nil, nil, err
	}
	seed, _ := hex.DecodeString(s)
	return selfSignedCert(seed, name)
}

// selfSigned resolves {"$selfSigned": {"seed": "<path>", "name": "<name>"}},
// an element of tlsSettings.certificates, to the certificate and key derived
// from that seed for that name, in PEM a line an element, as Xray takes
// them inline. The key's lines are redacted; the summary shows the pin.
func selfSigned(target any) (envconf.Resolution, error) {
	const form = `"$selfSigned" takes an object of "seed", the absolute path of a seed file, and "name", the DNS name the certificate is for`
	obj, ok := target.(map[string]any)
	if !ok {
		return envconf.Resolution{}, errors.New(form)
	}
	for k := range obj {
		if k != "seed" && k != "name" {
			return envconf.Resolution{}, fmt.Errorf("%s, and this one also holds %q", form, k)
		}
	}
	seedFile, _ := obj["seed"].(string)
	if !filepath.IsAbs(seedFile) {
		return envconf.Resolution{}, errors.New(`"seed" of "$selfSigned" is an absolute path, as a string`)
	}
	raw, _ := obj["name"].(string)
	name, ok := certName(raw)
	if !ok {
		return envconf.Resolution{}, errors.New(`"name" of "$selfSigned" is not a DNS name, as a string`)
	}
	der, key, err := selfSignedFile(seedFile, name)
	if err != nil {
		return envconf.Resolution{}, fmt.Errorf("%s %v", seedFile, err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return envconf.Resolution{}, err
	}
	keyLines := pemLines("PRIVATE KEY", pkcs8)
	return envconf.Resolution{
		Value:   map[string]any{"certificate": pemLines("CERTIFICATE", der), "key": keyLines},
		Secrets: keyLines[1 : len(keyLines)-1],
		Note:    fmt.Sprintf("%s for %s, pin %s", seedFile, name, certPin(der)),
	}, nil
}

func pemLines(kind string, der []byte) []string {
	b := pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der})
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

// hysteriaAuth is a device's Hysteria2 password under a key: the first 32
// hex characters of sha256("<key>:hysteria2:<id>"), the key as its file
// holds it and the id lowercase, as dotdash derives a subscription token.
func hysteriaAuth(key, id string) string {
	sum := sha256.Sum256([]byte(key + ":hysteria2:" + id))
	return hex.EncodeToString(sum[:16])
}

// hysteriaUsersKeyed resolves $hysteriaUsers's object form,
//
//	{"clients": "<path>", "key": "<path>"}
//
// to the users the clients file makes, each one's auth its id's password
// under the key in place of the id.
func hysteriaUsersKeyed(target any) (envconf.Resolution, error) {
	const form = `"$hysteriaUsers" takes an absolute path, or an object of "clients" and "key"`
	obj, ok := target.(map[string]any)
	if !ok {
		return envconf.Resolution{}, errors.New(form)
	}
	for k := range obj {
		if k != "clients" && k != "key" {
			return envconf.Resolution{}, fmt.Errorf("%s, and this one also holds %q", form, k)
		}
	}
	clients, _ := obj["clients"].(string)
	keyFile, _ := obj["key"].(string)
	if !filepath.IsAbs(clients) || !filepath.IsAbs(keyFile) {
		return envconf.Resolution{}, errors.New(`"clients" and "key" of "$hysteriaUsers" are absolute paths, as strings`)
	}
	r, err := hysteriaUsers(clients)
	if err != nil {
		return envconf.Resolution{}, fmt.Errorf("%s %v", clients, err)
	}
	key, err := readHex64(keyFile, "a key")
	if err != nil {
		return envconf.Resolution{}, fmt.Errorf("%s %v", keyFile, err)
	}
	users := r.Value.([]hysteriaUser)
	for i := range users {
		users[i].Auth = hysteriaAuth(key, users[i].Auth)
		r.Secrets = append(r.Secrets, users[i].Auth)
	}
	r.Note = fmt.Sprintf("%s, their passwords derived under %s %s", clients, keyFile, r.Note)
	return r, nil
}

// keyedUsers are the users of $gatewayClients's object form, which JSON sees
// as the list alone; the key goes with them to gatewayCheck, which records
// it for the agent to derive the users it adds.
type keyedUsers struct {
	users []hysteriaUser
	key   string
}

func (k keyedUsers) MarshalJSON() ([]byte, error) { return json.Marshal(k.users) }

// hysteria2Cmd prints what a Hysteria2 link needs, from a secret file and one
// value; the file is read, so the secret never reaches a command line:
//
//	hysteria2-pin <seed file> <name>   the pin of $selfSigned's certificate
//	hysteria2-auth <key file> <uuid>   a device's password under the key
func hysteria2Cmd(command string, args []string) int {
	what, value := "seed", "DNS name"
	if command == "hysteria2-auth" {
		what, value = "key", "device's UUID"
	}
	usage := fmt.Sprintf("usage: xray-entrypoint %s <absolute path of the %s> <%s>", command, what, value)
	switch {
	case len(args) != 2:
		fmt.Fprintln(os.Stderr, usage)
		return 2
	case !filepath.IsAbs(args[0]):
		fmt.Fprintf(os.Stderr, "%s\nThe first argument is not an absolute path, and is not shown in case it is the %s itself.\n", usage, what)
		return 2
	}
	var out string
	var err error
	if command == "hysteria2-pin" {
		name, ok := certName(args[1])
		if !ok {
			fmt.Fprintln(os.Stderr, usage+"\nThe name is not a DNS name.")
			return 2
		}
		var der []byte
		if der, _, err = selfSignedFile(args[0], name); err == nil {
			out = certPin(der)
		}
	} else {
		if !uuidRE.MatchString(args[1]) {
			fmt.Fprintln(os.Stderr, usage+"\nThe id is not a UUID, 8-4-4-4-12 hex digits.")
			return 2
		}
		var key string
		if key, err = readHex64(args[0], "a key"); err == nil {
			out = hysteriaAuth(key, strings.ToLower(args[1]))
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: %s %v\n", args[0], err)
		return envconf.ExConfig
	}
	fmt.Println(out)
	return 0
}
