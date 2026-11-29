package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// testdata/hysteria2.json was written by a Python implementation of the
// derivations, independently of this one (pyca/cryptography for the
// certificate), from the spec its "about" holds.
type hysteria2Vectors struct {
	Certificates []struct{ Seed, Name, Key, Serial, Pin, DER string } `json:"certificates"`
	Auth         []struct{ Key, ID, Auth string }                     `json:"auth"`
}

func readHysteria2Vectors(t *testing.T) hysteria2Vectors {
	t.Helper()
	raw, err := os.ReadFile("testdata/hysteria2.json")
	if err != nil {
		t.Fatal(err)
	}
	var v hysteria2Vectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Certificates) < 3 || len(v.Auth) < 3 {
		t.Fatalf("%d certificates, %d auths", len(v.Certificates), len(v.Auth))
	}
	return v
}

// The DER byte for byte, so a Go release that encodes a field otherwise, or
// signs otherwise, fails the image's build rather than move every pin.
func TestSelfSignedMatchesTheVector(t *testing.T) {
	for i, v := range readHysteria2Vectors(t).Certificates {
		seed, _ := hex.DecodeString(v.Seed)
		der, key, err := selfSignedCert(seed, v.Name)
		if err != nil {
			t.Fatalf("vector %d: %v", i, err)
		}
		if got := hex.EncodeToString(der); got != v.DER {
			t.Errorf("vector %d (%s): DER\n got %s\nwant %s", i, v.Name, got, v.DER)
		}
		if got := certPin(der); got != v.Pin {
			t.Errorf("vector %d: pin %s, want %s", i, got, v.Pin)
		}
		if got := fmt.Sprintf("%064x", key.D); got != v.Key {
			t.Errorf("vector %d: key %s, want %s", i, got, v.Key)
		}
		c, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprintf("%032x", c.SerialNumber); got != v.Serial {
			t.Errorf("vector %d: serial %s, want %s", i, got, v.Serial)
		}
		if c.Subject.CommonName != v.Name || !slices.Equal(c.DNSNames, []string{v.Name}) || c.IsCA ||
			c.SignatureAlgorithm != x509.ECDSAWithSHA256 || !c.NotBefore.Equal(selfSignedFrom) || !c.NotAfter.Equal(selfSignedUntil) {
			t.Errorf("vector %d: %+v", i, c)
		}
		if err := c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature); err != nil {
			t.Errorf("vector %d: %v", i, err)
		}
	}
}

func TestSelfSignedIsDeterministic(t *testing.T) {
	seed := bytes.Repeat([]byte{7}, 32)
	other := bytes.Repeat([]byte{8}, 32)
	a, _, err := selfSignedCert(seed, "example.com")
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		b, _, _ := selfSignedCert(seed, "example.com")
		if !bytes.Equal(a, b) {
			t.Fatal("the same seed and name gave two certificates")
		}
	}
	b, _, _ := selfSignedCert(seed, "b.example.com")
	c, _, _ := selfSignedCert(other, "example.com")
	if bytes.Equal(a, b) || bytes.Equal(a, c) {
		t.Error("another name or another seed gave the same certificate")
	}
}

func TestAuthMatchesTheVector(t *testing.T) {
	for i, v := range readHysteria2Vectors(t).Auth {
		if got := hysteriaAuth(v.Key, v.ID); got != v.Auth || len(got) != 32 {
			t.Errorf("vector %d: %s, want %s", i, got, v.Auth)
		}
	}
}

