// Copyright 2026 Attimis Corporation
// SPDX-License-Identifier: Apache-2.0 OR Apache-2.0 WITH LLVM-exception

// Package obplugin is the network plugin protocol: a data store service sends
// the requests it receives, and the responses it is about to return, to a
// plugin server that may change them.
//
// Protocol: one HTTP/2 (h2c) stream per plugin call.
//   - the service sends `POST /v1/{plugin_name}/{action}`, the body is:
//     one line of compact JSON MsgMeta (max MaxConfigLen bytes) + "\n",
//     then the HTTP/1.1 serialization of the request (or response), body streamed.
//     MsgMeta is `{"config":{...},"mimeType":"...","objectName":"..."}`: config and
//     mimeType are always sent.
//     mimeType is detected from the first bytes of the body, "" if there is no body.
//     objectName is the last segment of the object key, sent with a response only.
//   - the plugin answers 200 with a body of the same kind (MsgMeta line + message),
//     possibly modified in config, head and body. The service ignores the returned mimeType.
//
// The plugin MUST abort the stream (panic with http.ErrAbortHandler)
// if it fails after the response headers are sent.
//
// A plugin is a Funcs value served by NewServer. CallRequest and CallResponse
// are the service side of a call.
package obplugin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/attimis/noria/unstructured/errs"
	"github.com/attimis/noria/unstructured/iowrap"
	"github.com/attimis/noria/unstructured/s3types"
)

type (
	// MsgType content type of the plugin message
	MsgType string
	// Name of a plugin
	Name string
	// Action is the point of the exchange where the plugin is called
	Action string
	// CfgKey is a key of the extra plugin configuration
	CfgKey string

	// Config the plugin configuration given by the user
	Config struct {
		// ExtraConf extra plugin configuration
		ExtraConf map[CfgKey]string `json:"extraConf,omitempty"`
	}

	// MsgMeta sent before every message, in both directions:
	// the user configuration and the runtime data of the message
	MsgMeta struct {
		Config Config `json:"config"`
		// MimeType detected from the body, empty if there is no body
		MimeType string `json:"mimeType"`
		// ObjectName last segment of the object key of a response,
		// empty when the response carries no request
		ObjectName s3types.Key `json:"objectName,omitempty"`
	}
)

const (
	// MsgRequest the body is a MsgMeta line + a serialized http.Request
	MsgRequest MsgType = "application/x-orchard-plugin; msgtype=request"
	// MsgResponse the body is a MsgMeta line + a serialized http.Response
	MsgResponse MsgType = "application/x-orchard-plugin; msgtype=response"

	// PreRequest the plugin receives the request before it is sent to the data store
	PreRequest Action = "PreRequest"
	// PostResponse the plugin receives the response of the data store
	PostResponse Action = "PostResponse"

	// PathPrefix of the plugin calls: /v1/{plugin_name}/{action}
	PathPrefix = "/v1/"

	// MaxConfigLen max length of the JSON MsgMeta line, without the "\n"
	MaxConfigLen = 16 << 10

	// ErrConfigTooBig the JSON MsgMeta is longer than MaxConfigLen
	ErrConfigTooBig errs.Error = "plugin message metadata longer than 16KiB"
)

// String interface
func (mt MsgType) String() string {
	return string(mt)
}

// String interface
func (n Name) String() string {
	return string(n)
}

// String interface
func (a Action) String() string {
	return string(a)
}

// Validate reports whether i, a Name or a string, is a valid plugin name:
// one or more of the letters a-z
func (Name) Validate(i any) bool {
	n, ok := i.(Name)
	if !ok {
		s, ok := i.(string)
		if !ok {
			return false
		}
		n = Name(s)
	}
	for j := range len(n) {
		if n[j] < 'a' || n[j] > 'z' {
			return false
		}
	}

	return n != ""
}

// Clone returns a copy of a
func (a *Action) Clone() *Action {
	cp := *a

	return &cp
}

// Validate reports whether i, an Action or a string, is PreRequest or PostResponse
func (Action) Validate(i any) bool {
	a, ok := i.(Action)
	if !ok {
		s, ok := i.(string)
		if !ok {
			return false
		}
		a = Action(s)
	}

	return a == PreRequest || a == PostResponse
}

