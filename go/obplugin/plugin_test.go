// Copyright 2026 Attimis Corporation
// SPDX-License-Identifier: Apache-2.0 OR Apache-2.0 WITH LLVM-exception

package obplugin

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// metaOverhead is the JSON of a MsgMeta without body and with one empty ExtraConf key
const metaOverhead = len(`{"config":{"extraConf":{"k":""}},"mimeType":""}`)

// metaOfLen returns a MsgMeta whose JSON is exactly n bytes
func metaOfLen(t *testing.T, n int) *MsgMeta {
	t.Helper()
	line, err := encodeMsgMeta(&MsgMeta{Config: Config{ExtraConf: map[CfgKey]string{"k": ""}}})
	if err != nil || len(line)-1 != metaOverhead {
		t.Fatalf("overhead: %d bytes, err %v", len(line)-1, err)
	}

	return &MsgMeta{Config: Config{ExtraConf: map[CfgKey]string{"k": strings.Repeat("a", n-metaOverhead)}}}
}

// start runs a plugin server and returns its address
func start(t *testing.T, plugins map[Name]http.Handler) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer("", plugins)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	return ln.Addr().String()
}

func startEcho(t *testing.T) string {
	t.Helper()

	return start(t, map[Name]http.Handler{EchoName: Funcs{}})
}

func newRequest(t *testing.T, body string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, "http://example.com/k", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	return req
}

func newResponse(body string) *http.Response {
	return &http.Response{
		StatusCode:    http.StatusOK,
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        http.Header{},
		ContentLength: -1,
		Body:          io.NopCloser(strings.NewReader(body)),
	}
}

func readAll(t *testing.T, body io.ReadCloser) string {
	t.Helper()
	raw, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}

	return string(raw)
}

func TestConfigLimit(t *testing.T) {
	// boundary: MaxConfigLen passes, MaxConfigLen+1 fails
	line, err := encodeMsgMeta(metaOfLen(t, MaxConfigLen))
	if err != nil || len(line) != MaxConfigLen+1 {
		t.Fatalf("line of %d bytes, err %v", len(line), err)
	}
	got, err := readMsgMeta(newReader(bytes.NewReader(append(line, "rest"...))))
	if err != nil || len(got.Config.ExtraConf["k"]) != MaxConfigLen-metaOverhead {
		t.Fatalf("read back: %v", err)
	}

	if _, err = encodeMsgMeta(metaOfLen(t, MaxConfigLen+1)); !errors.Is(err, ErrConfigTooBig) {
		t.Errorf("one byte over the limit: %v", err)
	}

	// the reader MUST also refuse a longer line from a broken sender
	raw := `{"config":{"extraConf":{"k":"` + strings.Repeat("a", MaxConfigLen) + `"}}}` + "\n"
	if _, err = readMsgMeta(newReader(strings.NewReader(raw))); !errors.Is(err, ErrConfigTooBig) {
		t.Errorf("long line: %v", err)
	}

	// no '\n' at all
	if _, err = readMsgMeta(newReader(strings.NewReader(`{}`))); err == nil {
		t.Error("a line without its end was read")
	}
}

// config and mimeType are always sent, also when empty
func TestMsgMetaAlwaysSent(t *testing.T) {
	line, err := encodeMsgMeta(&MsgMeta{})
	if err != nil || string(line) != `{"config":{},"mimeType":""}`+"\n" {
		t.Fatalf("empty meta: %q, err %v", line, err)
	}

	// not escaped: the line is not HTML
	want := &MsgMeta{MimeType: "text/html; charset=utf-8", ObjectName: "<a&b>.jpg"}
	line, err = encodeMsgMeta(want)
	if err != nil || !strings.Contains(string(line), `"<a&b>.jpg"`) {
		t.Fatalf("meta: %q, err %v", line, err)
	}
	got, err := readMsgMeta(newReader(bytes.NewReader(line)))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("read back %+v, err %v", got, err)
	}
}