// What Xray reads: a certificate and key it can load inline, whose leaf
// is the one the pin names; the key's lines redacted, the certificate's not.
func TestSelfSignedResolves(t *testing.T) {
	v := readHysteria2Vectors(t).Certificates[1]
	dir := t.TempDir()
	seed := write(t, filepath.Join(dir, "seed"), v.Seed+"\n", 0o400)
	src := write(t, filepath.Join(dir, "c.json"), `{"inbounds": [{"streamSettings": {"tlsSettings": {"certificates": [{"$selfSigned": {"seed": "`+seed+`", "name": "`+strings.ToUpper(v.Name)+`"}}]}}}]}`, 0o600)
	c, err := resolveFile(src)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Inbounds []struct {
			StreamSettings struct {
				TLSSettings struct {
					Certificates []struct{ Certificate, Key []string } `json:"certificates"`
				} `json:"tlsSettings"`
			} `json:"streamSettings"`
		} `json:"inbounds"`
	}
	if err := json.Unmarshal(c.Out, &doc); err != nil {
		t.Fatal(err)
	}
	got := doc.Inbounds[0].StreamSettings.TLSSettings.Certificates[0]
	pair, err := tls.X509KeyPair([]byte(strings.Join(got.Certificate, "\n")), []byte(strings.Join(got.Key, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	if certPin(pair.Certificate[0]) != v.Pin {
		t.Error("the name in another case gave another certificate")
	}
	if want := []string{"inbounds[0].streamSettings.tlsSettings.certificates[0]", "$selfSigned", "", seed + " for " + v.Name + ", pin " + v.Pin}; c.Refs[0].Path != want[0] || c.Refs[0].Kind != want[1] || c.Refs[0].File != want[2] || c.Refs[0].Note != want[3] {
		t.Errorf("ref %+v", c.Refs[0])
	}
	if !slices.Equal(c.Values, got.Key[1:len(got.Key)-1]) {
		t.Errorf("values to redact %v", c.Values)
	}
}

func TestSelfSignedRefusals(t *testing.T) {
	dir := t.TempDir()
	seed := write(t, filepath.Join(dir, "seed"), strings.Repeat("0", 64), 0o400)
	upper := write(t, filepath.Join(dir, "upper"), strings.Repeat("A", 64), 0o400)
	short := write(t, filepath.Join(dir, "short"), strings.Repeat("0", 63), 0o400)
	for _, tc := range []struct{ name, target, want string }{
		{"a path", `"` + seed + `"`, `"$selfSigned" takes an object of "seed"`},
		{"another key", `{"seed": "` + seed + `", "name": "a.example", "days": 3}`, `and this one also holds "days"`},
		{"no seed", `{"name": "a.example"}`, `"seed" of "$selfSigned" is an absolute path`},
		{"a relative seed", `{"seed": "seed", "name": "a.example"}`, `"seed" of "$selfSigned" is an absolute path`},
		{"no name", `{"seed": "` + seed + `"}`, `"name" of "$selfSigned" is not a DNS name`},
		{"an address", `{"seed": "` + seed + `", "name": "192.0.2.1"}`, `"name" of "$selfSigned" is not a DNS name`},
		{"a wildcard", `{"seed": "` + seed + `", "name": "*.example.com"}`, `is not a DNS name`},
		{"a trailing dot", `{"seed": "` + seed + `", "name": "example.com."}`, `is not a DNS name`},
		{"a name that is not a string", `{"seed": "` + seed + `", "name": 7}`, `is not a DNS name`},
		{"an uppercase seed", `{"seed": "` + upper + `", "name": "a.example"}`, upper + " does not hold a seed: 64 lowercase hex characters"},
		{"a short seed", `{"seed": "` + short + `", "name": "a.example"}`, short + " does not hold a seed"},
		{"a missing seed", `{"seed": "` + dir + `/absent", "name": "a.example"}`, dir + "/absent does not exist"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := write(t, filepath.Join(t.TempDir(), "c.json"), `{"certificates": [{"$selfSigned": `+tc.target+`}]}`, 0o600)
			_, err := resolveFile(src)
			if err == nil || !strings.Contains(err.Error(), "certificates[0]: ") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v\nwant %q", err, tc.want)
			}
		})
	}
}