// encodeMsgMeta returns meta as one line of compact JSON, '\n' included
func encodeMsgMeta(meta *MsgMeta) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf) // compact JSON never contains a raw '\n': Encode adds the only one
	enc.SetEscapeHTML(false)
	if err := enc.Encode(meta); err != nil {
		return nil, errs.Wrap(err)
	}
	if buf.Len()-1 > MaxConfigLen {
		return nil, ErrConfigTooBig
	}

	return buf.Bytes(), nil
}

// readMsgMeta reads the MsgMeta line. The rest of br is the message.
func readMsgMeta(br *bufio.Reader) (*MsgMeta, error) {
	line, err := br.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return nil, ErrConfigTooBig
	}
	if err != nil {
		return nil, errs.Wrap(err)
	}
	meta := &MsgMeta{}
	if err := json.Unmarshal(line, meta); err != nil {
		return nil, errs.Wrap(err)
	}

	return meta, nil
}

// newReader the buffer holds a full MsgMeta line, '\n' included
func newReader(rc io.Reader) *bufio.Reader {
	return bufio.NewReaderSize(rc, MaxConfigLen+1)
}

func isNoBody(body io.ReadCloser) bool {
	return body == nil || body == http.NoBody
}

func closeBody(body io.ReadCloser) {
	if body != nil {
		_ = body.Close() // not actionable, the first error is the one returned
	}
}

// WriteRequest writes the MsgMeta line, the request head (absolute URL) and streams its body.
// The request body is closed.
func WriteRequest(w io.Writer, meta *MsgMeta, r *http.Request) error {
	line, err := encodeMsgMeta(meta)
	if err != nil {
		closeBody(r.Body)

		return err
	}

	return writeRequest(w, line, r)
}

func writeRequest(w io.Writer, metaLine []byte, r *http.Request) error {
	if _, err := w.Write(metaLine); err != nil {
		closeBody(r.Body)

		return errs.Wrap(err)
	}
	if r.Header == nil {
		r.Header = make(http.Header)
	}
	if _, ok := r.Header["User-Agent"]; !ok {
		// an empty value stops Write from adding the Go default
		r.Header["User-Agent"] = []string{""}
	}

	return errs.Wrap(r.WriteProxy(w))
}

// ReadRequest reads a MsgMeta and a request written by WriteRequest.
// The body of the result streams from rc; closing it closes rc.
func ReadRequest(ctx context.Context, rc io.ReadCloser) (*MsgMeta, *http.Request, error) {
	br := newReader(rc)
	meta, err := readMsgMeta(br)
	if err != nil {
		closeBody(rc)

		return nil, nil, err
	}
	r, err := http.ReadRequest(br)
	if err != nil {
		closeBody(rc)

		return nil, nil, errs.Wrap(err)
	}
	r.RequestURI = "" // client requests can't have it
	r.Body = srcCloserOrNoBody(r.Body, rc)

	return meta, r.WithContext(ctx), nil
}

// WriteResponse writes the MsgMeta line, the response head and streams its body.
// Unknown lengths are chunked, so truncation is detected.
// The response body is closed.
func WriteResponse(w io.Writer, meta *MsgMeta, r *http.Response) error {
	line, err := encodeMsgMeta(meta)
	if err != nil {
		closeBody(r.Body)

		return err
	}

	return writeResponse(w, line, r)
}

func writeResponse(w io.Writer, metaLine []byte, r *http.Response) error {
	if _, err := w.Write(metaLine); err != nil {
		closeBody(r.Body)

		return errs.Wrap(err)
	}
	if r.ContentLength < 0 {
		r.TransferEncoding = []string{"chunked"}
	}

	return errs.Wrap(r.Write(w))
}

// ReadResponse reads a MsgMeta and a response written by WriteResponse.
// The body of the result streams from rc; closing it closes rc.
func ReadResponse(rc io.ReadCloser, req *http.Request) (*MsgMeta, *http.Response, error) {
	br := newReader(rc)
	meta, err := readMsgMeta(br)
	if err != nil {
		closeBody(rc)

		return nil, nil, err
	}
	r, err := http.ReadResponse(br, req)
	if err != nil {
		closeBody(rc)

		return nil, nil, errs.Wrap(err)
	}
	r.Body = srcCloserOrNoBody(r.Body, rc)

	return meta, r, nil
}

// srcCloserOrNoBody returns a body that reads inner and closes outer,
// http.NoBody (outer is closed) if inner has no body
func srcCloserOrNoBody(inner, outer io.ReadCloser) io.ReadCloser {
	if isNoBody(inner) {
		closeBody(outer)

		return http.NoBody
	}

	return iowrap.NewSrcCloser(outer, inner)
}