// the echo plugin returns the metadata and the message it receives
func TestEcho(t *testing.T) {
	target := &Target{HostPort: startEcho(t), Name: EchoName, Action: PreRequest}
	client := NewClient()
	meta := &MsgMeta{
		Config:   Config{ExtraConf: map[CfgKey]string{"key": "value\nwith newline"}},
		MimeType: "text/plain; charset=utf-8",
	}

	gotMeta, out, err := CallRequest(client, target, meta, newRequest(t, "body"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotMeta, meta) {
		t.Errorf("request meta: %+v", gotMeta)
	}
	if out.Method != http.MethodPut || out.URL.String() != "http://example.com/k" {
		t.Errorf("request: %s %s", out.Method, out.URL)
	}
	if got := readAll(t, out.Body); got != "body" {
		t.Errorf("request body: %q", got)
	}

	target.Action = PostResponse
	gotMeta, outRes, err := CallResponse(client, target, meta, newResponse("resp"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotMeta, meta) {
		t.Errorf("response meta: %+v", gotMeta)
	}
	if got := readAll(t, outRes.Body); got != "resp" {
		t.Errorf("response body: %q", got)
	}
}

// a message without body comes back without body
func TestEchoNoBody(t *testing.T) {
	target := &Target{HostPort: startEcho(t), Name: EchoName, Action: PreRequest}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/k", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, out, err := CallRequest(NewClient(), target, &MsgMeta{}, req)
	if err != nil {
		t.Fatal(err)
	}
	if out.Body != http.NoBody {
		t.Errorf("body: %T", out.Body)
	}
}

// the functions of a plugin change the message, and receive the call
func TestFuncs(t *testing.T) {
	const name Name = "upper"
	var calls []Call
	hp := start(t, map[Name]http.Handler{name: Funcs{
		Request: func(c *Call, r *http.Request) error {
			calls = append(calls, *c)
			r.Header.Set("X-Plugin", "seen")

			return nil
		},
		Response: func(c *Call, r *http.Response) error {
			calls = append(calls, *c)
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				return err
			}
			_ = r.Body.Close()
			r.Body = io.NopCloser(strings.NewReader(strings.ToUpper(string(raw))))
			r.ContentLength = -1
			c.Meta.Config.ExtraConf = map[CfgKey]string{"done": "yes"}

			return nil
		},
	}})
	client := NewClient()
	target := &Target{HostPort: hp, Name: name, Action: PreRequest, Header: http.Header{"Authorization": {"secret"}}}

	_, out, err := CallRequest(client, target, &MsgMeta{}, newRequest(t, "body"))
	if err != nil {
		t.Fatal(err)
	}
	if out.Header.Get("X-Plugin") != "seen" || readAll(t, out.Body) != "body" {
		t.Errorf("request not changed: %v", out.Header)
	}

	target.Action = PostResponse
	meta, outRes, err := CallResponse(client, target, &MsgMeta{ObjectName: "k"}, newResponse("resp"))
	if err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, outRes.Body); got != "RESP" {
		t.Errorf("response body: %q", got)
	}
	if meta.Config.ExtraConf["done"] != "yes" || meta.ObjectName != "k" {
		t.Errorf("response meta: %+v", meta)
	}
	if len(calls) != 2 || calls[0].Name != name || calls[0].Action != PreRequest || calls[1].Action != PostResponse {
		t.Errorf("calls: %+v", calls)
	}
}

// the error of a function MUST NOT look like a clean end
func TestFuncsError(t *testing.T) {
	hp := start(t, map[Name]http.Handler{EchoName: Funcs{
		Response: func(*Call, *http.Response) error { return errors.New("broken") },
	}})
	target := &Target{HostPort: hp, Name: EchoName, Action: PostResponse}
	_, out, err := CallResponse(NewClient(), target, &MsgMeta{}, newResponse("resp"))
	if err == nil {
		_, err = io.ReadAll(out.Body)
		_ = out.Body.Close()
	}
	if err == nil {
		t.Error("the caller saw a clean end")
	}
}

// too big metadata MUST fail before any network call
func TestConfigTooBigFailsFast(t *testing.T) {
	target := &Target{HostPort: "127.0.0.1:1", Name: EchoName, Action: PreRequest} // nothing listens here
	_, _, err := CallRequest(NewClient(), target, metaOfLen(t, MaxConfigLen+1), newRequest(t, ""))
	if !errors.Is(err, ErrConfigTooBig) {
		t.Errorf("got: %v", err)
	}
}

// a call to a plugin the server does not have fails
func TestUnknownPlugin(t *testing.T) {
	target := &Target{HostPort: startEcho(t), Name: "missing", Action: PreRequest}
	if _, _, err := CallRequest(NewClient(), target, &MsgMeta{}, newRequest(t, "")); err == nil {
		t.Error("an unknown plugin answered")
	}
}

// status sends method and path to hp over h2c and returns the status code
func status(t *testing.T, hp, method, path string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, "http://"+hp+path, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := NewClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	return resp.StatusCode
}

// the health probe is answered, over h2c
func TestHealthOverH2C(t *testing.T) {
	hp := startEcho(t)
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/?health", http.StatusOK},
		{http.MethodPost, "/?health", http.StatusOK},
		{http.MethodPut, "/?health", http.StatusNotFound},
		{http.MethodGet, "/", http.StatusNotFound},
		{http.MethodGet, "/?health=1", http.StatusNotFound},
		{http.MethodGet, "/?health&info", http.StatusNotFound},
		{http.MethodGet, "/not/a/plugin", http.StatusNotFound},
	} {
		if got := status(t, hp, tc.method, tc.path); got != tc.want {
			t.Errorf("%s %s: %d, want %d", tc.method, tc.path, got, tc.want)
		}
	}
}

// the server stays HTTP/2 only: an HTTP/1.1 request, health probe included, gets no answer
func TestHTTP1Refused(t *testing.T) {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+startEcho(t)+"/?health", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{}} // HTTP/1.1 only over cleartext
	resp, err := client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Error("HTTP/1.1 request answered")
	}
}

func TestValidate(t *testing.T) {
	for in, want := range map[any]bool{
		Name("echo"): true, "echo": true, "": false, "Echo": false, "a/b": false, "a1": false, 1: false,
	} {
		if got := Name("").Validate(in); got != want {
			t.Errorf("Name.Validate(%#v) = %v", in, got)
		}
	}
	for in, want := range map[any]bool{
		PreRequest: true, "PostResponse": true, "": false, "prerequest": false, 1: false,
	} {
		if got := Action("").Validate(in); got != want {
			t.Errorf("Action.Validate(%#v) = %v", in, got)
		}
	}
	a := PreRequest
	if cp := a.Clone(); cp == &a || *cp != a {
		t.Error("Action.Clone")
	}
}