func TestHysteriaUsersKeyed(t *testing.T) {
	dir := t.TempDir()
	key := strings.Repeat("ab", 32)
	list := write(t, filepath.Join(dir, "clients"), strings.ToUpper(clientA)+"\n"+clientB+" phone\n", 0o400)
	keyFile := write(t, filepath.Join(dir, "key"), key+"\n", 0o400)
	src := write(t, filepath.Join(dir, "c.json"), `{"users": {"$hysteriaUsers": {"clients": "`+list+`", "key": "`+keyFile+`"}}}`, 0o600)
	c, err := resolveFile(src)
	if err != nil {
		t.Fatal(err)
	}
	authA, authB := hysteriaAuth(key, clientA), hysteriaAuth(key, clientB)
	if want := `{"users":[{"auth":"` + authA + `"},{"auth":"` + authB + `","email":"phone"}]}` + "\n"; string(c.Out) != want {
		t.Errorf("resolved\n got %s\nwant %s", c.Out, want)
	}
	if !slices.Equal(c.Values, []string{clientA, clientB, authA, authB}) {
		t.Errorf("values to redact %v", c.Values)
	}
	if want := list + ", their passwords derived under " + keyFile + " (2 clients)"; c.Refs[0].Note != want || c.Refs[0].File != "" {
		t.Errorf("ref %+v", c.Refs[0])
	}
	// The string form is unchanged: the ids themselves.
	if r, err := hysteriaUsers(list); err != nil || r.Value.([]hysteriaUser)[0].Auth != clientA {
		t.Errorf("the path form: %+v, %v", r, err)
	}

	bad := write(t, filepath.Join(dir, "bad"), "not-a-uuid\n", 0o400)
	short := write(t, filepath.Join(dir, "short"), key[:63], 0o400)
	for _, tc := range []struct{ name, target, want string }{
		{"a relative path", `"clients"`, `"$hysteriaUsers" takes an absolute path, or an object of "clients" and "key"`},
		{"a number", `7`, `"$hysteriaUsers" takes an absolute path, or an object of "clients" and "key"`},
		{"another key", `{"clients": "` + list + `", "key": "` + keyFile + `", "relays": "/x"}`, `and this one also holds "relays"`},
		{"no key", `{"clients": "` + list + `"}`, `"clients" and "key" of "$hysteriaUsers" are absolute paths`},
		{"a relative key", `{"clients": "` + list + `", "key": "key"}`, `are absolute paths`},
		{"a bad list", `{"clients": "` + bad + `", "key": "` + keyFile + `"}`, bad + " line 1: the id is not a UUID"},
		{"a short key", `{"clients": "` + list + `", "key": "` + short + `"}`, short + " does not hold a key: 64 lowercase hex characters"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := write(t, filepath.Join(t.TempDir(), "c.json"), `{"users": {"$hysteriaUsers": `+tc.target+`}}`, 0o600)
			_, err := resolveFile(src)
			if err == nil || !strings.Contains(err.Error(), "users: ") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v\nwant %q", err, tc.want)
			}
			if strings.Contains(err.Error(), key) {
				t.Errorf("error %q carries the key", err)
			}
		})
	}
}

