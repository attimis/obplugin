// Copyright 2026 Attimis Corporation
// SPDX-License-Identifier: Apache-2.0 OR Apache-2.0 WITH LLVM-exception

package obplugin

import (
	"context"
	"io"
	"net/http"
	"net/url"

	"github.com/attimis/noria/unstructured/errs"
	"github.com/attimis/noria/unstructured/header"
)

type (
	// Doer sends an HTTP request. It MUST speak HTTP/2 without TLS (h2c): see NewClient.
	Doer interface {
		Do(req *http.Request) (*http.Response, error)
	}

	// Target is the plugin to call
	Target struct {
		// HostPort address (host:port) of the plugin server
		HostPort string
		// Name of the plugin
		Name Name
		// Action that calls the plugin
		Action Action
		// Header added to the call. These are not headers of the message.
		Header http.Header
	}
)

// NewClient returns an HTTP/2-only (h2c) client for CallRequest and CallResponse
func NewClient() *http.Client {
	var protos http.Protocols
	protos.SetUnencryptedHTTP2(true)

	return &http.Client{Transport: &http.Transport{Protocols: &protos}}
}

// CallRequest sends meta and r to the plugin
// and returns the metadata and request from the plugin.
// The body of r is consumed: use only the returned request.
func CallRequest(c Doer, t *Target, meta *MsgMeta, r *http.Request) (*MsgMeta, *http.Request, error) {
	line, err := encodeMsgMeta(meta)
	if err != nil {
		closeBody(r.Body)

		return nil, nil, err
	}
	body, err := call(r.Context(), c, t, MsgRequest, func(w io.Writer) error { return writeRequest(w, line, r) })
	if err != nil {
		return nil, nil, err
	}

	return ReadRequest(r.Context(), body)
}

// CallResponse sends meta and r to the plugin
// and returns the metadata and response from the plugin.
// The body of r is consumed: use only the returned response.
func CallResponse(c Doer, t *Target, meta *MsgMeta, r *http.Response) (*MsgMeta, *http.Response, error) {
	line, err := encodeMsgMeta(meta)
	if err != nil {
		closeBody(r.Body)

		return nil, nil, err
	}
	ctx := context.Background()
	if r.Request != nil {
		ctx = r.Request.Context()
	}
	body, err := call(ctx, c, t, MsgResponse, func(w io.Writer) error { return writeResponse(w, line, r) })
	if err != nil {
		return nil, nil, err
	}

	return ReadResponse(body, r.Request)
}

// call streams the message from write to the plugin, full duplex,
// and returns the plugin message body
func call(
	ctx context.Context,
	c Doer,
	t *Target,
	mt MsgType,
	write func(w io.Writer) error,
) (io.ReadCloser, error) {
	pr, pw := io.Pipe()
	go func() { _ = pw.CloseWithError(write(pw)) }()

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		"http://"+t.HostPort+PathPrefix+url.PathEscape(t.Name.String())+"/"+url.PathEscape(t.Action.String()),
		pr,
	)
	if err != nil {
		_ = pr.CloseWithError(err)

		return nil, errs.Wrap(err)
	}
	header.Set(req.Header, header.HContentType, mt)
	for name, values := range t.Header {
		for i := range values {
			header.AddLast(req.Header, header.Name(name), header.Value(values[i]))
		}
	}
	resp, err := c.Do(req)
	if err != nil {
		_ = pr.CloseWithError(err)

		return nil, errs.Wrap(err)
	}
	if resp.StatusCode != http.StatusOK || MsgType(header.GetFirst(resp.Header, header.HContentType)) != mt {
		closeBody(resp.Body)

		return nil, errs.Error("plugin " + t.HostPort + " answered: " + resp.Status)
	}

	return resp.Body, nil
}
