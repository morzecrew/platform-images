package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteLinks(t *testing.T) {
	var b bytes.Buffer
	writeLinks(&b, map[string]linkStatus{
		"dotdash-relay-1":       {Alive: true, Delay: 155},
		"dotdash-relay-1-hy2":   {Tag: "dotdash-relay-1-hy2", Alive: true, Delay: 142},
		"dotdash-relay-1-xhttp": {LastError: "context deadline exceeded"},
		"dotdash-cdn-1":         {},
	})
	want := []string{
		"LINK                   STATE  PROBE",
		"dotdash-relay-1-hy2    up     142 ms  fastest",
		"dotdash-relay-1        up     155 ms",
		"dotdash-cdn-1          down   -",
		"dotdash-relay-1-xhttp  down   -       context deadline exceeded",
	}
	got := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	for i := range got {
		got[i] = strings.TrimRight(got[i], " ")
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestLinksCmd(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/debug/vars" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"cmdline": ["xray"], "observatory": {"a": {"alive": true, "delay": 9, "outbound_tag": "a", "health_ping": {"all": 1}}}}`))
	}))
	defer srv.Close()
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"cmdline": ["xray"]}`))
	}))
	defer empty.Close()
	for _, c := range []struct {
		url, want string
		code      int
	}{
		{srv.URL + "/", "a     up     9 ms", 0},
		{"", "XRAY_METRICS_URL is unset", 1},
		{empty.URL, "no outbound probed yet", 1},
		{"http://127.0.0.1:1", "cannot read Xray's metrics at http://127.0.0.1:1/debug/vars", 1},
		{"http://u:secret@127.0.0.1:1/?k=key", "cannot read Xray's metrics at http://u:xxxxx@127.0.0.1:1/debug/vars?k=xxxxx", 1},
		{"127.0.0.1:7893", "is not an http:// or https:// URL", 1},
	} {
		t.Setenv("XRAY_METRICS_URL", c.url)
		var b bytes.Buffer
		if code := linksCmd(&b); code != c.code || !strings.Contains(b.String(), c.want) {
			t.Errorf("XRAY_METRICS_URL=%q: exit %d, %q; want %d and %q", c.url, code, b.String(), c.code, c.want)
		}
	}
}