func TestHysteria2Commands(t *testing.T) {
	v := readHysteria2Vectors(t)
	dir := t.TempDir()
	seed := write(t, filepath.Join(dir, "seed"), v.Certificates[0].Seed+"\n", 0o400)
	key := write(t, filepath.Join(dir, "key"), v.Auth[1].Key+"\n", 0o400)
	upper := write(t, filepath.Join(dir, "upper"), strings.Repeat("A", 64), 0o400)
	for _, tc := range []struct {
		args []string
		code int
		out  string
	}{
		{[]string{"hysteria2-pin", seed, v.Certificates[0].Name}, 0, v.Certificates[0].Pin + "\n"},
		{[]string{"hysteria2-pin", seed, strings.ToUpper(v.Certificates[0].Name)}, 0, v.Certificates[0].Pin + "\n"},
		{[]string{"hysteria2-auth", key, v.Auth[1].ID}, 0, v.Auth[1].Auth + "\n"},
		{[]string{"hysteria2-auth", key, strings.ToUpper(v.Auth[1].ID)}, 0, v.Auth[1].Auth + "\n"},
		{[]string{"hysteria2-pin", seed}, 2, ""},
		{[]string{"hysteria2-pin", v.Certificates[0].Seed, "example.com"}, 2, ""},
		{[]string{"hysteria2-pin", seed, "192.0.2.1"}, 2, ""},
		{[]string{"hysteria2-pin", seed, "example.com", "x"}, 2, ""},
		{[]string{"hysteria2-auth", key, "not-a-uuid"}, 2, ""},
		{[]string{"hysteria2-auth", v.Auth[1].Key, v.Auth[1].ID}, 2, ""},
		{[]string{"hysteria2-pin", upper, "example.com"}, 78, ""},
		{[]string{"hysteria2-auth", upper, v.Auth[1].ID}, 78, ""},
		{[]string{"hysteria2-auth", filepath.Join(dir, "absent"), v.Auth[1].ID}, 78, ""},
	} {
		var code int
		out := filepath.Join(dir, "out")
		errOut := stderr(t, func() {
			f, err := os.Create(out)
			if err != nil {
				t.Fatal(err)
			}
			old := os.Stdout
			os.Stdout = f
			code = hysteria2Cmd(tc.args[0], tc.args[1:])
			os.Stdout = old
			f.Close()
		})
		if b, _ := os.ReadFile(out); string(b) != tc.out {
			t.Errorf("%v: printed %q, want %q", tc.args, b, tc.out)
		}
		if code != tc.code {
			t.Errorf("%v: exit %d, want %d (%s)", tc.args, code, tc.code, errOut)
		}
		if strings.Contains(errOut, v.Certificates[0].Seed) || strings.Contains(errOut, v.Auth[1].Key) {
			t.Errorf("%v: stderr carries the secret: %s", tc.args, errOut)
		}
	}
}

// The relay's Hysteria2 inbound with its own key: resolved with the
// passwords, recorded for the agent, and refused where it does not fit.
func TestGatewayClientsKeyed(t *testing.T) {
	defer func() { gw.users = nil }()
	key := strings.Repeat("cd", 32)
	keyFile := write(t, filepath.Join(t.TempDir(), "hy2_key"), key+"\n", 0o400)
	gw.users = []gwUser{{clientA, "phone@a"}}
	dir := t.TempDir()
	servers := write(t, filepath.Join(dir, "servers"), server1("a", "a.example.com", clientA), 0o400)
	resolve := func(devices string) (map[string]any, error) {
		src := filepath.Join(t.TempDir(), "src")
		if err := os.Mkdir(src, 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(src, "gateway.json"), `{"$gateway": {"servers": "`+servers+`"}}`, 0o600)
		write(t, filepath.Join(src, "xray.json"), devices, 0o600)
		configs, err := resolveDir(src)
		if err != nil {
			return nil, err
		}
		gatewayInstall()
		if !slices.Contains(configs[1].Values, hysteriaAuth(key, clientA)) || !slices.Contains(configs[1].Values, clientA) {
			t.Errorf("values to redact %v", configs[1].Values)
		}
		return asJSON(t, configs[1]), nil
	}
	keyed := strings.Replace(gwDevices, `{"$gatewayClients": "hysteria"}`, `{"$gatewayClients": {"hysteria": "`+keyFile+`"}}`, 1)
	got, err := resolve(keyed)
	if err != nil {
		t.Fatal(err)
	}
	users := fmt.Sprint(got["inbounds"].([]any)[1].(map[string]any)["settings"].(map[string]any)["users"])
	if users != "[map[auth:"+hysteriaAuth(key, clientA)+" email:phone@a]]" {
		t.Errorf("hysteria users %s", users)
	}
	if !slices.Equal(gw.inbounds, []gwInbound{{"devices", "vless", "xtls-rprx-vision", 8443, ""}, {"devices-hy2", "hysteria", "", 8448, key}}) {
		t.Errorf("recorded %+v", gw.inbounds)
	}

	for _, tc := range []struct{ name, devices, want string }{
		{"a relative key", strings.Replace(keyed, keyFile, "hy2_key", 1), `"$gatewayClients" takes an object of "hysteria" alone`},
		{"another key", strings.Replace(keyed, `"hysteria": "`, `"x": 1, "hysteria": "`, 1), `"$gatewayClients" takes an object of "hysteria" alone`},
		{"vless with a key", strings.Replace(gwDevices, `{"$gatewayClients": "vless"}`, `{"$gatewayClients": {"vless": "`+keyFile+`"}}`, 1), `"$gatewayClients" takes an object of "hysteria" alone`},
		{"a key that is not one", strings.Replace(keyed, keyFile, servers, 1), servers + " does not hold a key"},
		{"in a VLESS inbound", strings.Replace(gwDevices, `{"$gatewayClients": "vless"}`, `{"$gatewayClients": {"hysteria": "`+keyFile+`"}}`, 1), `inbounds[0].settings.clients: $gatewayClients is "vless" in a VLESS inbound's settings.clients, or "hysteria" or {"hysteria": <key>}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := resolve(tc.devices); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v\nwant %q", err, tc.want)
			}
		})
	}
}

// The agent adds a keyed inbound's devices by their passwords, mends one it
// holds by id (restarting Xray, as that id may still be logged in to
// Hysteria2, though the VLESS inbound keeps it), sends nothing while nothing
// changes, and restarts Xray for a device removed while connected.
func TestGatewayKeyedRounds(t *testing.T) {
	f, lists, _ := gwAgent(t)
	key := strings.Repeat("ef", 32)
	keyFile := write(t, filepath.Join(t.TempDir(), "hy2_key"), key+"\n", 0o400)
	write(t, filepath.Join(gwTestSrc, "xray.json"), strings.Replace(gwDevices, `{"$gatewayClients": "hysteria"}`, `{"$gatewayClients": {"hysteria": "`+keyFile+`"}}`, 1), 0o600)
	if _, err := resolveDir(gwTestSrc); err != nil {
		t.Fatal(err)
	}
	gatewayInstall()
	f.users["devices-hy2"] = map[string]string{"phone@a": devA}
	f.online["phone@a"] = true
	lists[10901] = struct {
		code int
		body string
	}{200, list(devA + " phone")}
	lists[10902] = struct {
		code int
		body string
	}{200, list(devB + " tablet")}
	logs := stderr(t, func() {
		if !gatewayRound("", "", nil) {
			t.Error("no restart for phone@a's id, still logged in to Hysteria2, taken from the keyed inbound")
		}
	})
	if !strings.Contains(logs, "phone@a removed while connected") {
		t.Errorf("logs %q", logs)
	}
	hy, vl := f.users["devices-hy2"], f.users["devices"]
	if len(hy) != 4 || hy["phone@a"] != hysteriaAuth(key, devA) || hy["tablet@b"] != hysteriaAuth(key, devB) || hy["#check@a"] != hysteriaAuth(key, gwStates["a"].check) {
		t.Errorf("devices-hy2 holds %v", hy)
	}
	if len(vl) != 4 || vl["phone@a"] != devA || vl["tablet@b"] != devB {
		t.Errorf("devices holds %v", vl)
	}

	f.calls = nil
	if gatewayRound("", "", nil) || slices.Contains(f.calls, "adu") || slices.Contains(f.calls, "rmu") {
		t.Errorf("a round with no change restarted or called %v", f.calls)
	}

	lists[10901] = struct {
		code int
		body string
	}{200, list()}
	stderr(t, func() {
		if !gatewayRound("", "", nil) {
			t.Error("no restart for a removed device still connected")
		}
	})
	if _, ok := f.users["devices-hy2"]["phone@a"]; ok {
		t.Errorf("devices-hy2 still holds phone@a: %v", f.users["devices-hy2"])
	}
}
